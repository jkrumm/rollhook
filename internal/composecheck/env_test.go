package composecheck_test

import (
	"slices"
	"testing"

	"github.com/jkrumm/rollhook/internal/composecheck"
)

func TestEnv_DropsRollHookEnv(t *testing.T) {
	got := composecheck.Env([]string{
		"PATH=/bin", "HOME=/root", "VERSION=1.2.3", "PORT=7700", "DATA_DIR=/data",
		"DOCKER_HOST=unix:///x", "XDG_CONFIG_HOME=/c", "ROLLHOOK_SECRET=s", "LC_ALL=C", "noequals",
	})
	want := []string{"PATH=/bin", "HOME=/root", "DOCKER_HOST=unix:///x", "XDG_CONFIG_HOME=/c", "LC_ALL=C"}
	if !slices.Equal(got, want) {
		t.Errorf("Env = %v, want %v", got, want)
	}
}
