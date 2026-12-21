// Package config parses RollHook's tunable environment variables once at
// startup and hands the typed result down to the components that need it, so
// no other package re-reads or re-validates these variables.
package config

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultDataDir          = "data"
	DefaultHealthTimeoutMS  = 60_000
	DefaultDrainDelayMS     = 5_000
	DefaultImageKeepCount   = 5
	DefaultLogRetentionDays = 30

	// syncTimeoutBuffer is added to the health timeout for image pull and queue wait.
	syncTimeoutBuffer = 5 * time.Minute
)

// Config holds the parsed runtime configuration.
type Config struct {
	DataDir string // DATA_DIR

	HealthTimeoutMS int // ROLLHOOK_HEALTH_TIMEOUT_MS (positive)
	SyncTimeoutMin  int // ROLLHOOK_SYNC_TIMEOUT_MIN (positive); 0 = derive from the health timeout
	DrainDelayMS    int // ROLLHOOK_DRAIN_DELAY_MS; 0 = drain old containers immediately

	// AppsDir is a directory of app compose files (ROLLHOOK_APPS_DIR, absolute); "" = discover containers only, no compose file.
	// With it, an app that has no container at all is found by its compose file there, one level deep.
	AppsDir string

	// Zero is a documented "disable" escape hatch for these two.
	ImageKeepCount   int // ROLLHOOK_IMAGE_KEEP_COUNT
	LogRetentionDays int // ROLLHOOK_LOG_RETENTION_DAYS
}

// MinSecretLen is the shortest ROLLHOOK_SECRET the server and "token create" accept.
const MinSecretLen = 7

// ErrSecret is the failure of Secret.
var ErrSecret = errors.New("ROLLHOOK_SECRET must be set and at least 7 characters")

// Secret reads ROLLHOOK_SECRET, which signs every token the server accepts.
func Secret() (string, error) {
	secret := os.Getenv("ROLLHOOK_SECRET")
	if len(secret) < MinSecretLen {
		return "", ErrSecret
	}
	return secret, nil
}

// RemovedNotifierEnv are the notification variables an earlier RollHook read
// and this one ignores: Pushover and Slack are gone, the generic webhook
// (NOTIFICATION_WEBHOOK_URL) replaces them.
var RemovedNotifierEnv = []string{"PUSHOVER_USER_KEY", "PUSHOVER_APP_TOKEN", "SLACK_WEBHOOK_URL"}

// WarnRemovedNotifiers logs one line when a variable of RemovedNotifierEnv is set.
// It returns the names it found, for the caller's test.
func WarnRemovedNotifiers() []string {
	var set []string
	for _, name := range RemovedNotifierEnv {
		if os.Getenv(name) != "" {
			set = append(set, name)
		}
	}
	if len(set) > 0 {
		slog.Warn("ignoring removed notification variables: send to NOTIFICATION_WEBHOOK_URL instead", "vars", set)
	}
	return set
}

// Load reads the environment. Unset, unparseable or out-of-range values fall
// back to their defaults (with a warning for non-empty bad values).
func Load() Config {
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = DefaultDataDir
	}
	return Config{
		DataDir:          dataDir,
		AppsDir:          envAbsDir("ROLLHOOK_APPS_DIR"),
		HealthTimeoutMS:  envInt("ROLLHOOK_HEALTH_TIMEOUT_MS", DefaultHealthTimeoutMS, false),
		SyncTimeoutMin:   envInt("ROLLHOOK_SYNC_TIMEOUT_MIN", 0, false),
		DrainDelayMS:     envInt("ROLLHOOK_DRAIN_DELAY_MS", DefaultDrainDelayMS, true),
		ImageKeepCount:   envInt("ROLLHOOK_IMAGE_KEEP_COUNT", DefaultImageKeepCount, true),
		LogRetentionDays: envInt("ROLLHOOK_LOG_RETENTION_DAYS", DefaultLogRetentionDays, true),
	}
}

// SyncTimeout is how long a synchronous /deploy waits for its job: the explicit
// override if set, otherwise the health timeout plus a pull/queue buffer.
func (c Config) SyncTimeout() time.Duration {
	if c.SyncTimeoutMin > 0 {
		return time.Duration(c.SyncTimeoutMin) * time.Minute
	}
	healthMS := c.HealthTimeoutMS
	if healthMS <= 0 {
		healthMS = DefaultHealthTimeoutMS
	}
	return time.Duration(healthMS)*time.Millisecond + syncTimeoutBuffer
}

// envAbsDir reads a directory env var. Unset yields "", and so does a relative path (with a warning):
// the compose path RollHook hands to docker compose must be absolute.
func envAbsDir(key string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return ""
	}
	if !filepath.IsAbs(v) {
		slog.Warn("invalid env var, ignoring: not an absolute path", "var", key, "value", v)
		return ""
	}
	return filepath.Clean(v)
}

// envInt reads an integer env var. Unset, unparseable or negative values (and
// zero unless allowZero) yield defaultVal.
func envInt(key string, defaultVal int, allowZero bool) int {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || (n == 0 && !allowZero) {
		slog.Warn("invalid env var, using default", "var", key, "value", v, "default", defaultVal)
		return defaultVal
	}
	return n
}
