package config

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestWarnRemovedNotifiers_OneLineNamingTheWebhook(t *testing.T) {
	for _, name := range RemovedNotifierEnv {
		t.Setenv(name, "x")
	}
	buf := captureSlog(t)

	set := WarnRemovedNotifiers()

	if len(set) != len(RemovedNotifierEnv) {
		t.Errorf("found %v, want all of %v", set, RemovedNotifierEnv)
	}
	out := strings.TrimSpace(buf.String())
	if strings.Count(out, "\n") != 0 {
		t.Errorf("want exactly one line, got:\n%s", out)
	}
	if !strings.Contains(out, "NOTIFICATION_WEBHOOK_URL") {
		t.Errorf("the line must name the webhook as the replacement: %s", out)
	}
}

func TestWarnRemovedNotifiers_SilentWhenNoneIsSet(t *testing.T) {
	for _, name := range RemovedNotifierEnv {
		t.Setenv(name, "")
	}
	buf := captureSlog(t)

	if set := WarnRemovedNotifiers(); len(set) != 0 || buf.Len() != 0 {
		t.Errorf("found %v, logged %q, want nothing", set, buf.String())
	}
}
