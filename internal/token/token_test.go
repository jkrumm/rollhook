package token

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

const secret = "test-secret-8"

var (
	deployClaims = Claims{Repo: "ghcr.io/org/myapp", Project: "proj", Service: "web"}
	t0           = time.Unix(1_800_000_000, 0)
)

// The fixtures below were minted by the code that preceded this package
// (internal/deploytoken, internal/accesstoken and internal/receiver) with the
// secret "fixture-secret"; the deploy and registry tokens expire at 4102444800
// (2100-01-01). They pin the wire formats: a token minted before the merge must
// still verify, and what this package mints must stay byte-identical.
const (
	fixtureSecret = "fixture-secret"
	fixtureExp    = 4102444800

	fixtureDeploy      = "rhd_eyJyZXBvIjoiZ2hjci5pby9vcmcvbXlhcHAiLCJwcm9qZWN0IjoicHJvaiIsInNlcnZpY2UiOiJ3ZWIiLCJleHAiOjQxMDI0NDQ4MDB9.5fbd68fad35b2e15d58b34d5f7ee40642f5ab08524eb389e82ac4e52c5ae88e7"
	fixtureAccessRead  = "rha_eyJzY29wZSI6InJlYWQifQ.5bde1c3d98a07bd75e1189b480d06f37ab3ba36ccc8c211c54085ac71b28b022"
	fixtureAccessOp    = "rha_eyJzY29wZSI6Im9wZXJhdGUiLCJuYW1lIjoiY2kgYWdlbnQifQ.12b09fe86094b1f3002e8762ab970b8961ba04b43d7fce17aa92afc7c11fa0c2"
	fixtureRegistry    = "NDEwMjQ0NDgwMDpyb2xsaG9vay5leGFtcGxlLmNvbTo4NDQzL3RlYW0vYXBwOjVkZjZkMzdmYzkxMjMzMmVhOWE1N2YzNmIxYmVjMzAxYmI5MzVhNmFjZGZmN2UwMDc3MGFhNjRhNGRhODE5OGQ"
	fixtureRegistryOf  = "rollhook.example.com:8443/team/app"
	fixtureDeployRepo  = "ghcr.io/org/myapp"
	fixtureAccessOpNam = "ci agent"
)

func TestTokensMintedBeforeTheMergeStillVerify(t *testing.T) {
	now := time.Now()

	d, ok := Parse(fixtureSecret, Deploy, fixtureDeploy, now)
	if !ok || d.Kind != Deploy || d.Repo != fixtureDeployRepo || d.Project != "proj" || d.Service != "web" || d.Expires.Unix() != fixtureExp {
		t.Errorf("deploy fixture: %+v, %v", d, ok)
	}
	if r, ok := Parse(fixtureSecret, Access, fixtureAccessRead, now); !ok || r.Kind != Access || r.Scope != Read || r.Name != "" {
		t.Errorf("read fixture: %+v, %v", r, ok)
	}
	if o, ok := Parse(fixtureSecret, Access, fixtureAccessOp, now); !ok || o.Scope != Operate || o.Name != fixtureAccessOpNam {
		t.Errorf("operate fixture: %+v, %v", o, ok)
	}
	if g, ok := Parse(fixtureSecret, Registry, fixtureRegistry, now); !ok || g.Kind != Registry || g.Repo != fixtureRegistryOf || g.Expires.Unix() != fixtureExp {
		t.Errorf("registry fixture: %+v, %v", g, ok)
	}
}

func TestMintIsByteIdenticalToTheFormatsBeforeTheMerge(t *testing.T) {
	exp := time.Unix(fixtureExp, 0)
	for name, c := range map[string]struct {
		got, want string
	}{
		"deploy":         {mintAt(fixtureSecret, Deploy, Claims{Repo: fixtureDeployRepo, Project: "proj", Service: "web"}, exp), fixtureDeploy},
		"access read":    {Mint(fixtureSecret, Access, Claims{Scope: Read}, 0), fixtureAccessRead},
		"access operate": {Mint(fixtureSecret, Access, Claims{Scope: Operate, Name: fixtureAccessOpNam}, 0), fixtureAccessOp},
		"registry":       {mintAt(fixtureSecret, Registry, Claims{Repo: fixtureRegistryOf}, exp), fixtureRegistry},
	} {
		if c.got != c.want {
			t.Errorf("%s: minted %q, want %q", name, c.got, c.want)
		}
	}
}

func TestMintParseRoundTrip(t *testing.T) {
	d := Mint(secret, Deploy, deployClaims, DeployTTL)
	if strings.Contains(d, secret) {
		t.Fatal("token must not embed the secret")
	}
	if k, ok := KindOf(d); !ok || k != Deploy {
		t.Fatalf("KindOf(deploy) = %v, %v", k, ok)
	}
	got, ok := Parse(secret, Deploy, d, time.Now())
	if !ok || got.Repo != deployClaims.Repo || got.Project != "proj" || got.Service != "web" {
		t.Fatalf("deploy Parse = %+v, %v", got, ok)
	}
	if until := time.Until(got.Expires); until < DeployTTL-time.Minute || until > DeployTTL {
		t.Errorf("deploy token expires in %v", until)
	}

	for _, scope := range []Scope{Read, Operate} {
		a := Mint(secret, Access, Claims{Scope: scope, Name: "agent one"}, 0)
		if k, ok := KindOf(a); !ok || k != Access {
			t.Fatalf("KindOf(access) = %v, %v", k, ok)
		}
		got, ok := Parse(secret, Access, a, time.Now())
		if !ok || got.Scope != scope || got.Name != "agent one" || !got.Expires.IsZero() {
			t.Errorf("access Parse(%s) = %+v, %v", scope, got, ok)
		}
	}

	// A host:port holds a colon of its own.
	for _, repo := range []string{"team/app", "rollhook.example.com/team/app", "localhost:7700/app"} {
		r := Mint(secret, Registry, Claims{Repo: repo}, RegistryTTL)
		if _, ok := KindOf(r); ok {
			t.Errorf("a registry token has no bearer prefix: %q", r)
		}
		got, ok := Parse(secret, Registry, r, time.Now())
		if !ok || got.Repo != repo {
			t.Errorf("registry Parse(%s) = %+v, %v", repo, got, ok)
		}
		if until := time.Until(got.Expires); until < RegistryTTL-time.Minute || until > RegistryTTL {
			t.Errorf("%s: registry token expires in %v", repo, until)
		}
	}
}

func TestExpiry(t *testing.T) {
	for _, kind := range []Kind{Deploy, Registry} {
		tok := mintAt(secret, kind, Claims{Repo: "r", Project: "p", Service: "s"}, t0)
		if _, ok := Parse(secret, kind, tok, t0); !ok {
			t.Errorf("kind %d: refused at its expiry second", kind)
		}
		if _, ok := Parse(secret, kind, tok, t0.Add(time.Second)); ok {
			t.Errorf("kind %d: accepted after its expiry", kind)
		}
	}
	a := Mint(secret, Access, Claims{Scope: Read}, 0)
	if _, ok := Parse(secret, Access, a, t0.Add(1000*24*time.Hour)); !ok {
		t.Error("an access token without a ttl never expires")
	}
	b := mintAt(secret, Access, Claims{Scope: Push}, t0)
	if c, ok := Parse(secret, Access, b, t0); !ok || !c.Expires.Equal(t0) {
		t.Errorf("an access token at its expiry second: %+v, %v", c, ok)
	}
	if _, ok := Parse(secret, Access, b, t0.Add(time.Second)); ok {
		t.Error("an access token with a ttl is accepted after its expiry")
	}
	if at, ok := ExpiredAccess(secret, b, t0.Add(time.Second)); !ok || !at.Equal(t0) {
		t.Errorf("ExpiredAccess = %v, %v", at, ok)
	}
	for name, tok := range map[string]string{"live": b, "no expiry": a, "forged": b + "0"} {
		if _, ok := ExpiredAccess(secret, tok, t0); ok {
			t.Errorf("ExpiredAccess(%s) reported an expiry", name)
		}
	}
}

func TestParseRefusals(t *testing.T) {
	now := time.Now()
	deploy := Mint(secret, Deploy, deployClaims, DeployTTL)
	access := Mint(secret, Access, Claims{Scope: Read}, 0)
	registry := Mint(secret, Registry, Claims{Repo: "rollhook.example.com/myapp"}, RegistryTTL)
	dBody, dMac, _ := strings.Cut(strings.TrimPrefix(deploy, deployPrefix), ".")
	aBody, aMac, _ := strings.Cut(strings.TrimPrefix(access, accessPrefix), ".")
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	future := now.Add(time.Hour).Unix()
	otherKind := Mint(secret, Deploy, Claims{Repo: "other", Project: "p", Service: "s"}, DeployTTL)
	otherBody, _, _ := strings.Cut(strings.TrimPrefix(otherKind, deployPrefix), ".")

	cases := []struct {
		name string
		kind Kind
		tok  string
	}{
		{"deploy: empty", Deploy, ""},
		{"deploy: static secret", Deploy, secret},
		{"deploy: wrong secret", Deploy, Mint("other-secret", Deploy, deployClaims, DeployTTL)},
		{"deploy: swapped payload", Deploy, deployPrefix + otherBody + "." + dMac},
		{"deploy: no signature", Deploy, deployPrefix + dBody},
		{"deploy: empty signature", Deploy, deployPrefix + dBody + "."},
		{"deploy: not base64", Deploy, deployPrefix + "!!!." + dMac},
		{"deploy: expired", Deploy, mintAt(secret, Deploy, deployClaims, now.Add(-time.Second))},
		{"deploy: empty scope", Deploy, Mint(secret, Deploy, Claims{}, DeployTTL)},
		{"deploy: access token", Deploy, access},
		{"deploy: registry token", Deploy, registry},
		{"access: empty", Access, ""},
		{"access: no prefix", Access, strings.TrimPrefix(access, accessPrefix)},
		{"access: no signature", Access, accessPrefix + aBody},
		{"access: wrong secret", Access, Mint("another-secret", Access, Claims{Scope: Read}, 0)},
		{"access: body swapped, old mac", Access, accessPrefix + base64.RawURLEncoding.EncodeToString([]byte(`{"scope":"operate"}`)) + "." + aMac},
		{"access: unknown scope, signed", Access, Mint(secret, Access, Claims{Scope: "admin"}, 0)},
		{"access: deploy token", Access, deploy},
		{"access: signature of the deploy domain", Access, accessPrefix + aBody + "." + mac(secret, deployDomain, aBody)},
		{"access: signature without a domain", Access, accessPrefix + aBody + "." + mac(secret, "", aBody)},
		{"registry: wrong secret", Registry, Mint("other-secret", Registry, Claims{Repo: "host/app"}, RegistryTTL)},
		{"registry: tampered", Registry, enc(fmt.Sprintf("%d:other/app:deadbeef", future))},
		{"registry: repo swapped", Registry, enc(fmt.Sprintf("%d:host/other:%s", future, mac(secret, registryDomain, fmt.Sprintf("%d:host/app", future))))},
		{"registry: not base64", Registry, "!!!"},
		{"registry: no colons", Registry, enc("nocolons")},
		{"registry: one colon", Registry, enc("a:b")},
		{"registry: bad expiry", Registry, enc("x:img:mac")},
		{"registry: empty", Registry, ""},
		{"registry: static secret", Registry, secret},
		{"registry: deploy token", Registry, deploy},
		{"unknown kind", 0, deploy},
	}
	for _, tc := range cases {
		if _, ok := Parse(secret, tc.kind, tc.tok, now); ok {
			t.Errorf("%s: Parse accepted %q", tc.name, tc.tok)
		}
	}
}

func TestMintPanicsOnUnknownKind(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Mint of an unknown kind did not panic")
		}
	}()
	Mint(secret, 0, Claims{}, time.Hour)
}

func TestKindOf(t *testing.T) {
	for _, bearer := range []string{"", secret, "eyJhbGciOiJSUzI1NiJ9.e30.sig", "RHD_x", " rhd_x"} {
		if k, ok := KindOf(bearer); ok {
			t.Errorf("KindOf(%q) = %v", bearer, k)
		}
	}
}

func TestScope(t *testing.T) {
	cases := []struct {
		have, need Scope
		want       bool
	}{
		{Read, Read, true},
		{Read, Operate, false},
		{Operate, Read, true},
		{Operate, Operate, true},
		{Operate, Push, false},
		{Read, Push, false},
		{Push, Read, true},
		{Push, Operate, true},
		{Push, Push, true},
		{"", Read, false},
		{"admin", Read, false},
	}
	for _, c := range cases {
		if got := c.have.Includes(c.need); got != c.want {
			t.Errorf("%q.Includes(%q) = %v, want %v", c.have, c.need, got, c.want)
		}
	}
	for _, s := range []string{"read", "operate", "push"} {
		if got, ok := ParseScope(s); !ok || string(got) != s {
			t.Errorf("ParseScope(%q) = %q, %v", s, got, ok)
		}
	}
	for _, bad := range []string{"", "admin", "Read", "read,operate"} {
		if _, ok := ParseScope(bad); ok {
			t.Errorf("ParseScope(%q) parsed", bad)
		}
	}
}

func TestContext(t *testing.T) {
	bg := context.Background()
	if _, ok := DeployFromContext(bg); ok {
		t.Fatal("empty context reported a deploy token")
	}
	if _, ok := AccessFromContext(bg); ok {
		t.Fatal("empty context reported an access token")
	}
	d := WithClaims(bg, Claims{Kind: Deploy, Repo: "r"})
	if c, ok := DeployFromContext(d); !ok || c.Repo != "r" {
		t.Errorf("DeployFromContext = %+v, %v", c, ok)
	}
	if _, ok := AccessFromContext(d); ok {
		t.Error("a deploy token reported as an access token")
	}
	a := WithClaims(bg, Claims{Kind: Access, Scope: Operate})
	if c, ok := AccessFromContext(a); !ok || c.Scope != Operate {
		t.Errorf("AccessFromContext = %+v, %v", c, ok)
	}
	if _, ok := DeployFromContext(a); ok {
		t.Error("an access token reported as a deploy token")
	}
}
