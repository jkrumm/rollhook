package jobs

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// writeContainerLog saves the reports of the containers a rollback removed to
// path, one section each: container, state, exit code, last health check output,
// then its last log lines. The file holds an app's own output, which may hold
// secrets, so only RollHook can read it.
func writeContainerLog(path string, reports []steps.ContainerReport) error {
	var buf bytes.Buffer
	for _, r := range reports {
		fmt.Fprintf(&buf, "=== container %s\n", r.ID)
		fmt.Fprintf(&buf, "state: %s\n", orDash(r.State))
		if r.State == "exited" || r.State == "dead" {
			fmt.Fprintf(&buf, "exit code: %d\n", r.ExitCode)
		}
		fmt.Fprintf(&buf, "last health check output: %s\n", orDash(r.HealthOutput))
		if r.Err != "" {
			fmt.Fprintf(&buf, "incomplete: %s\n", r.Err)
		}
		fmt.Fprintf(&buf, "--- output (last lines) ---\n")
		buf.Write(r.Logs)
		if len(r.Logs) > 0 && r.Logs[len(r.Logs)-1] != '\n' {
			buf.WriteByte('\n')
		}
	}
	fmt.Fprintf(&buf, "=== saved %s\n", time.Now().UTC().Format(time.RFC3339))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o600)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
