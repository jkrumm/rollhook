package steps_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/sirupsen/logrus"

	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// captureLogrus sends compose-go's logrus output to a buffer for the rest of the test.
func captureLogrus(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := logrus.StandardLogger().Out
	logrus.SetOutput(&buf)
	t.Cleanup(func() { logrus.SetOutput(prev) })
	return &buf
}

const unsetVariablesCompose = "services:\n  web:\n    image: ${NO_SUCH_REGISTRY}/app:${IMAGE_TAG:-v1}\n" +
	"    environment:\n      - TOKEN=${NO_SUCH_TOKEN}\n" +
	"    healthcheck:\n      test: [CMD, 'true']\n      interval: 5s\n      timeout: 3s\n      retries: 3\n"

// Reading a file with unset variables writes nothing to the process log: not on a check, not on the listing of the
// apps directory that GET /services reads.
func TestReadingUnsetVariablesWritesNoLog(t *testing.T) {
	logs := captureLogrus(t)
	apps := t.TempDir()
	path := filepath.Join(apps, "app", "compose.yml")
	writeFile(t, path, unsetVariablesCompose)
	writeFile(t, filepath.Join(filepath.Dir(path), ".env"), "NO_SUCH_BASE=https://${NO_SUCH_DOMAIN}\n")

	checks := steps.CheckFile(path, "")
	if len(checks) != 1 || len(checks[0].Problems) != 1 || checks[0].Problems[0].Kind != steps.ProblemImageUnset {
		t.Fatalf("checks = %+v, want one image_unset problem", checks)
	}
	steps.ListFileServices(apps)
	if logs.Len() != 0 {
		t.Errorf("process log got %q, want nothing", logs.String())
	}
}

// A variable the app's .env sets is not unset, so the image is complete and no problem is reported.
func TestDotEnvSuppliesTheImageVariable(t *testing.T) {
	apps := t.TempDir()
	dir := filepath.Join(apps, "app")
	path := filepath.Join(dir, "compose.yml")
	writeFile(t, path, unsetVariablesCompose)
	writeFile(t, filepath.Join(dir, ".env"), "NO_SUCH_REGISTRY=ghcr.io/org\nNO_SUCH_TOKEN=x\n")

	for _, check := range steps.CheckFile(path, "") {
		if len(check.Problems) != 0 {
			t.Errorf("service %q problems = %+v, want none", check.Service, check.Problems)
		}
	}
}
