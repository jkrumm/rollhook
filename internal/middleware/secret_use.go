package middleware

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// WarnSecretUse logs one warning a day (UTC) when a request presents the static
// secret, as a Bearer token or as a Basic password, naming the route of that first
// request. It refuses nothing: every route still decides for itself. It wraps the
// whole router, so the API and the /v2/ receiver are counted in one place.
func WarnSecretUse(secret string, now func() time.Time) func(http.Handler) http.Handler {
	var mu sync.Mutex
	var warned string // the day of the last warning
	firstToday := func() bool {
		day := now().UTC().Format(time.DateOnly)
		mu.Lock()
		defer mu.Unlock()
		if day == warned {
			return false
		}
		warned = day
		return true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if presentsSecret(r, secret) && firstToday() {
				slog.Warn("ROLLHOOK_SECRET was used as a login: mint a token with rollhook token create",
					"route", r.Method+" "+r.URL.Path)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// presentsSecret reports whether r carries the static secret.
func presentsSecret(r *http.Request, secret string) bool {
	header := r.Header.Get("Authorization")
	if strings.HasPrefix(header, "Bearer ") {
		return MatchesSecret(header, secret)
	}
	_, password, ok := r.BasicAuth()
	return ok && subtle.ConstantTimeCompare([]byte(password), []byte(secret)) == 1
}
