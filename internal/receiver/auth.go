package receiver

import (
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"

	"github.com/jkrumm/rollhook/internal/token"
)

// authResult is the outcome of checking a request's credentials.
type authResult int

const (
	authOK        authResult = iota
	authMissing              // no or invalid credentials: 401
	authForbidden            // a valid scoped token for another repository: 403
)

// credential returns the secret or token a request presents: the Bearer token, or
// the password of a Basic header (any username).
func credential(r *http.Request) (string, bool) {
	header := r.Header.Get("Authorization")
	if bearer, ok := strings.CutPrefix(header, "Bearer "); ok {
		return bearer, bearer != ""
	}
	basic, ok := strings.CutPrefix(header, "Basic ")
	if !ok {
		return "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(basic)
	if err != nil {
		return "", false
	}
	_, password, found := strings.Cut(string(decoded), ":")
	return password, found && password != ""
}

// authenticate checks r against the static secret, the push-scope access tokens
// and the scoped registry tokens. message is set for a refusal that has more to
// say than its authResult.
//
// The static secret and a push-scope access token are accepted everywhere. A
// registry token is accepted for the /v2/ ping (repository "") and for the one
// repository it was minted for; that repository is "<host>/<path>", so a token
// cannot be replayed under another host.
func (rc *Receiver) authenticate(r *http.Request, repository string) (result authResult, message string) {
	cred, ok := credential(r)
	if !ok {
		return authMissing, ""
	}
	if subtle.ConstantTimeCompare([]byte(cred), []byte(rc.secret)) == 1 {
		return authOK, ""
	}
	now := rc.now()
	if kind, ok := token.KindOf(cred); ok && kind == token.Access {
		claims, valid := token.Parse(rc.secret, token.Access, cred, now)
		switch {
		case valid && claims.Scope.Includes(token.Push):
			return authOK, ""
		case valid:
			return authMissing, "this token's scope (" + string(claims.Scope) + ") cannot push: mint one with rollhook token create --scope push"
		}
		if expired, ok := token.ExpiredAccess(rc.secret, cred, now); ok {
			return authMissing, token.ExpiredMessage(expired)
		}
		return authMissing, ""
	}
	claims, ok := token.Parse(rc.secret, token.Registry, cred, now)
	if !ok {
		return authMissing, ""
	}
	if repository == "" {
		return authOK, ""
	}
	if claims.Repo != repository {
		return authForbidden, "the token is not valid for this repository"
	}
	return authOK, ""
}

// Repository is the scope of a registry token for the repository path as it is
// pushed to this server: the host of ROLLHOOK_URL (publicURL), then "/" and the
// path. It is the repository token.Mint takes for a Registry token.
func Repository(publicURL, path string) string {
	return hostOfURL(publicURL) + "/" + path
}

// hostOfURL returns the host (with port) of a base URL, or "" when there is none.
func hostOfURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
