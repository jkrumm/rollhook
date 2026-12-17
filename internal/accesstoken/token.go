// Package accesstoken mints and validates the long-lived, signed access tokens
// that "rollhook token create" prints for agents and the dashboard.
//
// A token carries a scope and a name inside, signed with ROLLHOOK_SECRET, and has
// no expiry and no server-side record: rotating ROLLHOOK_SECRET revokes every
// token at once. The read scope may look at services and jobs; the operate scope
// may also deploy an image that is already on the host. Neither may push an image
// or call POST /auth/token (see the operation table in internal/middleware).
package accesstoken

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Prefix marks a bearer token as an access token. It differs from the deploy
// token prefix ("rhd_") and from the OIDC JWT prefix ("eyJ").
const Prefix = "rha_"

// hmacDomain separates access-token signatures from deploy-token and
// registry-token signatures, which are keyed with the same secret.
const hmacDomain = "rollhook-access-token:"

// Scope is what an access token may do.
type Scope string

const (
	// Read may call GET /services, GET /jobs, GET /jobs/{id} and GET /jobs/{id}/logs.
	Read Scope = "read"
	// Operate may do everything Read may, and POST /deploy of an image already on the host.
	Operate Scope = "operate"
)

// ParseScope returns the Scope named s.
func ParseScope(s string) (Scope, bool) {
	switch Scope(s) {
	case Read, Operate:
		return Scope(s), true
	}
	return "", false
}

// Includes reports whether a token of scope s may do what needs scope need.
func (s Scope) Includes(need Scope) bool {
	switch s {
	case Operate:
		return need == Read || need == Operate
	case Read:
		return need == Read
	}
	return false
}

// Claims is what a valid token states about its holder.
type Claims struct {
	Scope Scope  `json:"scope"`
	Name  string `json:"name,omitempty"` // free text, to tell tokens apart in a listing the owner keeps
}

type contextKey struct{}

// ContextKey is the request-context key under which auth middleware stores the
// Claims of an access-token caller.
var ContextKey = contextKey{}

// ClaimsFromContext returns the claims stored by the auth middleware. ok is
// false for callers authenticated any other way.
func ClaimsFromContext(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(ContextKey).(Claims)
	return c, ok
}

// IsAccessToken reports whether token has the access-token shape (prefix only;
// use Parse to validate).
func IsAccessToken(token string) bool {
	return strings.HasPrefix(token, Prefix)
}

// Mint returns an access token for claims.
func Mint(secret string, claims Claims) string {
	raw, _ := json.Marshal(claims) // cannot fail: two strings
	body := base64.RawURLEncoding.EncodeToString(raw)
	return Prefix + body + "." + sign(secret, body)
}

// Parse validates the token's signature and returns its claims.
func Parse(secret, token string) (Claims, bool) {
	rest, ok := strings.CutPrefix(token, Prefix)
	if !ok {
		return Claims{}, false
	}
	body, mac, ok := strings.Cut(rest, ".")
	if !ok || body == "" || mac == "" {
		return Claims{}, false
	}
	if subtle.ConstantTimeCompare([]byte(mac), []byte(sign(secret, body))) != 1 {
		return Claims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return Claims{}, false
	}
	var c Claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return Claims{}, false
	}
	if _, valid := ParseScope(string(c.Scope)); !valid {
		return Claims{}, false
	}
	return c, true
}

func sign(secret, body string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(hmacDomain + body))
	return hex.EncodeToString(h.Sum(nil))
}
