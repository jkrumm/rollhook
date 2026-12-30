package jobs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// RollbackTags is the tags a service on repo that runs version can be rolled back to: those a
// successful job of history deployed and onHost names, newest first, without version.
func RollbackTags(history []db.ServiceRun, repo, version string, onHost map[string]bool) []string {
	tags := []string{}
	seen := map[string]bool{version: true}
	for _, r := range history {
		tag := dockerpkg.TagFromRef(r.ImageTag)
		if r.Status != db.StatusSuccess || tag == "" || seen[tag] || dockerpkg.RepoFromRef(r.ImageTag) != repo || !onHost[tag] {
			continue
		}
		seen[tag] = true
		tags = append(tags, tag)
	}
	return tags
}

// DefaultRollbackTag is the tag a rollback without `to` returns to: the first of tags (RollbackTags)
// that a successful job deployed before the running version's newest deploy job. history is newest
// first. It is "" when there is none, and the newest of tags when no job deployed the running version.
func DefaultRollbackTag(history []db.ServiceRun, repo, version string, tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	deployedRunning := func(r db.ServiceRun) bool {
		return r.Trigger == db.TriggerDeploy && dockerpkg.RepoFromRef(r.ImageTag) == repo && dockerpkg.TagFromRef(r.ImageTag) == version
	}
	at := slices.IndexFunc(history, func(r db.ServiceRun) bool { return r.Status == db.StatusSuccess && deployedRunning(r) })
	if at < 0 {
		// A deploy that failed with drain_failed left its new containers serving.
		at = slices.IndexFunc(history, deployedRunning)
	}
	if at < 0 {
		return tags[0]
	}
	for _, r := range history[at+1:] {
		tag := dockerpkg.TagFromRef(r.ImageTag)
		if r.Status == db.StatusSuccess && dockerpkg.RepoFromRef(r.ImageTag) == repo && slices.Contains(tags, tag) {
			return tag
		}
	}
	return ""
}

// RollbackCommit is the commit of the version repo:tag: that of the newest successful job of
// history that deployed it and records one, nil when none does.
func RollbackCommit(history []db.ServiceRun, repo, tag string) *db.Commit {
	for _, r := range history {
		if r.Status == db.StatusSuccess && r.Commit != nil && dockerpkg.RepoFromRef(r.ImageTag) == repo && dockerpkg.TagFromRef(r.ImageTag) == tag {
			return r.Commit
		}
	}
	return nil
}

// rollbackTargets is, for each Compose service that runs an image of repo, the reference a rollback
// without `to` returns to once job has ended with status: the prune spares these.
func (e *Executor) rollbackTargets(ctx context.Context, repo string, job db.Job, status db.JobStatus) ([]string, error) {
	containers, err := e.docker.ListContainers(ctx, dockerpkg.ListContainersOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	images, err := e.docker.ListImages(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list images for %s: %w", repo, err)
	}
	onHost := HostTags(repo, images)
	// The job's outcome is stored after the prune, so its run is not in the history yet.
	stored, err := e.store.Get(job.ID)
	if err != nil {
		return nil, fmt.Errorf("read job: %w", err)
	}

	// Each service's version is that of its newest replica, or of its newest container when none
	// runs, as GET /services reads it.
	slices.SortFunc(containers, CurrentFirst)
	var targets []string
	seen := map[[2]string]bool{}
	for _, c := range containers {
		project, service := c.Labels["com.docker.compose.project"], c.Labels["com.docker.compose.service"]
		files := steps.ConfigFiles(c.Labels)
		if project == "" || service == "" || len(files) == 0 || dockerpkg.IsOneOff(c) || seen[[2]string{project, service}] {
			continue
		}
		ref, err := e.containerRef(ctx, c)
		if err != nil {
			return nil, err
		}
		if ref == "" {
			continue // gone since the list: the next replica names the version
		}
		seen[[2]string{project, service}] = true
		if dockerpkg.RepoFromRef(ref) != repo {
			continue
		}
		history, err := e.store.History(files[0], service, project)
		if err != nil {
			return nil, fmt.Errorf("read history of %s/%s: %w", project, service, err)
		}
		// History holds every successful job and every failed deploy job.
		if stored != nil && deref(stored.ComposePath) == files[0] && deref(stored.Service) == service && deref(stored.Project) == project {
			run := db.ServiceRun{ImageTag: job.ImageTag, Trigger: cmp.Or(job.Trigger, db.TriggerDeploy), Status: status}
			if run.Status == db.StatusSuccess || run.Trigger == db.TriggerDeploy {
				history = append([]db.ServiceRun{run}, history...)
			}
		}
		version := dockerpkg.TagFromRef(ref)
		if tag := DefaultRollbackTag(history, repo, version, RollbackTags(history, repo, version, onHost)); tag != "" {
			targets = append(targets, repo+":"+tag)
		}
	}
	return targets, nil
}

// containerRef is ImageRefOf for c as the daemon has it now; "" when c or its image is gone.
func (e *Executor) containerRef(ctx context.Context, c dockerpkg.Container) (string, error) {
	if !dockerpkg.IsImageID(c.Image) {
		return c.Image, nil
	}
	detail, err := e.docker.InspectContainer(ctx, c.ID)
	if errors.Is(err, dockerpkg.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("inspect container: %w", err)
	}
	image, err := e.docker.InspectImage(ctx, c.ImageID)
	if err != nil && !errors.Is(err, dockerpkg.ErrNotFound) {
		return "", fmt.Errorf("inspect image: %w", err)
	}
	return ImageRefOf(c.Image, detail.Image, image.RepoTags), nil
}

// ImageRefOf names the image of a container. The list gives listed, an ID once the tag the
// container was created from moved: then createdFrom (its inspect) still names it, and for one
// created from an ID a tag of repoTags does. GET /services and the prune both read it here.
func ImageRefOf(listed, createdFrom string, repoTags []string) string {
	switch {
	case dockerpkg.IsImageID(listed) && createdFrom != "" && !dockerpkg.IsImageID(createdFrom):
		return createdFrom
	case dockerpkg.IsImageID(listed) && len(repoTags) > 0:
		return repoTags[0]
	}
	return listed
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// CurrentFirst orders the containers of a service so that the first names its version: those that
// run or are about to before the rest, the newest first. GET /services and the prune both sort by it.
func CurrentFirst(a, b dockerpkg.Container) int {
	rank := func(c dockerpkg.Container) int {
		if dockerpkg.IsReplica(c) {
			return 0
		}
		return 1
	}
	return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.Created, a.Created), cmp.Compare(a.ID, b.ID))
}

// HostTags is the tags of repo that images, a listing of the host, carry.
func HostTags(repo string, images []dockerpkg.Image) map[string]bool {
	tags := map[string]bool{}
	for _, img := range images {
		for _, ref := range img.RepoTags {
			if dockerpkg.RepoFromRef(ref) == repo {
				tags[dockerpkg.TagFromRef(ref)] = true
			}
		}
	}
	return tags
}
