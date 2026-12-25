package oidc

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	coreidc "github.com/coreos/go-oidc/v3/oidc"
)

const (
	githubIssuer = "https://token.actions.githubusercontent.com"
	// discoveryTimeout bounds each fetch from the issuer: the provider's discovery document and its keys.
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
	timeout  time.Duration // of one fetch from the issuer

	mu     sync.Mutex
	inner  *coreidc.IDTokenVerifier // nil until a fetch succeeded
	flight *discovery               // the fetch in progress, if any
}

// discovery is one fetch of the discovery document; every caller that arrives while it runs
// waits for its result instead of starting another.
type discovery struct {
	done  chan struct{}
	inner *coreidc.IDTokenVerifier
	err   error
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
	return &Verifier{issuer: issuer, audience: audience, timeout: discoveryTimeout}
}

// provider returns the go-oidc verifier, fetching the discovery document the first time.
// One fetch runs at a time, bounded by v.timeout and independent of any caller's
// context; a caller waits for it or for its own context, whichever ends first. A fetch that
// failed is not remembered: the next caller starts a new one.
func (v *Verifier) provider(ctx context.Context) (*coreidc.IDTokenVerifier, error) {
	v.mu.Lock()
	if v.inner != nil {
		defer v.mu.Unlock()
		return v.inner, nil
	}
	f := v.flight
	if f == nil {
		f = &discovery{done: make(chan struct{})}
		v.flight = f
		go v.discover(f)
	}
	v.mu.Unlock()

	select {
	case <-f.done:
		return f.inner, f.err
	case <-ctx.Done():
		return nil, fmt.Errorf("oidc provider: %w", ctx.Err())
	}
}

// discover fetches the discovery document for f and publishes the result.
func (v *Verifier) discover(f *discovery) {
	ctx, cancel := context.WithTimeout(context.Background(), v.timeout)
	defer cancel()
	// go-oidc keeps this client for the key fetches, which no context of ours bounds.
	ctx = coreidc.ClientContext(ctx, &http.Client{Timeout: v.timeout})
	provider, err := coreidc.NewProvider(ctx, v.issuer)
	if err != nil {
		f.err = fmt.Errorf("oidc provider: %w", err)
	} else {
		f.inner = provider.Verifier(&coreidc.Config{ClientID: v.audience})
	}
	v.mu.Lock()
	v.inner = f.inner
	v.flight = nil
	v.mu.Unlock()
	close(f.done)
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
