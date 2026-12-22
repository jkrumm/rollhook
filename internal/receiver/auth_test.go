package receiver

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/token"
)

// registryToken mints a push credential for repo that expires at expiry.
func registryToken(secret, repo string, expiry time.Time) string {
	return token.Mint(secret, token.Registry, token.Claims{Repo: repo}, time.Until(expiry))
}

// freshRegistryToken mints a push credential valid for its full lifetime.
func freshRegistryToken(secret, repo string) string {
	return token.Mint(secret, token.Registry, token.Claims{Repo: repo}, token.RegistryTTL)
}

func TestPingNeedsCredentials(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)

	resp := c.with("", "").do("GET", "/v2/", nil)
	if got := resp.Header.Get("WWW-Authenticate"); !strings.HasPrefix(got, "Basic ") {
		t.Errorf("WWW-Authenticate = %q", got)
	}
	body := expect(t, resp, 401)
	if !strings.Contains(body, "UNAUTHORIZED") {
		t.Errorf("body = %s", body)
	}
	expect(t, c.do("GET", "/v2/", nil), 200)
	expect(t, c.do("GET", "/v2", nil), 200)
	expect(t, c.with("wrong", "").do("GET", "/v2/", nil), 401)
}

func TestBearerAndBasicAreAccepted(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", "Bearer "+pushToken), 200)
	for _, user := range []string{"", "rollhook", "anyone"} {
		basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pushToken))
		expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", basic), 200)
	}
	for _, bad := range []string{"Bearer ", "Basic !!!", "Basic " + base64.StdEncoding.EncodeToString([]byte("nocolon")), "Basic " + base64.StdEncoding.EncodeToString([]byte("user:")), "Token x"} {
		expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", bad), 401)
	}
}

// ROLLHOOK_SECRET signs tokens and is no login: not as a Bearer token, not as a Docker password.
func TestSecretIsNoCredential(t *testing.T) {
	env := newEnv(t)
	c := env.client(t).with("", "")
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("rollhook:"+testSecret))
	for _, header := range []string{"Bearer " + testSecret, basic} {
		expect(t, c.do("GET", "/v2/", nil, "Authorization", header), 401)
		expect(t, c.do("POST", "/v2/team/app/blobs/uploads/", nil, "Authorization", header), 401)
	}
}

func TestScopedTokenIsBoundToHostAndRepository(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	tok := freshRegistryToken(testSecret, strings.TrimPrefix(env.srv.URL, "http://")+"/team/app")

	// The token's host is the server's public host: allowed for its repository only.
	scoped := c.with(tok, "")
	expect(t, scoped.do("POST", "/v2/team/app/blobs/uploads/", nil), 202)
	body := expect(t, scoped.do("POST", "/v2/team/other/blobs/uploads/", nil), 403)
	if !strings.Contains(body, "DENIED") {
		t.Errorf("body = %s", body)
	}
	expect(t, scoped.do("GET", "/v2/", nil), 200) // ping: any valid token

	// The Host header a client sends changes nothing.
	expect(t, c.with(tok, "evil.example").do("POST", "/v2/team/app/blobs/uploads/", nil), 202)

	// A token for the same path under another host is no token for this server.
	other := c.with(freshRegistryToken(testSecret, "good.example/team/app"), "good.example")
	expect(t, other.do("POST", "/v2/team/app/blobs/uploads/", nil), 403)
}

func TestPublicURLHostWinsOverTheHostHeader(t *testing.T) {
	env := newEnv(t, func(cfg *Config) { cfg.PublicURL = "https://good.example:8443/" })
	c := env.client(t)
	tok := freshRegistryToken(testSecret, "good.example:8443/team/app")

	// Whatever Host a client sends, the reference is named under the configured host.
	for _, host := range []string{"good.example:8443", "evil.example", ""} {
		expect(t, c.with(tok, host).do("POST", "/v2/team/app/blobs/uploads/", nil), 202)
	}
	expect(t, c.with(freshRegistryToken(testSecret, "evil.example/team/app"), "evil.example").
		do("POST", "/v2/team/app/blobs/uploads/", nil), 403)
}

func TestScopedTokenRejections(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	repo := strings.TrimPrefix(env.srv.URL, "http://") + "/app"

	expired := registryToken(testSecret, repo, env.clock.Now().Add(-time.Hour))
	other := freshRegistryToken("another-secret", repo)
	expect(t, c.with(expired, "").do("POST", "/v2/app/blobs/uploads/", nil), 401)
	expect(t, c.with(other, "").do("POST", "/v2/app/blobs/uploads/", nil), 401)

	// A token is checked against the receiver's clock, so it expires on it.
	fresh := registryToken(testSecret, repo, env.clock.Now().Add(token.RegistryTTL))
	expect(t, c.with(fresh, "").do("POST", "/v2/app/blobs/uploads/", nil), 202)
	env.clock.Advance(token.RegistryTTL + time.Minute)
	expect(t, c.with(fresh, "").do("POST", "/v2/app/blobs/uploads/", nil), 401)
}

func TestAccessTokensOnThePushRoutes(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	basic := func(password string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte("rollhook:"+password))
	}
	mint := func(scope token.Scope) string {
		return token.Mint(testSecret, token.Access, token.Claims{Scope: scope}, 0)
	}

	// A push token is accepted for the ping and any repository, as Bearer and as Docker password.
	push := mint(token.Push)
	for _, header := range []string{"Bearer " + push, basic(push)} {
		expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", header), 200)
		expect(t, c.with("", "").do("POST", "/v2/team/app/blobs/uploads/", nil, "Authorization", header), 202)
	}

	for _, scope := range []token.Scope{token.Read, token.Operate} {
		for _, header := range []string{"Bearer " + mint(scope), basic(mint(scope))} {
			body := expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", header), 401)
			if !strings.Contains(body, "--scope push") {
				t.Errorf("%s: body = %s", scope, body)
			}
			expect(t, c.with("", "").do("POST", "/v2/team/app/blobs/uploads/", nil, "Authorization", header), 401)
		}
	}

	// The receiver's clock decides: a token with a ttl expires, and the refusal says so.
	short := token.Mint(testSecret, token.Access, token.Claims{Scope: token.Push}, time.Until(env.clock.Now().Add(time.Hour)))
	expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", basic(short)), 200)
	env.clock.Advance(2 * time.Hour)
	body := expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", basic(short)), 401)
	if !strings.Contains(body, "access token expired on") {
		t.Errorf("body = %s", body)
	}
	forged := token.Mint("another-secret", token.Access, token.Claims{Scope: token.Push}, 0)
	expect(t, c.with("", "").do("GET", "/v2/", nil, "Authorization", basic(forged)), 401)
}

func TestScopedTokenIsNotAcceptedOffRoute(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	tok := freshRegistryToken(testSecret, strings.TrimPrefix(env.srv.URL, "http://")+"/app")
	expect(t, c.with(tok, "").do("GET", "/v2/_catalog", nil), 403)
	expect(t, c.do("GET", "/v2/_catalog", nil), 404)
}

func TestNewRefusesAnEmptySecret(t *testing.T) {
	// An empty secret would let the credential ":" in.
	if _, err := New(Config{Dir: t.TempDir(), PublicURL: "https://rollhook.example.com", Loader: &fakeDaemon{}}); err == nil {
		t.Fatal("New accepted an empty secret")
	}
	if _, err := New(Config{Dir: t.TempDir(), PublicURL: "https://rollhook.example.com", Secret: "s"}); err == nil {
		t.Fatal("New accepted no loader")
	}
}

// Without a public URL there is no host to name a pushed image under.
func TestNewRefusesNoPublicURL(t *testing.T) {
	for _, u := range []string{"", "rollhook.example.com", "https://bad host/"} {
		if _, err := New(Config{Dir: t.TempDir(), Secret: "s", PublicURL: u, Loader: &fakeDaemon{}}); err == nil {
			t.Errorf("New accepted the public URL %q", u)
		}
	}
}

func TestEverythingElseIs404WithAnOCIErrorBody(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "readable")
	img.push(c, "app")
	expect(t, c.putManifest("app", "v1", img.mediaType, img.manifest), 201)

	for _, req := range []struct{ method, path string }{
		{"GET", "/v2/app/manifests/v1"},
		{"HEAD", "/v2/app/manifests/v1"},
		{"GET", "/v2/app/blobs/" + sum(img.config)},
		{"GET", "/v2/app/tags/list"},
		{"GET", "/v2/_catalog"},
		{"DELETE", "/v2/app/manifests/v1"},
		{"GET", "/v2/app/blobs/uploads/" + strings.Repeat("0", 32)},
		{"PUT", "/v2/app/blobs/" + sum(img.config)},
	} {
		resp := c.do(req.method, req.path, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", req.method, req.path, resp.StatusCode)
		}
		if req.method == "HEAD" {
			continue
		}
		if body := expect(t, resp, 404); !strings.Contains(body, `"errors"`) {
			t.Errorf("%s %s body = %s", req.method, req.path, body)
		}
	}
}
