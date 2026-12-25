package steps_test

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

func fileServiceImages(t *testing.T, root string) []string {
	t.Helper()
	var images []string
	for _, s := range steps.ListFileServices(root) {
		images = append(images, s.Image)
	}
	return images
}

func setMod(t *testing.T, path string, mod time.Time) {
	t.Helper()
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func TestListFileServices_ParsesAFileAgainOnlyWhenItChanged(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "shop", "compose.yml")
	writeFile(t, path, appCompose("ghcr.io/org/aaaa"))
	then := time.Now().Add(-time.Hour).Truncate(time.Second)
	setMod(t, path, then)

	if got := fileServiceImages(t, root); len(got) != 1 || got[0] != "ghcr.io/org/aaaa" {
		t.Fatalf("first read: %v", got)
	}

	// The same size and modification time: the file is not read again, so the old answer stands.
	writeFile(t, path, appCompose("ghcr.io/org/bbbb"))
	setMod(t, path, then)
	if got := fileServiceImages(t, root); len(got) != 1 || got[0] != "ghcr.io/org/aaaa" {
		t.Errorf("an unchanged file was parsed again: %v", got)
	}

	setMod(t, path, then.Add(time.Minute))
	if got := fileServiceImages(t, root); len(got) != 1 || got[0] != "ghcr.io/org/bbbb" {
		t.Errorf("a changed file was not parsed again: %v", got)
	}
}

func TestListFileServices_ParsesAgainWhenTheDotEnvChanged(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "shop", "compose.yml")
	envPath := filepath.Join(root, "shop", ".env")
	writeFile(t, path, "services:\n  web:\n    image: ${IMAGE_TAG:-${REPO}:latest}\n")
	writeFile(t, envPath, "REPO=ghcr.io/org/aaaa\n")
	then := time.Now().Add(-time.Hour).Truncate(time.Second)
	setMod(t, envPath, then)

	if got := fileServiceImages(t, root); len(got) != 1 || got[0] != "ghcr.io/org/aaaa" {
		t.Fatalf("first read: %v", got)
	}
	writeFile(t, envPath, "REPO=ghcr.io/org/bbbb\n")
	setMod(t, envPath, then.Add(time.Minute))
	if got := fileServiceImages(t, root); len(got) != 1 || got[0] != "ghcr.io/org/bbbb" {
		t.Errorf("a changed .env was not read again: %v", got)
	}
}

// A file that needs an env_file is skipped, with one warning, until that file is there: the compose file itself does
// not change when it comes.
func TestListFileServices_ReadsAFailedFileAgain(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), "services:\n  web:\n    image: ${IMAGE_TAG:-ghcr.io/org/shop}\n    env_file: app.env\n")
	for range 2 {
		if got := fileServiceImages(t, root); len(got) != 0 {
			t.Fatalf("without the env_file: %v", got)
		}
	}
	if n := strings.Count(logs.String(), "compose file skipped"); n != 1 {
		t.Errorf("%d warnings for one state of the file, want 1:\n%s", n, logs.String())
	}

	writeFile(t, filepath.Join(root, "shop", "app.env"), "A=1\n")
	if got := fileServiceImages(t, root); len(got) != 1 || got[0] != "ghcr.io/org/shop" {
		t.Errorf("after the env_file came: %v", got)
	}
}

// A service that requires IMAGE_TAG names no image of its own; it must not hide the others of its file.
func TestListFileServices_ARequiredImageTagHidesOnlyItsOwnService(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), "services:\n"+
		"  strict:\n    image: ${IMAGE_TAG:?}\n    labels: [rollhook.allowed_repos=org/strict]\n"+
		"  web:\n    image: ghcr.io/org/shop:v1\n    labels: [rollhook.allowed_repos=org/shop]\n")
	if got := fileServiceImages(t, root); len(got) != 1 || got[0] != "ghcr.io/org/shop" {
		t.Errorf("images = %v, want the shop alone", got)
	}
}
