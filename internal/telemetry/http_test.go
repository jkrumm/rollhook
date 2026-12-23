package telemetry_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel/codes"

	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

// A 5xx marks the server span failed and records its status; a 4xx keeps the span ok.
func TestHandler_MarksA5xxFailed(t *testing.T) {
	rec := telemetrytest.Install(t)
	h := telemetry.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/boom" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}), func(*http.Request) bool { return false })
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	for _, p := range []string{"/boom", "/missing"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+p, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}

	seen := map[int64]codes.Code{}
	for _, s := range rec.Spans() {
		for _, kv := range s.Attributes() {
			if kv.Key == "http.response.status_code" {
				seen[kv.Value.AsInt64()] = s.Status().Code
			}
		}
	}
	if code, ok := seen[http.StatusServiceUnavailable]; !ok || code != codes.Error {
		t.Errorf("503 span status = %v (recorded %v), want Error", code, ok)
	}
	if code, ok := seen[http.StatusNotFound]; !ok || code != codes.Unset {
		t.Errorf("404 span status = %v (recorded %v), want Unset", code, ok)
	}
}
