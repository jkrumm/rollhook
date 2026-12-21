package middleware

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/token"
)

func TestWarnSecretUseOnceADayNamingTheRoute(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	now := time.Date(2026, 12, 21, 23, 0, 0, 0, time.UTC)
	served := 0
	h := WarnSecretUse(testSecret, func() time.Time { return now })(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
	send := func(method, path, authorization string) string {
		logs.Reset()
		req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		return logs.String()
	}
	basic := func(password string) string {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.SetBasicAuth("rollhook", password)
		return req.Header.Get("Authorization")
	}

	push := token.Mint(testSecret, token.Access, token.Claims{Scope: token.Push}, 0)
	for _, other := range []string{"", bearer("nope"), basic("nope"), bearer(push), basic(push), testSecret} {
		if got := send("GET", "/jobs", other); got != "" {
			t.Errorf("Authorization %q warned: %s", other, got)
		}
	}

	got := send("GET", "/v2/", basic(testSecret))
	if !strings.Contains(got, "level=WARN") || !strings.Contains(got, `route="GET /v2/"`) {
		t.Errorf("Basic secret: log = %q", got)
	}
	if strings.Contains(got, testSecret) {
		t.Error("the warning holds the secret")
	}
	if got := send("POST", "/deploy", bearer(testSecret)); got != "" {
		t.Errorf("a second warning on the same day: %s", got)
	}

	now = now.Add(2 * time.Hour) // the next day
	if got := send("POST", "/deploy", bearer(testSecret)); !strings.Contains(got, `route="POST /deploy"`) {
		t.Errorf("Bearer secret on the next day: log = %q", got)
	}
	if served != 9 {
		t.Errorf("served %d of 9 requests: the middleware must refuse nothing", served)
	}
}
