package steps_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// Each file in e2e/fixtures/validate shows one problem, or two where its name says so.
func TestCheckService_Fixtures(t *testing.T) {
	dir, err := filepath.Abs("../../../e2e/fixtures/validate")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		file, service string
		want          []string
	}{
		{"valid.yml", "web", nil},
		{"ports.yml", "web", []string{steps.ProblemPorts}},
		{"container-name.yml", "web", []string{steps.ProblemContainerName}},
		{"no-healthcheck.yml", "web", []string{steps.ProblemHealthcheck}},
		{"hardcoded-image.yml", "web", []string{steps.ProblemImageTag}},
		{"invalid.yml", "web", []string{steps.ProblemComposeInvalid}},
		{"no-service.yml", "other", []string{steps.ProblemServiceNotFound}},
		{"two-problems.yml", "web", []string{steps.ProblemPorts, steps.ProblemHealthcheck}},
		{"unset-image.yml", "web", []string{steps.ProblemImageUnset}},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			problems := steps.CheckService(filepath.Join(dir, tc.file), tc.service)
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
	if p := steps.CheckService("compose.yml", "web"); len(p) != 1 || p[0].Kind != steps.ProblemComposePath {
		t.Errorf("relative path: %v", p)
	}
	if p := steps.CheckService("/tmp/rollhook-nonexistent-xyz/compose.yml", "web"); len(p) != 1 || p[0].Kind != steps.ProblemComposeNotFound {
		t.Errorf("missing file: %v", p)
	}
}

func TestValidate_JoinsEveryProblem(t *testing.T) {
	dir, _ := filepath.Abs("../../../e2e/fixtures/validate")
	var logged []string
	err := steps.Validate(filepath.Join(dir, "two-problems.yml"), "web", "myapp:v1", func(l string) { logged = append(logged, l) })
	if err == nil || err.Error() == "" {
		t.Fatal("expected an error")
	}
	if len(logged) != 2 {
		t.Errorf("logged %d problem lines, want 2: %v", len(logged), logged)
	}
	for _, want := range []string{"2 problems", "ports", "healthcheck"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestCheckFile_WithoutServiceChecksEveryDeployableService(t *testing.T) {
	dir, _ := filepath.Abs("../../../e2e/fixtures/validate")

	checks := steps.CheckFile(filepath.Join(dir, "two-problems.yml"), "")
	if len(checks) != 1 || checks[0].Service != "web" || len(checks[0].Problems) != 2 {
		t.Errorf("two-problems.yml: %+v", checks)
	}
	checks = steps.CheckFile(filepath.Join(dir, "valid.yml"), "")
	if len(checks) != 1 || len(checks[0].Problems) != 0 {
		t.Errorf("valid.yml: %+v", checks)
	}
	// A file with no service that references IMAGE_TAG or carries a label is reported, not passed.
	checks = steps.CheckFile(filepath.Join(dir, "hardcoded-image.yml"), "")
	if len(checks) != 1 || checks[0].Service != "" || len(checks[0].Problems) != 1 || checks[0].Problems[0].Kind != steps.ProblemNoDeployableService {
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
	checks := steps.CheckFile(path, "")
	if len(checks) != 1 || checks[0].Service != "web" {
		t.Fatalf("expected only web: %+v", checks)
	}
	kinds := map[string]bool{}
	for _, p := range checks[0].Problems {
		kinds[p.Kind] = true
	}
	if !kinds[steps.ProblemImageTag] || !kinds[steps.ProblemHealthcheck] {
		t.Errorf("problems = %+v", checks[0].Problems)
	}
}
