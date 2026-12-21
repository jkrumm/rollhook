package config

import (
	"errors"
	"testing"
	"time"
)

func TestLoad_Defaults(t *testing.T) {
	for _, k := range []string{
		"DATA_DIR", "ROLLHOOK_HEALTH_TIMEOUT_MS", "ROLLHOOK_DRAIN_DELAY_MS",
		"ROLLHOOK_IMAGE_KEEP_COUNT", "ROLLHOOK_LOG_RETENTION_DAYS", "ROLLHOOK_APPS_DIR",
	} {
		t.Setenv(k, "")
	}
	want := Config{
		DataDir: "data", HealthTimeoutMS: 60_000, DrainDelayMS: 5_000, ImageKeepCount: 5,
		LogRetentionDays: 30,
	}
	if got := Load(); got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

func TestLoad_AppsDir(t *testing.T) {
	t.Setenv("ROLLHOOK_APPS_DIR", " /srv/stacks/ ")
	if got := Load().AppsDir; got != "/srv/stacks" {
		t.Errorf("AppsDir = %q, want /srv/stacks", got)
	}
	// compose is run with the file's absolute path, so a relative directory is ignored
	t.Setenv("ROLLHOOK_APPS_DIR", "stacks")
	if got := Load().AppsDir; got != "" {
		t.Errorf("relative AppsDir = %q, want empty", got)
	}
}

func TestLoad_ValidValues(t *testing.T) {
	t.Setenv("DATA_DIR", "/data")
	t.Setenv("ROLLHOOK_HEALTH_TIMEOUT_MS", "30000")
	t.Setenv("ROLLHOOK_DRAIN_DELAY_MS", "1500")
	t.Setenv("ROLLHOOK_IMAGE_KEEP_COUNT", "9")
	t.Setenv("ROLLHOOK_LOG_RETENTION_DAYS", "7")
	want := Config{
		DataDir: "/data", HealthTimeoutMS: 30000, DrainDelayMS: 1500,
		ImageKeepCount: 9, LogRetentionDays: 7,
	}
	if got := Load(); got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

func TestLoad_PositiveOnlyRejectsNonPositive(t *testing.T) {
	for _, v := range []string{"0", "-1", "abc", "1.5"} {
		t.Setenv("ROLLHOOK_HEALTH_TIMEOUT_MS", v)
		got := Load()
		if got.HealthTimeoutMS != DefaultHealthTimeoutMS {
			t.Errorf("health=%q -> %d, want default", v, got.HealthTimeoutMS)
		}
	}
}

func TestLoad_ZeroAllowedForDisableKnobs(t *testing.T) {
	t.Setenv("ROLLHOOK_IMAGE_KEEP_COUNT", "0")
	t.Setenv("ROLLHOOK_LOG_RETENTION_DAYS", "0")
	got := Load()
	if got.ImageKeepCount != 0 || got.LogRetentionDays != 0 {
		t.Errorf("zero must pass through for disable knobs, got %+v", got)
	}
}

func TestLoad_DisableKnobsRejectNegativeAndGarbage(t *testing.T) {
	for _, v := range []string{"-1", "abc"} {
		t.Setenv("ROLLHOOK_IMAGE_KEEP_COUNT", v)
		t.Setenv("ROLLHOOK_LOG_RETENTION_DAYS", v)
		got := Load()
		if got.ImageKeepCount != DefaultImageKeepCount || got.LogRetentionDays != DefaultLogRetentionDays {
			t.Errorf("value %q must fall back to defaults, got %+v", v, got)
		}
	}
}

func TestSyncTimeout(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want time.Duration
	}{
		{"zero config uses default health", Config{}, 60*time.Second + 5*time.Minute},
		{"derived from health", Config{HealthTimeoutMS: 120_000}, 7 * time.Minute},
	}
	for _, tt := range tests {
		if got := tt.cfg.SyncTimeout(); got != tt.want {
			t.Errorf("%s: SyncTimeout() = %s, want %s", tt.name, got, tt.want)
		}
	}
}

func TestLoad_DrainDelay(t *testing.T) {
	tests := []struct {
		env  string
		want int
	}{
		{"", DefaultDrainDelayMS},
		{"2000", 2000},
		{"0", 0},
		{"-1", DefaultDrainDelayMS},
		{"abc", DefaultDrainDelayMS},
	}
	for _, tt := range tests {
		t.Setenv("ROLLHOOK_DRAIN_DELAY_MS", tt.env)
		if got := Load().DrainDelayMS; got != tt.want {
			t.Errorf("drain=%q -> %d, want %d", tt.env, got, tt.want)
		}
	}
}

func TestSecret(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", "abcdefg")
	if got, err := Secret(); err != nil || got != "abcdefg" {
		t.Errorf("Secret() = %q, %v", got, err)
	}
	for _, short := range []string{"", "abcdef"} {
		t.Setenv("ROLLHOOK_SECRET", short)
		if _, err := Secret(); !errors.Is(err, ErrSecret) {
			t.Errorf("Secret() with %q = %v, want ErrSecret", short, err)
		}
	}
}

func TestPublicURL(t *testing.T) {
	for _, ok := range []string{"https://rollhook.example.com", "http://localhost:7700", "https://rollhook.example.com/"} {
		t.Setenv("ROLLHOOK_URL", ok)
		if got, err := PublicURL(); err != nil || got != ok {
			t.Errorf("PublicURL() with %q = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", "rollhook.example.com", "ftp://rollhook.example.com", "https://", "::not a url::", "https://exa_mple.com", "http://[::1]:7700"} {
		t.Setenv("ROLLHOOK_URL", bad)
		if _, err := PublicURL(); !errors.Is(err, ErrPublicURL) {
			t.Errorf("PublicURL() with %q = %v, want ErrPublicURL", bad, err)
		}
	}
}
