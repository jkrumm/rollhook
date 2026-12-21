package steps

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestScaleTarget(t *testing.T) {
	tests := []struct {
		current int
		want    int
	}{
		{0, 1}, // first deploy: start 1, not 0
		{1, 2}, // 1 old → 2 total (1 old + 1 new)
		{2, 4}, // 2 old → 4 total
		{3, 6},
	}
	for _, tt := range tests {
		got := scaleTarget(tt.current)
		if got != tt.want {
			t.Errorf("scaleTarget(%d) = %d, want %d", tt.current, got, tt.want)
		}
	}
}

// The new image reaches Compose as a second file in a private directory: no .env is read, copied or passed, and
// the directory is gone when the rollout ends.
func TestRollout_ImageTravelsInAnOverrideFile(t *testing.T) {
	fastTiming(t)
	f := newFake("new1")
	var (
		args    []string
		env     []string
		doc     []byte
		dirMode os.FileMode
	)
	err := runRollout(t, context.Background(), f, func(_ context.Context, _ string, e []string, a ...string) ([]byte, error) {
		args, env = a, e
		i := slices.Index(a, "-f")
		i = slices.Index(a[i+1:], "-f") + i + 1
		var rerr error
		if doc, rerr = os.ReadFile(a[i+1]); rerr != nil {
			t.Errorf("read the override: %v", rerr)
		}
		if info, serr := os.Stat(filepath.Dir(a[i+1])); serr == nil {
			dirMode = info.Mode().Perm()
		}
		add(f, "new1", "running")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("rollout: %v", err)
	}
	if slices.Contains(args, "--env-file") {
		t.Errorf("compose args = %v, want no --env-file", args)
	}
	if want := "services:\n    web:\n        image: app:v2\n"; string(doc) != want {
		t.Errorf("override = %q, want %q", doc, want)
	}
	if want := []string{"IMAGE_TAG=app:v2"}; !slices.Equal(env, want) {
		t.Errorf("env = %v, want %v", env, want)
	}
	if dirMode != 0o700 {
		t.Errorf("override directory mode = %v, want 0700", dirMode)
	}
	override := args[slices.Index(args, "-f")+3]
	if _, err := os.Stat(filepath.Dir(override)); !os.IsNotExist(err) {
		t.Errorf("override directory still exists after the rollout: %v", err)
	}
}
