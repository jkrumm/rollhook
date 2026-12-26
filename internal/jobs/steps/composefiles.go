package steps

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jkrumm/rollhook/internal/composecheck"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
)

// composeFileNames are the file names Compose looks for in a directory, in its order of preference.
var composeFileNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// FileService is a service RollHook can deploy that is declared in a compose
// file under the apps directory, whether or not any container of it exists.
type FileService struct {
	ComposePath string            // path of the compose file under the apps directory, as configured (not symlink-resolved)
	Project     string            // the file's name:, or its directory's name, as Compose names it
	Service     string            // Compose service name
	Image       string            // image repository of the image default, registry host included
	ImageRef    string            // the image the file names when IMAGE_TAG is unset
	Labels      map[string]string // labels of the service, rollhook.allowed_repos among them
}

// ListFileServices reads the compose files in appsDir and in each directory one
// level below it and returns the services that carry the rollhook.allowed_repos label
// or whose image is written ${IMAGE_TAG:-<image>}, and that name an image. In a directory Compose's own file name order picks
// the one file. A file that does not load, or whose real path leaves appsDir
// through a symlink, is skipped with a warning. An empty appsDir returns nothing.
func ListFileServices(appsDir string) []FileService {
	if appsDir == "" {
		return nil
	}
	// Paths stay under appsDir as configured: the container sees the directory at that path, which may
	// itself be a symlink on the host. The resolved root only decides what lies outside it.
	root, err := filepath.EvalSymlinks(appsDir)
	if err != nil {
		slog.Warn("apps dir unreadable", "dir", appsDir, "error", err)
		return nil
	}
	dirs := []string{appsDir}
	entries, err := os.ReadDir(appsDir)
	if err != nil {
		slog.Warn("apps dir unreadable", "dir", appsDir, "error", err)
		return nil
	}
	for _, entry := range entries {
		dir := filepath.Join(appsDir, entry.Name())
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			dirs = append(dirs, dir)
		}
	}

	var services []FileService
	for _, dir := range dirs {
		path, ok := composeFileIn(root, dir)
		if !ok {
			continue
		}
		services = append(services, servicesOf(path)...)
	}
	return services
}

// composeFileIn returns the path of the compose file of dir. The first file
// name that exists decides; one that resolves outside root (the resolved apps
// directory) is refused, and the directory has no compose file then.
func composeFileIn(root, dir string) (string, bool) {
	for _, name := range composeFileNames {
		candidate := filepath.Join(dir, name)
		if _, err := os.Lstat(candidate); err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			slog.Warn("apps dir: compose file unreadable", "path", candidate, "error", err)
			return "", false
		}
		if !within(root, real) {
			slog.Warn("apps dir: compose file resolves outside the directory, skipped", "path", candidate)
			return "", false
		}
		if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
			return "", false
		}
		return candidate, true
	}
	return "", false
}

// within reports whether path is root or lies below it.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// parsedFile is the services of one compose file as of the file's state when they were read.
type parsedFile struct {
	stamp    fileStamp
	services []FileService
	failed   bool // the file did not load: warned about once, and read again by the next listing
}

// fileStamp is what decides that a compose file must be read again: the file itself and the .env beside it,
// which compose-go substitutes into it.
type fileStamp struct {
	composeMod, envMod time.Time
	composeSize        int64
	envSize            int64
}

func stampOf(path string) (fileStamp, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}, false
	}
	stamp := fileStamp{composeMod: info.ModTime(), composeSize: info.Size()}
	if env, err := os.Stat(filepath.Join(filepath.Dir(path), ".env")); err == nil {
		stamp.envMod, stamp.envSize = env.ModTime(), env.Size()
	}
	return stamp, true
}

// parsedFiles remembers servicesOf per compose file path. A compose-go load is the dearest step of a listing, and
// the dashboard repeats it every few seconds for files that change a few times a day.
var parsedFiles = struct {
	sync.Mutex
	byPath map[string]parsedFile
}{byPath: map[string]parsedFile{}}

// servicesOf returns the deployable services of the compose file at path, parsed again only when the file or its
// .env changed. A file that did not load is parsed every time, since what it lacks (an env_file, an included file) may
// have come without a change to either; the warning is written once per stamp. The slice is the caller's; the Labels maps are shared and read-only.
func servicesOf(path string) []FileService {
	stamp, ok := stampOf(path)
	if !ok {
		return nil // gone since the directory was read
	}
	parsedFiles.Lock()
	cached, hit := parsedFiles.byPath[path]
	parsedFiles.Unlock()
	known := hit && cached.stamp == stamp
	if known && !cached.failed {
		return slices.Clone(cached.services)
	}
	services, problem := parseServices(path)
	if problem != nil && !known {
		slog.Warn("apps dir: compose file skipped", "path", path, "problem", problem.Message)
	}
	parsedFiles.Lock()
	parsedFiles.byPath[path] = parsedFile{stamp: stamp, services: services, failed: problem != nil}
	parsedFiles.Unlock()
	return slices.Clone(services)
}

// parseServices loads the file without IMAGE_TAG, so a service written ${IMAGE_TAG:-<image>} names its own image. Only a
// file that does not load that way, as one that requires the variable, is loaded with a stand-in.
func parseServices(path string) ([]FileService, *composecheck.Problem) {
	stack := composecheck.FileStack(path)
	project, problem := composecheck.LoadProject(stack, "")
	if problem != nil {
		if project, problem = composecheck.LoadProject(stack, composecheck.UnsetImageTag); problem != nil {
			return nil, problem
		}
	}
	var services []FileService
	for _, name := range project.ServiceNames() {
		svc, err := project.GetService(name)
		if err != nil || !hasRepository(svc.Image) {
			continue // an image an unset variable left without a repository would match a bare name and pull it from the default registry
		}
		if svc.Labels[composecheck.LabelAllowedRepos] == "" && !composecheck.HasImageTagDefault(composecheck.RawImage(path, name)) {
			continue
		}
		services = append(services, FileService{
			ComposePath: path,
			Project:     project.Name,
			Service:     name,
			Image:       dockerpkg.RepoFromRef(svc.Image),
			ImageRef:    svc.Image,
			Labels:      map[string]string(svc.Labels),
		})
	}
	return services, nil
}

// hasRepository reports whether a resolved image names a repository, as opposed to an empty string or one that
// starts with the separator of a missing repository.
func hasRepository(image string) bool {
	repo := dockerpkg.RepoFromRef(image)
	return repo != "" && !strings.HasPrefix(repo, "/") && !strings.Contains(repo, "//") && !strings.HasSuffix(repo, "/") && !strings.HasPrefix(image, ":") && !strings.HasPrefix(image, "@")
}

// FindFileService returns the service declared under appsDir whose image
// repository matches imageName, by the rules of FindMatchingContainer: target
// narrows, an exact repository beats a suffix match, and more than one
// repository or service is ErrAmbiguousImage. Returns (nil, nil) when none
// matches or appsDir is empty.
func FindFileService(appsDir, imageName string, target Target) (*FileService, error) {
	services := ListFileServices(appsDir)
	candidates := make([]candidate, len(services))
	for i, s := range services {
		candidates[i] = candidate{
			index: i, repo: s.Image, project: s.Project, service: s.Service,
			unit: fmt.Sprintf("%s/%s (%s)", s.Project, s.Service, s.ComposePath), id: s.ComposePath,
		}
	}
	chosen, err := selectCandidate(candidates, imageName, target, "services declared in compose files")
	if err != nil || chosen == nil {
		return nil, err
	}
	return &services[chosen.index], nil
}
