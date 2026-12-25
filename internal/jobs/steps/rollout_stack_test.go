package steps

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jkrumm/rollhook/internal/composecheck"
)

// Compose gets the project name and every file the stack was started with, the image override last.
func TestRollout_NamesTheStackAsItWasStarted(t *testing.T) {
	fastTiming(t)
	f := newFake("new1")
	stack := composecheck.Stack{
		Project:     "proj",
		ConfigFiles: []string{"/srv/other/compose.yml", "/srv/prod/extra.yml"},
		EnvFiles:    []string{"/srv/other/base.env", "/srv/prod/prod.env"},
	}
	var dir string
	var args []string
	err := rollout(context.Background(), f, func(_ context.Context, d string, _ []string, a ...string) ([]byte, error) {
		dir, args = d, a
		add(f, "new1", "running")
		return nil, nil
	}, stack, "web", "app:v2", 2000, 0, func(string) {}, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "proj", "--env-file", "/srv/other/base.env", "--env-file", "/srv/prod/prod.env", "-f", "/srv/other/compose.yml", "-f", "/srv/prod/extra.yml", "-f"}
	if len(args) < len(want)+2 || !slices.Equal(args[:len(want)], want) {
		t.Fatalf("args = %v, want them to start with %v", args, want)
	}
	override := args[len(want)]
	if filepath.Base(override) != overrideFile || args[len(want)+1] != "up" {
		t.Errorf("args = %v, want the override last, then up", args)
	}
	if dir != "/srv/other" {
		t.Errorf("dir = %q, want the first file's", dir)
	}

	// Compose writes these paths into the new containers' label: the next deploy must not pass the override again.
	label := map[string]string{labelConfigFiles: "/srv/other/compose.yml,/srv/prod/extra.yml," + override}
	if got := ConfigFiles(label); !slices.Equal(got, stack.ConfigFiles) {
		t.Errorf("files of the next deploy = %v, want %v", got, stack.ConfigFiles)
	}
}
