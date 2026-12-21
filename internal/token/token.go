// Package token mints and parses every credential RollHook signs with
// ROLLHOOK_SECRET. There are three kinds, each with its own wire format and its
// own HMAC domain, so a signature made for one never verifies as another:
//
//   - Deploy: "rhd_<body>.<mac>", service-scoped, short-lived, handed out by
//     POST /auth/token to OIDC callers. It authorizes POST /deploy of exactly one
//     image repository to exactly one Compose service, and read access to that
//     repository's jobs. It is never a substitute for the static secret.
//   - Access: "rha_<body>.<mac>", long-lived, printed by "rollhook token create"
//     for people, agents and the dashboard. It carries a scope, a name and, only when
//     it was minted with a lifetime, an expiry. It has no server-side record:
//     rotating ROLLHOOK_SECRET revokes every one. A push-scope token is also a
//     credential of the /v2/ receiver.
//   - Registry: base64url("<expiry>:<repository>:<mac>"), short-lived, the push
//     credential of POST /auth/token, valid for one repository of the /v2/ receiver.
//
// The wire formats are fixed: a token minted by an older build still parses.
package token

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Kind is one of the three credential formats.
type Kind int

const (
	// Deploy is a service-scoped deploy token ("rhd_").
	Deploy Kind = iota + 1
	// Access is a read, operate or push access token ("rha_").
	Access
	// Registry is a repository-scoped push credential.
	Registry
)

// Lifetimes callers pass to Mint. An access token takes any ttl; 0 is no expiry.
const (
	DeployTTL   = 30 * time.Minute // checked at request start only, so a long synchronous /deploy is not cut off
	RegistryTTL = 15 * time.Minute
)

const (
	deployPrefix = "rhd_" // cannot collide with the OIDC JWT prefix ("eyJ")
	accessPrefix = "rha_"

	deployDomain = "rollhook-deploy-token:"
	accessDomain = "rollhook-access-token:"
	// The registry format predates domains and signs the bare payload; its wire
	// format is fixed, and the prefixless shape keeps it from parsing as another kind.
	registryDomain = ""
)

// Scope is what an access token may do.
type Scope string

const (
	// Read may call GET /services, GET /jobs, GET /jobs/{id} and GET /jobs/{id}/logs.
	Read Scope = "read"
	// Operate may do everything Read may, and POST /deploy of an image already on the host.
	Operate Scope = "operate"
	// Push may do everything Operate may, and push images to /v2/.
	Push Scope = "push"
)

// ParseScope returns the Scope named s.
func ParseScope(s string) (Scope, bool) {
	switch Scope(s) {
	case Read, Operate, Push:
		return Scope(s), true
	}
	return "", false
}

// Includes reports whether a token of scope s may do what needs scope need.
func (s Scope) Includes(need Scope) bool {
	switch s {
	case Push:
		return need == Read || need == Operate || need == Push
	case Operate:
		return need == Read || need == Operate
	case Read:
		return need == Read
	}
	return false
}

// Claims is what a token states about its holder. Which fields are set depends on Kind.
type Claims struct {
	// Kind is set by Parse; Mint takes the kind as an argument and ignores this field.
	Kind Kind

	// Repo is the full image repository (registry host + path, no tag or digest, as
	// steps.ExtractImageName returns it) of a Deploy token, or the "<host>/<path>"
	// a Registry token is bound to.
	Repo string
	// Project and Service are the com.docker.compose.project and .service labels of
	// the service a Deploy token is bound to.
	Project string
	Service string

	// Scope and Name belong to an Access token. Name is free text, to tell tokens
	// apart in a listing the owner keeps.
	Scope Scope
	Name  string

	// Expires is when the token stops being accepted; zero for an Access token without an expiry.
	Expires time.Time
}

// KindOf returns the kind a bearer credential claims by its prefix. A registry
// credential has no prefix and is never a bearer token of the API, so it is not found here.
func KindOf(bearer string) (Kind, bool) {
	switch {
	case strings.HasPrefix(bearer, deployPrefix):
		return Deploy, true
	case strings.HasPrefix(bearer, accessPrefix):
		return Access, true
	}
	return 0, false
}

type deployPayload struct {
	Repo    string `json:"repo"`
	Project string `json:"project"`
	Service string `json:"service"`
	Exp     int64  `json:"exp"`
}

type accessPayload struct {
	Scope Scope  `json:"scope"`
	Name  string `json:"name,omitempty"`
	Exp   int64  `json:"exp,omitempty"` // 0: never expires
}

// Mint returns a token of kind for c, valid for ttl. It panics on a kind it does not know.
func Mint(secret string, kind Kind, c Claims, ttl time.Duration) string {
	if kind == Access && ttl == 0 {
		return mintAt(secret, kind, c, time.Time{})
	}
	return mintAt(secret, kind, c, time.Now().Add(ttl))
}

func mintAt(secret string, kind Kind, c Claims, exp time.Time) string {
	switch kind {
	case Deploy:
		raw, _ := json.Marshal(deployPayload{Repo: c.Repo, Project: c.Project, Service: c.Service, Exp: exp.Unix()}) // cannot fail: plain strings + int
		return signed(secret, deployPrefix, deployDomain, raw)
	case Access:
		p := accessPayload{Scope: c.Scope, Name: c.Name}
		if !exp.IsZero() {
			p.Exp = exp.Unix()
		}
		raw, _ := json.Marshal(p) // cannot fail: two strings + int
		return signed(secret, accessPrefix, accessDomain, raw)
	case Registry:
		payload := strconv.FormatInt(exp.Unix(), 10) + ":" + c.Repo
		return base64.RawURLEncoding.EncodeToString([]byte(payload + ":" + mac(secret, registryDomain, payload)))
	}
	panic("token: unknown kind")
}

// Parse validates tok as a token of kind: its signature, its shape and, where it
// carries an expiry, that it has not expired at now. It never accepts another kind's token.
func Parse(secret string, kind Kind, tok string, now time.Time) (Claims, bool) {
	switch kind {
	case Deploy:
		raw, ok := verified(secret, deployPrefix, deployDomain, tok)
		if !ok {
			return Claims{}, false
		}
		var p deployPayload
		if json.Unmarshal(raw, &p) != nil || p.Repo == "" || p.Project == "" || p.Service == "" || now.Unix() > p.Exp {
			return Claims{}, false
		}
		return Claims{Kind: Deploy, Repo: p.Repo, Project: p.Project, Service: p.Service, Expires: time.Unix(p.Exp, 0)}, true
	case Access:
		c, ok := parseAccess(secret, tok)
		if !ok || (!c.Expires.IsZero() && now.After(c.Expires)) {
			return Claims{}, false
		}
		return c, true
	case Registry:
		return parseRegistry(secret, tok, now)
	}
	return Claims{}, false
}

// ExpiredAccess reports whether tok is an access token RollHook signed that has
// expired at now, and when it did: a refusal names the expiry only to its holder.
func ExpiredAccess(secret, tok string, now time.Time) (time.Time, bool) {
	c, ok := parseAccess(secret, tok)
	if !ok || c.Expires.IsZero() || !now.After(c.Expires) {
		return time.Time{}, false
	}
	return c.Expires, true
}

// ExpiredMessage is what a caller with an expired access token is told.
func ExpiredMessage(expired time.Time) string {
	return "access token expired on " + expired.UTC().Format(time.RFC3339) + ": mint a new one with rollhook token create"
}

// parseAccess checks the signature and shape of an access token, not its expiry.
func parseAccess(secret, tok string) (Claims, bool) {
	raw, ok := verified(secret, accessPrefix, accessDomain, tok)
	if !ok {
		return Claims{}, false
	}
	var p accessPayload
	if json.Unmarshal(raw, &p) != nil {
		return Claims{}, false
	}
	if _, valid := ParseScope(string(p.Scope)); !valid {
		return Claims{}, false
	}
	c := Claims{Kind: Access, Scope: p.Scope, Name: p.Name}
	if p.Exp != 0 {
		c.Expires = time.Unix(p.Exp, 0)
	}
	return c, true
}

// signed returns prefix + base64url(raw) + "." + the signature of that body.
func signed(secret, prefix, domain string, raw []byte) string {
	body := base64.RawURLEncoding.EncodeToString(raw)
	return prefix + body + "." + mac(secret, domain, body)
}

// verified checks the prefix and signature of a "<prefix><body>.<mac>" token and returns the decoded body.
func verified(secret, prefix, domain, tok string) ([]byte, bool) {
	rest, ok := strings.CutPrefix(tok, prefix)
	if !ok {
		return nil, false
	}
	body, sig, ok := strings.Cut(rest, ".")
	if !ok || body == "" || sig == "" || !macEqual(sig, mac(secret, domain, body)) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	return raw, err == nil
}

func parseRegistry(secret, tok string, now time.Time) (Claims, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return Claims{}, false
	}
	s := string(decoded)
	// The MAC is hex and holds no colon, so the last colon splits it off; the
	// repository may hold one (a host:port).
	cut := strings.LastIndex(s, ":")
	if cut < 0 {
		return Claims{}, false
	}
	payload, sig := s[:cut], s[cut+1:]
	expiry, repo, found := strings.Cut(payload, ":")
	if !found {
		return Claims{}, false
	}
	unix, err := strconv.ParseInt(expiry, 10, 64)
	if err != nil || !macEqual(sig, mac(secret, registryDomain, payload)) {
		return Claims{}, false
	}
	expires := time.Unix(unix, 0)
	if now.After(expires) {
		return Claims{}, false
	}
	return Claims{Kind: Registry, Repo: repo, Expires: expires}, true
}

func mac(secret, domain, message string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(domain + message))
	return hex.EncodeToString(h.Sum(nil))
}

func macEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

type contextKey struct{}

// WithClaims returns ctx carrying the claims of the Deploy or Access token that authenticated the request.
func WithClaims(ctx context.Context, c Claims) context.Context {
	return context.WithValue(ctx, contextKey{}, c)
}

// DeployFromContext returns the claims of a Deploy-token caller. ok is false for a
// caller authenticated any other way.
func DeployFromContext(ctx context.Context) (Claims, bool) { return fromContext(ctx, Deploy) }

// AccessFromContext returns the claims of an Access-token caller. ok is false for a
// caller authenticated any other way.
func AccessFromContext(ctx context.Context) (Claims, bool) { return fromContext(ctx, Access) }

func fromContext(ctx context.Context, kind Kind) (Claims, bool) {
	c, ok := ctx.Value(contextKey{}).(Claims)
	return c, ok && c.Kind == kind
}
