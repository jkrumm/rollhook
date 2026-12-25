package steps_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

func TestValidate_JoinsEveryProblem(t *testing.T) {
	dir, _ := filepath.Abs("../../../e2e/fixtures/validate")
	var logged []string
	err := steps.Validate(composecheck.FileStack(filepath.Join(dir, "two-problems.yml")), "web", "myapp:v1", func(l string) { logged = append(logged, l) })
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
