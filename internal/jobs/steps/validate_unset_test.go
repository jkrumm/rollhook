package steps_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/sirupsen/logrus"

	"github.com/jkrumm/rollhook/internal/composecheck"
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

	composecheck.CheckFile(path, "")
	steps.ListFileServices(apps)
	if logs.Len() != 0 {
		t.Errorf("process log got %q, want nothing", logs.String())
	}
}
