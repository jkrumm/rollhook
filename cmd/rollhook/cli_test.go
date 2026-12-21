package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/token"
)

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRun_NoArgumentsPrintsHelpAndExits2(t *testing.T) {
	code, stdout, stderr := runCLI(t)
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if stdout != "" || !strings.Contains(stderr, "rollhook serve") {
		t.Errorf("want usage on stderr only, got stdout=%q stderr=%q", stdout, stderr)
	}
}

// serve needs ROLLHOOK_URL: without it the process exits non-zero with one line naming it.
func TestRun_ServeWithoutPublicURLExits1(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", strings.Repeat("s", 32))
	t.Setenv("ROLLHOOK_URL", "")
	code, stdout, stderr := runCLI(t, "serve")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "ROLLHOOK_URL must be set") || strings.Count(strings.TrimSpace(stderr), "\n") != 0 {
		t.Errorf("serve without ROLLHOOK_URL: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestRun_UnknownCommandExits2(t *testing.T) {
	for _, args := range [][]string{{"bogus"}, {"serve", "extra"}, {"token"}, {"token", "list"}} {
		if code, _, _ := runCLI(t, args...); code != 2 {
			t.Errorf("run(%v) exit code = %d, want 2", args, code)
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
	code, stdout, stderr = runCLI(t, "--version", "--format", "plain")
	if code != 0 || stdout != "rollhook dev\n" || stderr != "" {
		t.Errorf("--version: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if code, _, stderr = runCLI(t, "doctor"); code != 2 || !strings.Contains(stderr, "ROLLHOOK_URL is not set") {
		t.Errorf("doctor without ROLLHOOK_URL: code = %d, stderr = %q", code, stderr)
	}
	code, stdout, stderr = runCLI(t, "status")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "ROLLHOOK_URL is not set") {
		t.Errorf("status without ROLLHOOK_URL: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	// Every verb of the client is routed to it: its own usage error, never "unknown command".
	for _, verb := range []string{"deploy", "rollback", "validate", "jobs", "logs", "why", "verify"} {
		code, _, stderr = runCLI(t, verb)
		if code != 2 || strings.Contains(stderr, "unknown command") {
			t.Errorf("%s: code = %d, stderr = %q", verb, code, stderr)
		}
	}
}

func TestTokenCreate_PrintsAVerifiableToken(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", "cli-test-secret")
	t.Setenv("ROLLHOOK_URL", "")
	for _, scope := range []token.Scope{token.Read, token.Operate} {
		code, stdout, stderr := runCLI(t, "token", "create", "--scope", string(scope), "--name", "ci agent")
		if code != 0 {
			t.Fatalf("%s: exit code = %d, stderr = %q", scope, code, stderr)
		}
		claims, ok := token.Parse("cli-test-secret", token.Access, strings.TrimSpace(stdout), time.Now())
		if !ok || claims.Scope != scope || claims.Name != "ci agent" {
			t.Errorf("%s: printed token parses to %+v, %v", scope, claims, ok)
		}
		if stderr != "" {
			t.Errorf("%s: no ROLLHOOK_URL, yet stderr = %q", scope, stderr)
		}
	}
}

func TestTokenCreate_PushScopeAndTTL(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", "cli-test-secret")
	t.Setenv("ROLLHOOK_URL", "")
	parse := func(args ...string) token.Claims {
		t.Helper()
		code, stdout, stderr := runCLI(t, args...)
		claims, ok := token.Parse("cli-test-secret", token.Access, strings.TrimSpace(stdout), time.Now())
		if code != 0 || !ok {
			t.Fatalf("%v: code = %d, stderr = %q", args, code, stderr)
		}
		return claims
	}
	if c := parse("token", "create", "--scope", "push"); c.Scope != token.Push || !c.Expires.IsZero() {
		t.Errorf("without --ttl: %+v", c)
	}
	c := parse("token", "create", "--scope", "push", "--ttl", "720h")
	if until := time.Until(c.Expires); until < 719*time.Hour || until > 720*time.Hour {
		t.Errorf("--ttl 720h expires in %v", until)
	}
}

func TestTokenCreate_PrintsTheDashboardLinkWhenURLIsSet(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", "cli-test-secret")
	t.Setenv("ROLLHOOK_URL", "https://rollhook.example.com/")
	code, stdout, stderr := runCLI(t, "token", "create", "--scope", "read")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	token := strings.TrimSpace(stdout)
	if want := "https://rollhook.example.com/#token=" + token; strings.TrimSpace(stderr) != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestTokenCreate_Refusals(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", "cli-test-secret")
	cases := map[string][]string{
		"no scope":      {"token", "create"},
		"unknown scope": {"token", "create", "--scope", "admin"},
		"long name":     {"token", "create", "--scope", "read", "--name", strings.Repeat("x", maxNameLen+1)},
		"control name":  {"token", "create", "--scope", "read", "--name", "a\nb"},
		"stray arg":     {"token", "create", "--scope", "read", "extra"},
		"unknown flag":  {"token", "create", "--scope", "read", "--expires", "1h"},
		"zero ttl":      {"token", "create", "--scope", "read", "--ttl", "0"},
		"negative ttl":  {"token", "create", "--scope", "read", "--ttl", "-1h"},
		"ttl in days":   {"token", "create", "--scope", "read", "--ttl", "30d"},
	}
	for name, args := range cases {
		code, stdout, _ := runCLI(t, args...)
		if code != 2 || stdout != "" {
			t.Errorf("%s: exit code = %d, stdout = %q; want 2 and nothing on stdout", name, code, stdout)
		}
	}

	t.Setenv("ROLLHOOK_SECRET", "short")
	if code, stdout, _ := runCLI(t, "token", "create", "--scope", "read"); code != 1 || stdout != "" {
		t.Errorf("short secret: exit code = %d, stdout = %q; want 1 and nothing on stdout", code, stdout)
	}
}
