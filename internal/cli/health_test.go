package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestProbeHealth_ExitCodeFollowsTheStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   int
	}{{http.StatusOK, 0}, {http.StatusServiceUnavailable, 1}, {http.StatusNotFound, 1}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/health" {
				t.Errorf("path = %q, want /health", r.URL.Path)
			}
			w.WriteHeader(tc.status)
		}))
		var stderr bytes.Buffer
		if got := probeHealth(srv.URL+"/health", &stderr); got != tc.want {
			t.Errorf("status %d: exit = %d, want %d (stderr %q)", tc.status, got, tc.want, stderr.String())
		}
		srv.Close()
	}
}

func TestProbeHealth_NothingListeningExits1(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()
	var stderr bytes.Buffer
	if got := probeHealth(addr+"/health", &stderr); got != 1 || stderr.Len() == 0 {
		t.Errorf("exit = %d, stderr %q; want 1 with a reason", got, stderr.String())
	}
}

func TestHealth_UsesPORT(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PORT", u.Port())
	var stderr bytes.Buffer
	if code := Health(nil, &stderr); code != 0 {
		t.Errorf("exit = %d, stderr %q; want 0", code, stderr.String())
	}
	if code := Health([]string{"extra"}, &stderr); code != 2 {
		t.Errorf("health with an argument: exit = %d, want 2", code)
	}
}
