package composecheck_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/composecheck"
)

const (
	bareWeb     = "services:\n  web:\n    image: app:v1\n"
	healthcheck = "    healthcheck:\n      test: [CMD, 'true']\n"
)

func put(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func kindsOf(problems []composecheck.Problem) string {
	kinds := make([]string, len(problems))
	for i, p := range problems {
		kinds[i] = p.Kind
	}
	return strings.Join(kinds, ",")
}

func TestCheckService_ChecksTheMergedFiles(t *testing.T) {
	dir := t.TempDir()
	base := put(t, dir, "compose.yml", bareWeb)
	health := put(t, dir, "health.yml", "services:\n  web:\n"+healthcheck)
	ports := put(t, dir, "ports.yml", "services:\n  web:\n    ports: ['80:80']\n")
	for want, files := range map[string][]string{
		"healthcheck": {base},
		"":            {base, health},
		"ports":       {base, health, ports},
	} {
		if got := kindsOf(composecheck.CheckService(composecheck.Stack{Project: "p", ConfigFiles: files}, "web", "app:v2")); got != want {
			t.Errorf("%v: problems %q, want %q", files, got, want)
		}
	}
}

func TestCheckService_NamesAMissingFileOfTheStack(t *testing.T) {
	dir := t.TempDir()
	base := put(t, dir, "compose.yml", bareWeb+healthcheck)
	gone := filepath.Join(dir, "gone")
	for name, stack := range map[string]composecheck.Stack{
		"compose file": {ConfigFiles: []string{base, gone}},
		"env file":     {ConfigFiles: []string{base}, EnvFiles: []string{gone}},
	} {
		got := composecheck.CheckService(stack, "web", "app:v2")
		if kindsOf(got) != composecheck.ProblemComposeNotFound || !strings.Contains(got[0].Message, gone) || !strings.Contains(got[0].Hint, "mount") {
			t.Errorf("%s: %+v, want compose_not_found with the path and the mount hint", name, got)
		}
	}
}

func TestCheckService_ReadsTheStacksEnvFilesInsteadOfTheDotEnv(t *testing.T) {
	dir := t.TempDir()
	base := put(t, dir, "compose.yml", bareWeb+healthcheck+"    hostname: ${NEEDED:?set NEEDED}\n")
	stack := composecheck.FileStack(base)
	if got := kindsOf(composecheck.CheckService(stack, "web", "app:v2")); got != composecheck.ProblemComposeInvalid {
		t.Fatalf("without the variable: %q", got)
	}
	dotEnv := put(t, dir, ".env", "NEEDED=yes\n")
	if got := kindsOf(composecheck.CheckService(stack, "web", "app:v2")); got != "" {
		t.Errorf("with the .env: %q", got)
	}
	if err := os.Remove(dotEnv); err != nil {
		t.Fatal(err)
	}
	stack.EnvFiles = []string{put(t, dir, "prod.env", "NEEDED=yes\n")}
	if got := kindsOf(composecheck.CheckService(stack, "web", "app:v2")); got != "" {
		t.Errorf("with the env file: %q", got)
	}
}

func TestCheckService_BuildOnlyAndDisabledHealthcheck(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"build only":           {"services:\n  web:\n    build: .\n" + healthcheck, ""},
		"healthcheck disabled": {bareWeb + "    healthcheck:\n      disable: true\n", composecheck.ProblemHealthcheck},
	} {
		path := put(t, t.TempDir(), "compose.yml", tc.content)
		if got := kindsOf(composecheck.CheckService(composecheck.FileStack(path), "web", "app:v2")); got != tc.want {
			t.Errorf("%s: problems %q, want %q", name, got, tc.want)
		}
	}
}

func TestARequiredImageTagValidates(t *testing.T) {
	path := put(t, t.TempDir(), "compose.yml", strings.Replace(bareWeb, "app:v1", "${IMAGE_TAG:?set by RollHook}", 1)+healthcheck)
	if got := composecheck.CheckService(composecheck.FileStack(path), "web", "app:v2"); len(got) != 0 {
		t.Errorf("CheckService: %+v", got)
	}
	if got := composecheck.CheckFile(path, ""); len(got) != 1 || got[0].Service != "web" || len(got[0].Problems) != 0 {
		t.Errorf("CheckFile: %+v", got)
	}
}
