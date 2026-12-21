package oidc

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	coreidc "github.com/coreos/go-oidc/v3/oidc"
)

const (
	githubIssuer = "https://token.actions.githubusercontent.com"
	// discoveryTimeout bounds the fetch of the provider's discovery document.
	discoveryTimeout = 10 * time.Second
)

type claimsKey struct{}

// ClaimsContextKey is the context key for OIDC claims, used with huma.WithValue.
var ClaimsContextKey = claimsKey{}

// Claims holds the GitHub Actions OIDC token claims relevant to deploy authorization.
type Claims struct {
	Repository      string `json:"repository"`
	RepositoryOwner string `json:"repository_owner"`
	Ref             string `json:"ref"`
	Actor           string `json:"actor"`
	Sub             string `json:"sub"`
}

// Verifiable is the interface for verifying raw OIDC JWTs.
// *Verifier satisfies this interface; tests can inject a mock.
type Verifiable interface {
	Verify(ctx context.Context, rawToken string) (Claims, error)
}

// Verifier checks a token against one issuer and audience. It fetches the provider's
// discovery document on the first token, not at construction, so the server starts
// (and stays up) while the issuer cannot be reached; a failed fetch is tried again
// by the next token.
type Verifier struct {
	issuer   string
	audience string

	mu    sync.Mutex
	inner *coreidc.IDTokenVerifier // nil until a fetch succeeded
}

// Issuer is the issuer of the tokens the server accepts: GitHub Actions, unless
// ROLLHOOK_OIDC_ISSUER names another (the end-to-end tests do).
func Issuer() string {
	if issuer := os.Getenv("ROLLHOOK_OIDC_ISSUER"); issuer != "" {
		return issuer
	}
	return githubIssuer
}

// New returns a verifier for tokens of issuer whose aud claim is audience. It does no I/O.
func New(issuer, audience string) *Verifier {
	return &Verifier{issuer: issuer, audience: audience}
}

// provider returns the go-oidc verifier, fetching the discovery document the first time.
// Callers queue behind a fetch in flight, so an unreachable issuer costs each of them at most
// discoveryTimeout and never a second fetch at the same time.
func (v *Verifier) provider(ctx context.Context) (*coreidc.IDTokenVerifier, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inner != nil {
		return v.inner, nil
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	provider, err := coreidc.NewProvider(ctx, v.issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc provider: %w", err)
	}
	v.inner = provider.Verifier(&coreidc.Config{ClientID: v.audience})
	return v.inner, nil
}

// Verify validates the raw OIDC JWT and returns the extracted claims.
func (v *Verifier) Verify(ctx context.Context, rawToken string) (Claims, error) {
	inner, err := v.provider(ctx)
	if err != nil {
		return Claims{}, err
	}
	tok, err := inner.Verify(ctx, rawToken)
	if err != nil {
		return Claims{}, fmt.Errorf("oidc verify: %w", err)
	}
	var c Claims
	if err := tok.Claims(&c); err != nil {
		return Claims{}, fmt.Errorf("oidc claims: %w", err)
	}
	return c, nil
}

// IsJWT reports whether the token looks like a JWT (fast pre-check, no verification).
func IsJWT(token string) bool {
	return strings.HasPrefix(token, "eyJ")
}

// ClaimsFromContext retrieves OIDC claims stored by the auth middleware.
func ClaimsFromContext(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(claimsKey{}).(Claims)
	return c, ok
}

// WithClaims returns a new context carrying the OIDC claims.
func WithClaims(ctx context.Context, c Claims) context.Context {
	return context.WithValue(ctx, claimsKey{}, c)
}
