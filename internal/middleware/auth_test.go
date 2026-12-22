package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/token"
)

const testSecret = "huma-secret-8"

type fakeVerifier struct {
	err error
}

func (v *fakeVerifier) Verify(context.Context, string) (oidcpkg.Claims, error) {
	return oidcpkg.Claims{Sub: "repo:org/app"}, v.err
}

const jwt = "eyJhbGciOiJSUzI1NiJ9.e30.sig"

func bearer(s string) string { return "Bearer " + s }

func mintDeploy(secret string) string {
	return token.Mint(secret, token.Deploy, token.Claims{Repo: "ghcr.io/org/app", Project: "p", Service: "web"}, token.DeployTTL)
}

func mintAccess(secret string, scope token.Scope) string {
	return token.Mint(secret, token.Access, token.Claims{Scope: scope}, 0)
}

// The decision table of authenticate: every adapter answers from it, so every
// rule of the order of checks is pinned here, once.
func TestAuthenticate(t *testing.T) {
	deploy := mintDeploy(testSecret)
	read := mintAccess(testSecret, token.Read)
	operate := mintAccess(testSecret, token.Operate)
	expired := token.Mint(testSecret, token.Deploy, token.Claims{Repo: "r", Project: "p", Service: "s"}, -token.DeployTTL)
	live := &fakeVerifier{}

	tests := []struct {
		name     string
		verifier oidcpkg.Verifiable
		op       string
		header   string
		want     int
		wantKind token.Kind // the claims left for the handler; 0 for none
		wantOIDC bool
	}{
		// no or malformed Authorization
		{name: "no header", op: "get-jobs", want: 401},
		{name: "not a bearer", op: "get-jobs", header: "Basic abc", want: 401},
		{name: "bearer without a space", op: "get-jobs", header: "Bearer", want: 401},
		{name: "the secret without Bearer", op: "get-jobs", header: testSecret, want: 401},
		{name: "empty bearer", op: "get-jobs", header: "Bearer ", want: 401},

		// push and expiring access tokens
		{name: "push token deploys", op: "post-deploy", header: bearer(mintAccess(testSecret, token.Push)), want: 200, wantKind: token.Access},
		{name: "push token reads", op: "get-jobs", header: bearer(mintAccess(testSecret, token.Push)), want: 200, wantKind: token.Access},
		{name: "push token on an unlisted operation", op: "get-other", header: bearer(mintAccess(testSecret, token.Push)), want: 403},
		{name: "expired access token", op: "get-jobs", header: bearer(token.Mint(testSecret, token.Access, token.Claims{Scope: token.Read}, -time.Hour)), want: 401},

		// the secret only signs: it is no credential anywhere
		{name: "the secret", op: "get-jobs", header: bearer(testSecret), want: 401},
		{name: "the secret on a deploy operation", op: "post-deploy", header: bearer(testSecret), want: 401},
		{name: "the secret on an unlisted operation", op: "get-other", header: bearer(testSecret), want: 401},
		{name: "a bearer that is no token", op: "get-jobs", header: bearer("nope"), want: 401},

		// deploy tokens: post-deploy, get-job, stream-job-logs, nothing else
		{name: "deploy token on post-deploy", op: "post-deploy", header: bearer(deploy), want: 200, wantKind: token.Deploy},
		{name: "deploy token on get-job", op: "get-job", header: bearer(deploy), want: 200, wantKind: token.Deploy},
		{name: "deploy token on the log stream", op: "stream-job-logs", header: bearer(deploy), want: 200, wantKind: token.Deploy},
		{name: "deploy token on get-jobs", op: "get-jobs", header: bearer(deploy), want: 403},
		{name: "deploy token on rollback", op: "post-rollback", header: bearer(deploy), want: 403},
		{name: "deploy token on the token exchange", op: "post-auth-token", header: bearer(deploy), want: 403},
		{name: "forged deploy token", op: "post-deploy", header: bearer(mintDeploy("other-secret")), want: 403},
		{name: "expired deploy token", op: "post-deploy", header: bearer(expired), want: 403},
		{name: "access token is no deploy token", op: "post-deploy", header: bearer("rhd_" + strings.TrimPrefix(operate, "rha_")), want: 403},

		// access tokens: the scope table
		{name: "read token reads", op: "get-jobs", header: bearer(read), want: 200, wantKind: token.Access},
		{name: "read token streams logs", op: "stream-job-logs", header: bearer(read), want: 200, wantKind: token.Access},
		{name: "read token cannot deploy", op: "post-deploy", header: bearer(read), want: 403},
		{name: "operate token deploys", op: "post-deploy", header: bearer(operate), want: 200, wantKind: token.Access},
		{name: "operate token rolls back", op: "post-rollback", header: bearer(operate), want: 200, wantKind: token.Access},
		{name: "operate token off the table", op: "get-other", header: bearer(operate), want: 403},
		{name: "operate token on the token exchange", op: "post-auth-token", header: bearer(operate), want: 403},
		{name: "forged access token", op: "get-jobs", header: bearer(mintAccess("other-secret", token.Operate)), want: 403},
		{name: "access token with an unknown scope", op: "get-jobs", header: bearer(mintAccess(testSecret, "admin")), want: 403},
		{name: "deploy token is no access token", op: "get-jobs", header: bearer("rha_" + strings.TrimPrefix(deploy, "rhd_")), want: 403},

		// OIDC: the token exchange only, and only with a verifier
		{name: "oidc on the token exchange", verifier: live, op: "post-auth-token", header: bearer(jwt), want: 200, wantOIDC: true},
		{name: "oidc anywhere else", verifier: live, op: "get-jobs", header: bearer(jwt), want: 403},
		{name: "oidc on the log stream", verifier: live, op: "stream-job-logs", header: bearer(jwt), want: 403},
		{name: "oidc that fails verification", verifier: &fakeVerifier{err: errors.New("bad")}, op: "post-auth-token", header: bearer(jwt), want: 403},
		{name: "a jwt without a verifier is no token", op: "post-auth-token", header: bearer(jwt), want: 401},
		{name: "the secret is refused beside a verifier too", verifier: live, op: "get-jobs", header: bearer(testSecret), want: 401},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := authenticate(t.Context(), testSecret, tc.verifier, tc.header, tc.op)
			got := d.status
			if got == 0 {
				got = 200
			}
			if got != tc.want {
				t.Fatalf("status = %d (%s), want %d", got, d.msg, tc.want)
			}
			if (d.status != 0) != (d.msg != "") {
				t.Errorf("status %d with message %q: a refusal says why, a pass says nothing", d.status, d.msg)
			}
			var kind token.Kind
			if d.claims != nil {
				kind = d.claims.Kind
			}
			if kind != tc.wantKind {
				t.Errorf("claims kind = %d, want %d", kind, tc.wantKind)
			}
			if (d.oidc != nil) != tc.wantOIDC {
				t.Errorf("oidc claims = %v, want %v", d.oidc != nil, tc.wantOIDC)
			}
		})
	}
}

type pingOut struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// humaServer registers one secured operation per ID and one public one, behind HumaAuth.
func humaServer(verifier oidcpkg.Verifiable, seen *seenAuth) http.Handler {
	r := chi.NewRouter()
	cfg := huma.DefaultConfig("test", "1")
	cfg.DocsPath = ""
	api := humachi.New(r, cfg)
	api.UseMiddleware(HumaAuth(api, testSecret, verifier))

	secured := []map[string][]string{{"bearer": {}}}
	for _, id := range []string{"get-jobs", "post-deploy", "post-auth-token"} {
		huma.Register(api, huma.Operation{
			OperationID: id, Method: http.MethodGet, Path: "/" + id, Security: secured,
		}, func(ctx context.Context, _ *struct{}) (*pingOut, error) {
			seen.record(ctx)
			out := &pingOut{}
			out.Body.OK = true
			return out, nil
		})
	}
	huma.Register(api, huma.Operation{OperationID: "get-public", Method: http.MethodGet, Path: "/public"},
		func(context.Context, *struct{}) (*pingOut, error) { return &pingOut{}, nil })
	return r
}

// seenAuth is what a handler can read from its request context.
type seenAuth struct {
	deploy, access, oidc bool
}

func (s *seenAuth) record(ctx context.Context) {
	_, s.deploy = token.DeployFromContext(ctx)
	_, s.access = token.AccessFromContext(ctx)
	_, s.oidc = ctx.Value(oidcpkg.ClaimsContextKey).(oidcpkg.Claims)
}

// The huma adapter answers from authenticate, lets public operations through unchecked
// and leaves the caller's claims in the handler's context.
func TestHumaAuth(t *testing.T) {
	tests := []struct {
		name     string
		verifier oidcpkg.Verifiable
		path     string
		auth     string
		want     int
		seen     seenAuth
	}{
		{name: "public needs nothing", path: "/public", want: 200},
		{name: "no header", path: "/get-jobs", want: 401},
		{name: "the secret", path: "/get-jobs", auth: bearer(testSecret), want: 401},
		{name: "a bearer that is no token", path: "/get-jobs", auth: bearer("nope"), want: 401},
		{name: "deploy token", path: "/post-deploy", auth: bearer(mintDeploy(testSecret)), want: 200, seen: seenAuth{deploy: true}},
		{name: "deploy token elsewhere", path: "/get-jobs", auth: bearer(mintDeploy(testSecret)), want: 403},
		{name: "operate token", path: "/post-deploy", auth: bearer(mintAccess(testSecret, token.Operate)), want: 200, seen: seenAuth{access: true}},
		{name: "read token cannot deploy", path: "/post-deploy", auth: bearer(mintAccess(testSecret, token.Read)), want: 403},
		{name: "oidc on the token exchange", verifier: &fakeVerifier{}, path: "/post-auth-token", auth: bearer(jwt), want: 200, seen: seenAuth{oidc: true}},
		{name: "oidc anywhere else", verifier: &fakeVerifier{}, path: "/get-jobs", auth: bearer(jwt), want: 403},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			var seen seenAuth
			rec := httptest.NewRecorder()
			humaServer(tc.verifier, &seen).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
			if seen != tc.seen {
				t.Errorf("handler saw %+v, want %+v", seen, tc.seen)
			}
		})
	}
}

// The chi adapter decides as the huma one does, for the operation it is given, and
// answers in the same JSON shape.
func TestChiAuth(t *testing.T) {
	tests := []struct {
		name     string
		verifier oidcpkg.Verifiable
		op       string
		auth     string
		want     int
		seen     seenAuth
	}{
		{name: "no header", op: "stream-job-logs", want: 401},
		{name: "not a bearer", op: "stream-job-logs", auth: "Basic abc", want: 401},
		{name: "the secret", op: "stream-job-logs", auth: bearer(testSecret), want: 401},
		{name: "wrong token", op: "stream-job-logs", auth: bearer("wrong"), want: 401},
		{name: "empty bearer", op: "stream-job-logs", auth: "Bearer ", want: 401},
		{name: "deploy token", op: "stream-job-logs", auth: bearer(mintDeploy(testSecret)), want: 200, seen: seenAuth{deploy: true}},
		{name: "forged deploy token", op: "stream-job-logs", auth: bearer(mintDeploy("other-secret")), want: 403},
		{name: "deploy token on a route it may not use", op: "get-jobs", auth: bearer(mintDeploy(testSecret)), want: 403},
		{name: "read token", op: "stream-job-logs", auth: bearer(mintAccess(testSecret, token.Read)), want: 200, seen: seenAuth{access: true}},
		{name: "access token on a route off the table", op: "get-unlisted", auth: bearer(mintAccess(testSecret, token.Operate)), want: 403},
		{name: "oidc is for the token exchange", verifier: &fakeVerifier{}, op: "stream-job-logs", auth: bearer(jwt), want: 403},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var seen seenAuth
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen.record(r.Context())
				w.WriteHeader(http.StatusOK)
			})
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			ChiAuth(testSecret, tc.verifier, tc.op)(next).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
			if rec.Code != 200 && (!strings.Contains(rec.Body.String(), `"error"`) || rec.Header().Get("Content-Type") != "application/json") {
				t.Errorf("a refusal is JSON with an error: %q (%s)", rec.Body.String(), rec.Header().Get("Content-Type"))
			}
			if seen != tc.seen {
				t.Errorf("handler saw %+v, want %+v", seen, tc.seen)
			}
		})
	}
}

func TestHoldsReadToken(t *testing.T) {
	for header, want := range map[string]bool{
		bearer(mintAccess(testSecret, token.Read)):     true,
		bearer(mintAccess(testSecret, token.Push)):     true,
		bearer(mintAccess("other-secret", token.Read)): false,
		bearer(mintDeploy(testSecret)):                 false,
		bearer(testSecret):                             false,
		mintAccess(testSecret, token.Read):             false,
		"":                                             false,
	} {
		if got := HoldsReadToken(header, testSecret); got != want {
			t.Errorf("HoldsReadToken(%q) = %v, want %v", strings.TrimSpace(header), got, want)
		}
	}
}
