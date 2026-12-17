package receiver

import (
	"encoding/base64"
	"fmt"
	"testing"
	"time"
)

const tokenSecret = "test-secret"

func signedToken(secret, repository string, expiry time.Time) string {
	payload := fmt.Sprintf("%d:%s", expiry.Unix(), repository)
	return base64.RawURLEncoding.EncodeToString([]byte(payload + ":" + tokenMAC(secret, payload)))
}

func TestTokenRoundTrip(t *testing.T) {
	// A host:port holds a colon of its own.
	for _, repo := range []string{"team/app", "rollhook.example.com/team/app", "localhost:7700/app"} {
		repository, expiry, ok := parseToken(tokenSecret, MintRegistryToken(tokenSecret, repo))
		if !ok || repository != repo {
			t.Errorf("%s: parseToken = %q, %v", repo, repository, ok)
		}
		if until := time.Until(expiry); until < registryTokenTTL-time.Minute || until > registryTokenTTL {
			t.Errorf("%s: expires in %v", repo, until)
		}
	}
}

func TestTokenRejections(t *testing.T) {
	good := signedToken(tokenSecret, "host/app", time.Now().Add(time.Hour))
	if _, _, ok := parseToken(tokenSecret, good); !ok {
		t.Fatal("a signed token must parse")
	}
	cases := map[string]string{
		"wrong secret":  signedToken("other-secret", "host/app", time.Now().Add(time.Hour)),
		"tampered":      base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:other/app:deadbeef", time.Now().Add(time.Hour).Unix()))),
		"not base64":    "!!!",
		"no colons":     base64.RawURLEncoding.EncodeToString([]byte("nocolons")),
		"one colon":     base64.RawURLEncoding.EncodeToString([]byte("a:b")),
		"bad expiry":    base64.RawURLEncoding.EncodeToString([]byte("x:img:mac")),
		"empty":         "",
		"static secret": tokenSecret,
		"repo swapped":  base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:host/other:%s", time.Now().Add(time.Hour).Unix(), tokenMAC(tokenSecret, fmt.Sprintf("%d:host/app", time.Now().Add(time.Hour).Unix()))))),
	}
	for name, tok := range cases {
		if _, _, ok := parseToken(tokenSecret, tok); ok {
			t.Errorf("%s: parseToken accepted it", name)
		}
	}
}
