package telemetry_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/codes"

	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

// A panic in a handler fails its span and is logged at ERROR.
func TestRecover_APanicFailsTheSpanAndLogsAnError(t *testing.T) {
	rec := telemetrytest.Install(t)
	var log bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	r := chi.NewRouter()
	r.Use(telemetry.RoutePattern, telemetry.Recover)
	r.Get("/boom", func(http.ResponseWriter, *http.Request) { panic("kaboom") })
	srv := httptest.NewServer(telemetry.Handler(r, func(*http.Request) bool { return false }))
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/boom", nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		t.Errorf("the connection was answered with %d", resp.StatusCode)
	}
	srv.Close()

	if code := rec.Span(t, "GET /boom").Status().Code; code != codes.Error {
		t.Errorf("span status = %v, want Error", code)
	}
	if !strings.Contains(log.String(), "level=ERROR") || !strings.Contains(log.String(), "kaboom") {
		t.Errorf("log = %q", log.String())
	}
}
