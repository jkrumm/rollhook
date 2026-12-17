package accesstoken

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/deploytoken"
)

const secret = "test-secret-8"

func TestMintParse_RoundTrip(t *testing.T) {
	for _, scope := range []Scope{Read, Operate} {
		token := Mint(secret, Claims{Scope: scope, Name: "agent one"})
		if !IsAccessToken(token) {
			t.Fatalf("%q has no access-token prefix", token)
		}
		got, ok := Parse(secret, token)
		if !ok || got.Scope != scope || got.Name != "agent one" {
			t.Errorf("Parse(%s) = %+v, %v", scope, got, ok)
		}
	}
}

func TestParse_Refusals(t *testing.T) {
	valid := Mint(secret, Claims{Scope: Read})
	body, mac, _ := strings.Cut(strings.TrimPrefix(valid, Prefix), ".")
	forgedBody := base64.RawURLEncoding.EncodeToString([]byte(`{"scope":"operate"}`))
	badScope := Mint(secret, Claims{Scope: "admin"})

	cases := map[string]string{
		"empty":                    "",
		"no prefix":                strings.TrimPrefix(valid, Prefix),
		"no signature":             Prefix + body,
		"empty signature":          Prefix + body + ".",
		"wrong secret":             Mint("another-secret", Claims{Scope: Read}),
		"body swapped, old mac":    Prefix + forgedBody + "." + mac,
		"unknown scope, signed":    badScope,
		"deploy token":             deploytoken.Mint(secret, deploytoken.Scope{Repo: "r", Project: "p", Service: "s"}),
		"not base64":               Prefix + "!!!." + mac,
		"signature without domain": Prefix + body + "." + signRaw(body),
	}
	for name, token := range cases {
		if _, ok := Parse(secret, token); ok {
			t.Errorf("%s: token was accepted", name)
		}
	}
}

// signRaw signs without the domain prefix: a signature made for another use of the secret must not pass.
func signRaw(body string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(body))
	return hex.EncodeToString(h.Sum(nil))
}

func TestScope_Includes(t *testing.T) {
	cases := []struct {
		have, need Scope
		want       bool
	}{
		{Read, Read, true},
		{Read, Operate, false},
		{Operate, Read, true},
		{Operate, Operate, true},
		{"", Read, false},
		{"admin", Read, false},
	}
	for _, c := range cases {
		if got := c.have.Includes(c.need); got != c.want {
			t.Errorf("%q.Includes(%q) = %v, want %v", c.have, c.need, got, c.want)
		}
	}
}

func TestParseScope(t *testing.T) {
	if s, ok := ParseScope("read"); !ok || s != Read {
		t.Error("read not parsed")
	}
	if s, ok := ParseScope("operate"); !ok || s != Operate {
		t.Error("operate not parsed")
	}
	for _, bad := range []string{"", "admin", "Read", "read,operate"} {
		if _, ok := ParseScope(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}
