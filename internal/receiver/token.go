package receiver

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

const registryTokenTTL = 15 * time.Minute

// MintRegistryToken creates a short-lived HMAC-signed credential scoped to one
// repository, written as the receiver sees it: "<host>/<path>", host included
// (for example "rollhook.example.com/team/app"). It is valid for registryTokenTTL
// and works for registry auth only; it is not the static secret.
//
// Format (base64url): "<expiry_unix>:<repository>:<hmac_hex>", where the HMAC is
// SHA-256 keyed with secret over "<expiry_unix>:<repository>".
func MintRegistryToken(secret, repository string) string {
	return mintToken(secret, repository, time.Now())
}

func mintToken(secret, repository string, now time.Time) string {
	payload := strconv.FormatInt(now.Add(registryTokenTTL).Unix(), 10) + ":" + repository
	return base64.RawURLEncoding.EncodeToString([]byte(payload + ":" + tokenMAC(secret, payload)))
}

// parseToken verifies the signature of a registry token and returns the
// repository and expiry it carries. ok is false for a malformed or forged token;
// the expiry is not compared with a clock here.
func parseToken(secret, token string) (repository string, expiry time.Time, ok bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", time.Time{}, false
	}
	s := string(decoded)

	// The MAC is hex and holds no colon, so the last colon splits it off; the
	// repository may hold one (a host:port).
	cut := strings.LastIndex(s, ":")
	if cut < 0 {
		return "", time.Time{}, false
	}
	payload, mac := s[:cut], s[cut+1:]
	expiryStr, repository, found := strings.Cut(payload, ":")
	if !found {
		return "", time.Time{}, false
	}
	unix, err := strconv.ParseInt(expiryStr, 10, 64)
	if err != nil {
		return "", time.Time{}, false
	}
	if subtle.ConstantTimeCompare([]byte(mac), []byte(tokenMAC(secret, payload))) != 1 {
		return "", time.Time{}, false
	}
	return repository, time.Unix(unix, 0), true
}

func tokenMAC(secret, message string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(message))
	return hex.EncodeToString(h.Sum(nil))
}

// Repository is the scope of a registry token for the repository path as it is
// pushed to this server: the host of ROLLHOOK_URL (publicURL) or, when that is
// unset, the host of the request (requestHost), then "/" and the path. It is the
// value MintRegistryToken takes.
func Repository(publicURL, requestHost, path string) string {
	host := hostOfURL(publicURL)
	if host == "" {
		host = requestHost
	}
	return host + "/" + path
}
