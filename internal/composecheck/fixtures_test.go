package composecheck_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jkrumm/rollhook/internal/composecheck"
)

// Each file in e2e/fixtures/validate shows one problem, or two where its name says so.
func TestCheckService_Fixtures(t *testing.T) {
	dir, err := filepath.Abs("../../e2e/fixtures/validate")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		file, service string
		want          []string
	}{
		{"valid.yml", "web", nil},
		{"ports.yml", "web", []string{composecheck.ProblemPorts}},
		{"container-name.yml", "web", []string{composecheck.ProblemContainerName}},
		{"no-healthcheck.yml", "web", []string{composecheck.ProblemHealthcheck}},
		{"hardcoded-image.yml", "web", nil},
		{"invalid.yml", "web", []string{composecheck.ProblemComposeInvalid}},
		{"no-service.yml", "other", []string{composecheck.ProblemServiceNotFound}},
		{"two-problems.yml", "web", []string{composecheck.ProblemPorts, composecheck.ProblemHealthcheck}},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			problems := composecheck.CheckService(composecheck.FileStack(filepath.Join(dir, tc.file)), tc.service, "app:v1")
			var got []string
			for _, p := range problems {
				got = append(got, p.Kind)
				if p.Message == "" || p.Hint == "" {
					t.Errorf("problem %q lacks a message or a hint", p.Kind)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("problems = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("problems = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestCheckService_RelativePathAndMissingFile(t *testing.T) {
	if p := composecheck.CheckService(composecheck.FileStack("compose.yml"), "web", "app:v1"); len(p) != 1 || p[0].Kind != composecheck.ProblemComposePath {
		t.Errorf("relative path: %v", p)
	}
	if p := composecheck.CheckService(composecheck.FileStack("/tmp/rollhook-nonexistent-xyz/compose.yml"), "web", "app:v1"); len(p) != 1 || p[0].Kind != composecheck.ProblemComposeNotFound {
		t.Errorf("missing file: %v", p)
	}
}

func TestCheckFile_WithoutServiceChecksEveryDeployableService(t *testing.T) {
	dir, _ := filepath.Abs("../../e2e/fixtures/validate")

	checks := composecheck.CheckFile(filepath.Join(dir, "two-problems.yml"), "")
	if len(checks) != 1 || checks[0].Service != "web" || len(checks[0].Problems) != 2 {
		t.Errorf("two-problems.yml: %+v", checks)
	}
	checks = composecheck.CheckFile(filepath.Join(dir, "valid.yml"), "")
	if len(checks) != 1 || len(checks[0].Problems) != 0 {
		t.Errorf("valid.yml: %+v", checks)
	}
	// A file with no service that references IMAGE_TAG or carries a label is reported, not passed.
	checks = composecheck.CheckFile(filepath.Join(dir, "hardcoded-image.yml"), "")
	if len(checks) != 1 || checks[0].Service != "" || len(checks[0].Problems) != 1 || checks[0].Problems[0].Kind != composecheck.ProblemNoDeployableService {
		t.Errorf("hardcoded-image.yml: %+v", checks)
	}
}

func TestCheckFile_RollhookLabelMarksADeployableService(t *testing.T) {
	path := writeCompose(t, t.TempDir(), `
services:
  web:
    image: myapp:latest
    labels:
      rollhook.allowed_repos: org/myapp
  db:
    image: postgres:17
`)
	checks := composecheck.CheckFile(path, "")
	if len(checks) != 1 || checks[0].Service != "web" {
		t.Fatalf("expected only web: %+v", checks)
	}
	kinds := map[string]bool{}
	for _, p := range checks[0].Problems {
		kinds[p.Kind] = true
	}
	if len(kinds) != 1 || !kinds[composecheck.ProblemHealthcheck] {
		t.Errorf("problems = %+v", checks[0].Problems)
	}
}

func writeCompose(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write compose: %v", err)
	}
	return path
}
