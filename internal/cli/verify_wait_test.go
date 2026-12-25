package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// flaky serves f, but answers the nth request (from 1) with what fault returns: 0 passes it on,
// -1 cuts the connection, anything else is that status with a proxy's body.
func flaky(t *testing.T, f *fake, fault func(path string, n int) int) (string, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch status := fault(r.URL.Path, int(n.Add(1))); status {
		case 0:
			f.ServeHTTP(w, r)
		case -1:
			panic(http.ErrAbortHandler)
		default:
			http.Error(w, "from the proxy", status)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

func waitVerify(t *testing.T, url, timeout string) result {
	t.Helper()
	return callAs(t, Env{URL: url, Token: testToken, VerifyPoll: 10 * time.Millisecond}, "verify", "api", "--sha", "b7710fe", "--wait", "--timeout", timeout, "--format", "plain")
}

func TestVerify_WaitOutlastsABadAnswer(t *testing.T) {
	for name, status := range map[string]int{"network": -1, "429": 429, "502": 502, "503": 503} {
		t.Run(name, func(t *testing.T) {
			// The first look, then the log stream and the job read behind it, then every look.
			url, _ := flaky(t, deployingFake(), func(_ string, n int) int {
				if n == 1 || n == 3 {
					return status
				}
				return 0
			})
			if res := waitVerify(t, url, "10s"); res.code != 0 {
				t.Errorf("%+v", res)
			}
		})
	}
	t.Run("a 404 of a proxy after one good answer", func(t *testing.T) {
		url, _ := flaky(t, deployingFake(), func(_ string, n int) int {
			if n == 2 || n == 3 {
				return 404
			}
			return 0
		})
		if res := waitVerify(t, url, "10s"); res.code != 0 {
			t.Errorf("%+v", res)
		}
	})
}

func TestVerify_WaitEndsOnARefusal(t *testing.T) {
	for name, tt := range map[string]struct{ status, exit int }{
		"401": {401, ExitUnauthorised}, "403": {403, ExitUnauthorised}, "404 before any answer": {404, ExitServerVersion},
	} {
		t.Run(name, func(t *testing.T) {
			url, n := flaky(t, deployingFake(), func(string, int) int { return tt.status })
			if res := waitVerify(t, url, "10s"); res.code != tt.exit || n.Load() != 1 {
				t.Errorf("after %d requests: %+v", n.Load(), res)
			}
		})
	}
	t.Run("no service", func(t *testing.T) {
		f := deployingFake()
		f.afterLogs = map[string]func(*fake){idC: func(f *fake) { f.services = f.services[1:] }}
		if res := waitVerify(t, serve(t, f), "10s"); res.code != ExitNotFound {
			t.Errorf("%+v", res)
		}
	})
}

func TestVerify_WaitTimeoutCarriesTheLastError(t *testing.T) {
	url, _ := flaky(t, newFake(), func(string, int) int { return 503 })
	res := waitVerify(t, url, "100ms")
	if res.code != ExitPending || !strings.Contains(res.errOut, "503") {
		t.Errorf("%+v", res)
	}
}
