package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/jkrumm/rollhook/internal/accesstoken"
	"github.com/jkrumm/rollhook/internal/deploytoken"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
)

const humaSecret = "huma-secret-8"

type fakeVerifier struct {
	err error
}

func (v *fakeVerifier) Verify(context.Context, string) (oidcpkg.Claims, error) {
	return oidcpkg.Claims{Sub: "repo:org/app"}, v.err
}

type pingOut struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// humaServer registers one secured operation per ID and one public one, behind HumaAuth.
func humaServer(t *testing.T, verifier oidcpkg.Verifiable) http.Handler {
	t.Helper()
	r := chi.NewRouter()
	cfg := huma.DefaultConfig("test", "1")
	cfg.DocsPath = ""
	api := humachi.New(r, cfg)
	api.UseMiddleware(HumaAuth(api, humaSecret, verifier))

	secured := []map[string][]string{{"bearer": {}}}
	for _, id := range []string{"get-jobs", "get-job", "post-deploy", "post-auth-token", "get-other"} {
		huma.Register(api, huma.Operation{
			OperationID: id, Method: http.MethodGet, Path: "/" + id, Security: secured,
		}, func(context.Context, *struct{}) (*pingOut, error) {
			out := &pingOut{}
			out.Body.OK = true
			return out, nil
		})
	}
	huma.Register(api, huma.Operation{OperationID: "get-public", Method: http.MethodGet, Path: "/public"},
		func(context.Context, *struct{}) (*pingOut, error) { return &pingOut{}, nil })
	return r
}

func TestHumaAuth(t *testing.T) {
	deployTok := deploytoken.Mint(humaSecret, deploytoken.Scope{Repo: "ghcr.io/org/app", Project: "p", Service: "web"})
	readTok := accesstoken.Mint(humaSecret, accesstoken.Claims{Scope: accesstoken.Read})
	operateTok := accesstoken.Mint(humaSecret, accesstoken.Claims{Scope: accesstoken.Operate})
	forgedAccess := accesstoken.Mint("other-secret", accesstoken.Claims{Scope: accesstoken.Operate})
	forgedDeploy := deploytoken.Mint("other-secret", deploytoken.Scope{Repo: "r"})
	const jwt = "eyJhbGciOiJSUzI1NiJ9.e30.sig"

	tests := []struct {
		name     string
		verifier oidcpkg.Verifiable
		path     string
		auth     string
		want     int
	}{
		{"public needs nothing", nil, "/public", "", 200},
		{"no header", nil, "/get-jobs", "", 401},
		{"not a bearer", nil, "/get-jobs", "Basic abc", 401},
		{"static secret", nil, "/get-jobs", "Bearer " + humaSecret, 200},
		{"wrong secret", nil, "/get-jobs", "Bearer nope", 403},
		{"deploy token on post-deploy", nil, "/post-deploy", "Bearer " + deployTok, 200},
		{"deploy token on get-job", nil, "/get-job", "Bearer " + deployTok, 200},
		{"deploy token elsewhere", nil, "/get-jobs", "Bearer " + deployTok, 403},
		{"forged deploy token", nil, "/post-deploy", "Bearer " + forgedDeploy, 403},
		{"read token reads", nil, "/get-jobs", "Bearer " + readTok, 200},
		{"read token cannot deploy", nil, "/post-deploy", "Bearer " + readTok, 403},
		{"operate token deploys", nil, "/post-deploy", "Bearer " + operateTok, 200},
		{"access token off the table", nil, "/get-other", "Bearer " + operateTok, 403},
		{"forged access token", nil, "/get-jobs", "Bearer " + forgedAccess, 403},
		{"oidc on the token exchange", &fakeVerifier{}, "/post-auth-token", "Bearer " + jwt, 200},
		{"oidc anywhere else", &fakeVerifier{}, "/get-jobs", "Bearer " + jwt, 403},
		{"oidc that fails verification", &fakeVerifier{err: errors.New("bad")}, "/post-auth-token", "Bearer " + jwt, 403},
		{"a jwt without a verifier is not the secret", nil, "/post-auth-token", "Bearer " + jwt, 403},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			humaServer(t, tc.verifier).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestMatchesSecret(t *testing.T) {
	for header, want := range map[string]bool{
		"Bearer " + humaSecret: true,
		"Bearer wrong":         false,
		humaSecret:             false,
		"":                     false,
	} {
		if got := MatchesSecret(header, humaSecret); got != want {
			t.Errorf("MatchesSecret(%q) = %v, want %v", strings.TrimSpace(header), got, want)
		}
	}
}
