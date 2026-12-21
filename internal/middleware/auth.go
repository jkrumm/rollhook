package middleware

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/token"
)

// decision is the one answer to "may this request through?", shared by the huma
// and the chi adapter. A zero status lets the request through; claims and oidc
// are what the adapter stores in the request context for the handler.
type decision struct {
	status int    // 0 allowed, else the HTTP status to refuse with
	msg    string // the refusal's text
	claims *token.Claims
	oidc   *oidcpkg.Claims
}

func refuse(status int, msg string) decision { return decision{status: status, msg: msg} }

// authenticate decides whether the Authorization header may call operationID, the
// ID the operation has in the OpenAPI spec. verifier is nil when OIDC is off.
//
//   - Missing or non-Bearer header → 401
//   - Deploy token ("rhd_"): accepted only on deployOperations; its claims are stored
//   - Access token ("rha_"): accepted only on the operations accessOperations lists for
//     its scope; its claims are stored. An expired one → 401 naming its expiry
//   - OIDC JWT ("eyJ", only with a verifier): accepted only on POST /auth/token; its
//     claims are stored
//   - Anything else must be the static secret, in constant time
//   - Every other mismatch → 403
func authenticate(ctx context.Context, secret string, verifier oidcpkg.Verifiable, header, operationID string) decision {
	bearer, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return refuse(http.StatusUnauthorized, "unauthorized")
	}

	kind, prefixed := token.KindOf(bearer)
	switch {
	case prefixed && kind == token.Deploy:
		claims, valid := token.Parse(secret, token.Deploy, bearer, time.Now())
		if !valid {
			return refuse(http.StatusForbidden, "invalid or expired deploy token")
		}
		if !deployOperations[operationID] {
			return refuse(http.StatusForbidden, "deploy tokens are only accepted for POST /deploy, GET /jobs/{id} and GET /jobs/{id}/logs")
		}
		return decision{claims: &claims}

	case prefixed && kind == token.Access:
		now := time.Now()
		claims, valid := token.Parse(secret, token.Access, bearer, now)
		if !valid {
			if expired, ok := token.ExpiredAccess(secret, bearer, now); ok {
				return refuse(http.StatusUnauthorized, token.ExpiredMessage(expired))
			}
			return refuse(http.StatusForbidden, "invalid access token")
		}
		if !accessAllowed(claims, operationID) {
			return refuse(http.StatusForbidden, "this access token's scope does not allow this operation")
		}
		return decision{claims: &claims}

	case verifier != nil && oidcpkg.IsJWT(bearer):
		// OIDC JWTs are only accepted on POST /auth/token; every other route needs
		// the static secret or a token minted from it.
		if operationID != "post-auth-token" {
			return refuse(http.StatusForbidden, "OIDC tokens are only accepted for POST /auth/token")
		}
		claims, err := verifier.Verify(ctx, bearer)
		if err != nil {
			return refuse(http.StatusForbidden, "invalid OIDC token")
		}
		return decision{oidc: &claims}
	}

	if !MatchesSecret(header, secret) {
		return refuse(http.StatusForbidden, "forbidden")
	}
	return decision{}
}

// withDecision returns ctx carrying what d says about the caller.
func withDecision(ctx context.Context, d decision) context.Context {
	if d.claims != nil {
		ctx = token.WithClaims(ctx, *d.claims)
	}
	if d.oidc != nil {
		ctx = context.WithValue(ctx, oidcpkg.ClaimsContextKey, *d.oidc)
	}
	return ctx
}

// ChiAuth returns a chi middleware for a route registered outside huma (the SSE log
// stream), deciding exactly as HumaAuth does for the operation operationID. The wrapped
// handler must enforce a deploy token's scope (see token.DeployFromContext).
func ChiAuth(secret string, verifier oidcpkg.Verifiable, operationID string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d := authenticate(r.Context(), secret, verifier, r.Header.Get("Authorization"), operationID)
			if d.status != 0 {
				writeJSON(w, d.status, d.msg)
				return
			}
			next.ServeHTTP(w, r.WithContext(withDecision(r.Context(), d)))
		})
	}
}

// MatchesSecret reports whether a raw Authorization header value carries the
// static secret. Unlike ChiAuth it never rejects — it answers "is this
// caller trusted?", which is what public endpoints need when they widen their
// response for operators without gating access to it.
func MatchesSecret(authHeader, secret string) bool {
	bearer, ok := strings.CutPrefix(authHeader, "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(bearer), []byte(secret)) == 1
}

func writeJSON(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg}) //nolint:errcheck
}
