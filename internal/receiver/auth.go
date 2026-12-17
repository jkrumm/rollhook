package receiver

import (
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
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

// authenticate checks r against the static secret and the scoped registry tokens.
//
// The static secret is accepted everywhere. A scoped token is accepted for the
// /v2/ ping (repository "") and for the one repository it was minted for; that
// repository is "<host>/<path>", so a token cannot be replayed under another host.
func (rc *Receiver) authenticate(r *http.Request, repository string) authResult {
	cred, ok := credential(r)
	if !ok {
		return authMissing
	}
	if subtle.ConstantTimeCompare([]byte(cred), []byte(rc.secret)) == 1 {
		return authOK
	}
	bound, expiry, ok := parseToken(rc.secret, cred)
	if !ok || rc.now().After(expiry) {
		return authMissing
	}
	if repository == "" {
		return authOK
	}
	if bound != repository {
		return authForbidden
	}
	return authOK
}

// host is the registry host an image pushed through r is named under: the host of
// ROLLHOOK_URL when it is set, else the request's Host header.
func (rc *Receiver) host(r *http.Request) string {
	if rc.publicHost != "" {
		return rc.publicHost
	}
	return r.Host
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
