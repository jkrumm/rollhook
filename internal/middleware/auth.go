package middleware

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jkrumm/rollhook/internal/accesstoken"
	"github.com/jkrumm/rollhook/internal/deploytoken"
)

// RequireAuth returns a standard http.Handler middleware that enforces bearer token auth
// with the static secret only. Behavior mirrors HumaAuth:
//   - No Authorization header or non-Bearer format → 401 Unauthorized
//   - Bearer with wrong token → 403 Forbidden
//   - Deploy or access token (even a valid one) → 403 Forbidden; use
//     RequireAuthAllowScoped on the few routes that accept them
//
// Use as a standalone chi middleware for non-huma routes (e.g. SSE endpoint).
func RequireAuth(secret string) func(http.Handler) http.Handler {
	return requireAuth(secret, "", false)
}

// RequireAuthAllowScoped is RequireAuth that additionally accepts a valid deploy
// token (minted by POST /auth/token) and stores its scope in the request
// context, and a valid access token (minted by "rollhook token create") whose
// scope the operation table allows on operationID, the ID this route has in the
// OpenAPI spec. The wrapped handler must enforce a deploy token's scope (see
// deploytoken.ScopeFromContext); only opt in for routes that do.
func RequireAuthAllowScoped(secret, operationID string) func(http.Handler) http.Handler {
	return requireAuth(secret, operationID, true)
}

func requireAuth(secret, operationID string, allowScoped bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				writeJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if accesstoken.IsAccessToken(token) {
				if !allowScoped {
					writeJSON(w, http.StatusForbidden, "access tokens are not accepted on this route")
					return
				}
				claims, valid := accesstoken.Parse(secret, token)
				if !valid {
					writeJSON(w, http.StatusForbidden, "invalid access token")
					return
				}
				if !accessAllowed(claims, operationID) {
					writeJSON(w, http.StatusForbidden, "this access token's scope does not allow this operation")
					return
				}
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), accesstoken.ContextKey, claims)))
				return
			}
			if deploytoken.IsDeployToken(token) {
				if !allowScoped {
					writeJSON(w, http.StatusForbidden, "deploy tokens are not accepted on this route")
					return
				}
				scope, valid := deploytoken.Parse(secret, token)
				if !valid {
					writeJSON(w, http.StatusForbidden, "forbidden")
					return
				}
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deploytoken.ContextKey, scope)))
				return
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(secret)) != 1 {
				writeJSON(w, http.StatusForbidden, "forbidden")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// MatchesSecret reports whether a raw Authorization header value carries the
// static secret. Unlike RequireAuth it never rejects — it answers "is this
// caller trusted?", which is what public endpoints need when they widen their
// response for operators without gating access to it.
func MatchesSecret(authHeader, secret string) bool {
	token, ok := strings.CutPrefix(authHeader, "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
}

func writeJSON(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg}) //nolint:errcheck
}
