package oidc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
)

// A key fetch that never answers ends on its own, so the next token starts another.
func TestVerify_AHangingKeyFetchEnds(t *testing.T) {
	release := make(chan struct{})
	var issuer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/keys"})
			return
		}
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	issuer = srv.URL

	v := oidcpkg.New(issuer, issuer)
	oidcpkg.SetTimeout(v, 100*time.Millisecond)
	now := time.Now().Unix()
	tok, err := signJWT(testKey, map[string]any{"alg": "RS256", "kid": "k"},
		map[string]any{"iss": issuer, "aud": issuer, "iat": now, "exp": now + 60})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := v.Verify(context.Background(), tok)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the token verified without keys")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Verify still waits for the keys")
	}
}
