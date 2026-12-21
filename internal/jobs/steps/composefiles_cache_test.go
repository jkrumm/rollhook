package steps_test

import (
	"os"
	"path/filepath"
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
