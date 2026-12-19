package steps_test

import (
	"path/filepath"
	"testing"

	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

const healthyService = "    healthcheck:\n      test: [CMD, 'true']\n      interval: 5s\n      timeout: 3s\n      retries: 3\n"

// A variable inside an IMAGE_TAG default is not judged: at deploy IMAGE_TAG replaces the image, so a file that deployed
// before must still validate without the variable set.
func TestUnsetVariableInImageTagDefaultIsNotReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.yml")
	writeFile(t, path, "services:\n  web:\n    image: ${IMAGE_TAG:-${NO_SUCH_REGISTRY}/app:v1}\n"+healthyService)

	checks := steps.CheckFile(path, "")
	if len(checks) != 1 {
		t.Fatalf("checks = %+v, want the one deployable service", checks)
	}
	if len(checks[0].Problems) != 0 {
		t.Errorf("problems = %+v, want none", checks[0].Problems)
	}
}

// An empty default leaves an unset variable with no repository, as a variable with no default does.
func TestEmptyDefaultLeavesTheImageUnset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.yml")
	writeFile(t, path, "services:\n  web:\n    image: ${NO_SUCH_REGISTRY:-}/app:${IMAGE_TAG:-v1}\n"+healthyService)

	checks := steps.CheckFile(path, "")
	if len(checks) != 1 || len(checks[0].Problems) != 1 || checks[0].Problems[0].Kind != steps.ProblemImageUnset {
		t.Fatalf("checks = %+v, want one image_unset problem", checks)
	}
}

// A variable the app's .env sets to the empty string is unset for the image: the repository is still missing.
func TestEmptyEnvValueLeavesTheImageUnset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	writeFile(t, path, "services:\n  web:\n    image: ${NO_SUCH_REGISTRY}/app:${IMAGE_TAG:-v1}\n"+healthyService)
	writeFile(t, filepath.Join(dir, ".env"), "NO_SUCH_REGISTRY=\n")

	checks := steps.CheckFile(path, "")
	if len(checks) != 1 || len(checks[0].Problems) != 1 || checks[0].Problems[0].Kind != steps.ProblemImageUnset {
		t.Fatalf("checks = %+v, want one image_unset problem", checks)
	}
}
