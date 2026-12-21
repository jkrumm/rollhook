package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRun_NoArgumentsAndHelp(t *testing.T) {
	code, stdout, stderr := runCLI(t)
	if code != 2 || stdout != "" || !strings.Contains(stderr, "rollhook status") {
		t.Errorf("no arguments: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, "--help")
	if code != 0 || !strings.Contains(stdout, "rollhook deploy") || stderr != "" {
		t.Errorf("--help: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestRun_ServerVerbsRunInTheServerContainer(t *testing.T) {
	for _, verb := range []string{"serve", "token"} {
		code, stdout, stderr := runCLI(t, verb, "create")
		if code != 2 || stdout != "" || !strings.Contains(stderr, "runs in the server container") {
			t.Errorf("%s: code = %d, stdout = %q, stderr = %q", verb, code, stdout, stderr)
		}
	}
}

func TestRun_ClientVerbsAreRouted(t *testing.T) {
	t.Setenv("ROLLHOOK_URL", "")
	t.Setenv("ROLLHOOK_TOKEN", "")
	code, stdout, stderr := runCLI(t, "version", "--format", "plain")
	if code != 0 || stdout != "rollhook dev\n" || stderr != "" {
		t.Errorf("version: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, "status")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "ROLLHOOK_URL is not set") {
		t.Errorf("status without ROLLHOOK_URL: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if code, _, _ := runCLI(t, "bogus"); code != 2 {
		t.Errorf("unknown verb: code = %d, want 2", code)
	}
	if code, _, _ := runCLI(t, "health", "extra"); code != 2 {
		t.Errorf("health with an argument: code = %d, want 2", code)
	}
}

// The client exists to stay small: the server's database, Docker client and telemetry must not come back in through
// an import. This is the guard of the release archive's size.
func TestImportGraph_HoldsNoServerDependency(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, banned := range []string{"modernc.org/sqlite", "github.com/moby/", "go.opentelemetry.io/"} {
			if strings.HasPrefix(dep, banned) {
				t.Errorf("cmd/rollhook-cli imports %s (%s): move what needs it out of the client's import path", dep, banned)
			}
		}
	}
}
