package jobs

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// A container of an earlier RollHook deploy names that deploy's own temporary files, which are gone. The next deploy
// runs with the files the stack was started with, under its own project name, and records the project.
func TestExecute_DeploysTheStackAsItWasStarted(t *testing.T) {
	var got composecheck.Stack
	f := newDeployFixture(t, false, func(_ context.Context, _ dockerpkg.API, stack composecheck.Stack, _, _ string, _, _ int, _ func(string), _ steps.Hooks) error {
		got = stack
		return nil
	})
	dir := t.TempDir()
	base, extra := filepath.Join(dir, "compose.yml"), filepath.Join(dir, "extra.yml")
	for path, content := range map[string]string{
		base:  "services: {web: {image: 'registry.example.com/org/myapp:v1'}}\n",
		extra: "services: {web: {healthcheck: {test: [CMD, 'true']}}}\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.e.docker.(*dockertest.Fake).AddContainer(dockerpkg.Container{
		ID: "web1", Image: "registry.example.com/org/myapp:v1", State: "running",
		Labels: map[string]string{
			"com.docker.compose.project":                  "unlike-the-directory",
			"com.docker.compose.service":                  "web",
			"com.docker.compose.project.config_files":     base + "," + extra + "," + filepath.Join(os.TempDir(), "rollhook-override-1", "override.yml"),
			"com.docker.compose.project.environment_file": filepath.Join(os.TempDir(), "rollhook-1.env"),
		},
	})

	job, _ := f.submit(t)
	if job.Status != db.StatusSuccess {
		t.Fatalf("job = %+v", job.Failure)
	}
	if got.Project != "unlike-the-directory" || !slices.Equal(got.ConfigFiles, []string{base, extra}) || len(got.EnvFiles) != 0 {
		t.Errorf("rolled out %+v", got)
	}
	if stored, err := f.store.Get(job.ID); err != nil || stored.Project == nil || *stored.Project != "unlike-the-directory" {
		t.Errorf("stored job = %+v (%v), want its project", stored, err)
	}
}
