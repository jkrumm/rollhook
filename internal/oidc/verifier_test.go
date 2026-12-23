package oidc_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
)

var (
	testKey    *rsa.PrivateKey
	testServer *httptest.Server
	testIssuer string
)

func TestMain(m *testing.M) {
	var err error
	testKey, err = rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic("generate RSA key: " + err.Error())
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{ //nolint:errcheck // a failed write fails the request under test
			"issuer":   testIssuer,
			"jwks_uri": testIssuer + "/.well-known/jwks",
		})
	})
	mux.HandleFunc("/.well-known/jwks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck // a failed write fails the request under test
			"keys": []map[string]any{rsaPublicKeyToJWK(&testKey.PublicKey, "test-key-1")},
		})
	})

	testServer = httptest.NewServer(mux)
	testIssuer = testServer.URL

	code := m.Run()
	testServer.Close()
	os.Exit(code)
}

// rsaPublicKeyToJWK converts an RSA public key to a JWK map.
func rsaPublicKeyToJWK(pub *rsa.PublicKey, kid string) map[string]any {
	return map[string]any{
		"kty": "RSA",
		"use": "sig",
		"alg": "RS256",
		"kid": kid,
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}
}

// signJWT creates a signed RS256 JWT without external JWT libraries.
func signJWT(key *rsa.PrivateKey, header, payload map[string]any) (string, error) {
	hJSON, _ := json.Marshal(header)
	pJSON, _ := json.Marshal(payload)
	hEnc := base64.RawURLEncoding.EncodeToString(hJSON)
	pEnc := base64.RawURLEncoding.EncodeToString(pJSON)
	sigInput := hEnc + "." + pEnc

	h := sha256.Sum256([]byte(sigInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
	if err != nil {
		return "", err
	}
	return sigInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func makeToken(repo, ref string, expOffset int64) (string, error) {
	now := time.Now().Unix()
	return signJWT(testKey,
		map[string]any{"alg": "RS256", "typ": "JWT", "kid": "test-key-1"},
		map[string]any{
			"iss":              testIssuer,
			"sub":              "repo:" + repo + ":ref:" + ref,
			"aud":              testIssuer,
			"ref":              ref,
			"repository":       repo,
			"repository_owner": "testorg",
			"actor":            "test-actor",
			"iat":              now,
			"nbf":              now,
			"exp":              now + expOffset,
		},
	)
}

func newVerifier(t *testing.T) *oidcpkg.Verifier {
	t.Helper()
	return oidcpkg.New(testIssuer, testIssuer)
}

func TestVerify_ValidToken(t *testing.T) {
	v := newVerifier(t)
	tok, err := makeToken("testorg/myapp", "refs/heads/main", 3600)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := v.Verify(context.Background(), tok)
	if err != nil {
		t.Fatalf("expected valid token, got error: %v", err)
	}
	if claims.Repository != "testorg/myapp" {
		t.Errorf("repository = %q, want %q", claims.Repository, "testorg/myapp")
	}
	if claims.Ref != "refs/heads/main" {
		t.Errorf("ref = %q, want %q", claims.Ref, "refs/heads/main")
	}
}

func TestVerify_ExpiredToken(t *testing.T) {
	v := newVerifier(t)
	tok, err := makeToken("testorg/myapp", "refs/heads/main", -1) // expired
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.Verify(context.Background(), tok)
	if err == nil {
		t.Error("expected error for expired token, got nil")
	}
}

func TestVerify_WrongIssuer(t *testing.T) {
	v := newVerifier(t)
	// Sign a token with a different issuer claim
	tok, _ := signJWT(testKey,
		map[string]any{"alg": "RS256", "typ": "JWT", "kid": "test-key-1"},
		map[string]any{
			"iss": "https://wrong.issuer.example.com",
			"sub": "repo:testorg/myapp:ref:refs/heads/main",
			"aud": testIssuer,
			"exp": time.Now().Unix() + 3600,
			"iat": time.Now().Unix(),
		},
	)
	_, err := v.Verify(context.Background(), tok)
	if err == nil {
		t.Error("expected error for wrong issuer, got nil")
	}
}

func TestVerify_WrongAudience(t *testing.T) {
	v := oidcpkg.New(testIssuer, "https://rollhook.example.com")
	now := time.Now().Unix()
	tok, err := signJWT(testKey, // aud is the issuer, not the server's URL
		map[string]any{"alg": "RS256", "typ": "JWT", "kid": "test-key-1"},
		map[string]any{"iss": testIssuer, "aud": testIssuer, "repository": "testorg/myapp", "iat": now, "exp": now + 3600},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(context.Background(), tok); err == nil {
		t.Error("expected error for a token of another audience, got nil")
	}
}

// New does no I/O: the discovery document is fetched by the first token, and a failed
// fetch is tried again by the next one.
func TestVerify_FetchesOnTheFirstTokenAndRetriesAfterAFailure(t *testing.T) {
	var up atomic.Bool
	var hits atomic.Int32
	var gate *httptest.Server
	gate = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if !up.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{ //nolint:errcheck // a failed write fails the request under test
			"issuer":   gate.URL,
			"jwks_uri": testIssuer + "/.well-known/jwks",
		})
	}))
	defer gate.Close()

	v := oidcpkg.New(gate.URL, gate.URL)
	if hits.Load() != 0 {
		t.Fatalf("New fetched the discovery document (%d requests)", hits.Load())
	}
	now := time.Now().Unix()
	tok, err := signJWT(testKey,
		map[string]any{"alg": "RS256", "typ": "JWT", "kid": "test-key-1"},
		map[string]any{"iss": gate.URL, "aud": gate.URL, "repository": "testorg/myapp", "iat": now, "exp": now + 3600},
	)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := v.Verify(context.Background(), tok); err == nil {
		t.Fatal("a token verified while the issuer was down")
	}
	if hits.Load() != 1 {
		t.Fatalf("requests after the first token = %d, want 1", hits.Load())
	}

	up.Store(true)
	claims, err := v.Verify(context.Background(), tok)
	if err != nil || claims.Repository != "testorg/myapp" {
		t.Fatalf("Verify once the issuer answers = %+v, %v", claims, err)
	}
	if _, err := v.Verify(context.Background(), tok); err != nil {
		t.Fatalf("second Verify: %v", err)
	}
	if hits.Load() != 2 {
		t.Errorf("discovery requests = %d, want 2 (one failed, one cached)", hits.Load())
	}
}

func TestVerify_InvalidSignature(t *testing.T) {
	v := newVerifier(t)
	tok, err := makeToken("testorg/myapp", "refs/heads/main", 3600)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt the signature (last segment)
	parts := splitToken(tok)
	if len(parts) != 3 {
		t.Fatal("expected 3 JWT parts")
	}
	corrupted := parts[0] + "." + parts[1] + ".invalidsignature"
	_, err = v.Verify(context.Background(), corrupted)
	if err == nil {
		t.Error("expected error for invalid signature, got nil")
	}
}

func TestVerify_MalformedJWT(t *testing.T) {
	v := newVerifier(t)
	_, err := v.Verify(context.Background(), "eyJub3QudmFsaWQ=")
	if err == nil {
		t.Error("expected error for malformed JWT, got nil")
	}
}

func TestIsJWT(t *testing.T) {
	if !oidcpkg.IsJWT("eyJhbGciOiJSUzI1NiJ9.payload.sig") {
		t.Error("IsJWT returned false for valid JWT prefix")
	}
	if oidcpkg.IsJWT("abc123plaintoken") {
		t.Error("IsJWT returned true for non-JWT token")
	}
	if oidcpkg.IsJWT("") {
		t.Error("IsJWT returned true for empty string")
	}
}

func TestClaimsFromContext(t *testing.T) {
	ctx := context.Background()
	_, ok := oidcpkg.ClaimsFromContext(ctx)
	if ok {
		t.Error("expected no claims in empty context")
	}

	c := oidcpkg.Claims{Repository: "testorg/myapp", Ref: "refs/heads/main"}
	ctx = oidcpkg.WithClaims(ctx, c)
	got, ok := oidcpkg.ClaimsFromContext(ctx)
	if !ok {
		t.Fatal("expected claims in context")
	}
	if got.Repository != "testorg/myapp" {
		t.Errorf("repository = %q, want %q", got.Repository, "testorg/myapp")
	}
}

func splitToken(tok string) []string {
	var parts []string
	start := 0
	for i := 0; i <= len(tok); i++ {
		if i == len(tok) || tok[i] == '.' {
			parts = append(parts, tok[start:i])
			start = i + 1
		}
	}
	return parts
}

// Callers that arrive while the issuer does not answer share one fetch, and each leaves when its own
// context ends: nobody queues behind another's timeout.
func TestVerify_ConcurrentCallersShareOneFetch(t *testing.T) {
	release := make(chan struct{})
	var hits atomic.Int32
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		<-release
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer gate.Close()
	defer close(release)

	v := oidcpkg.New(gate.URL, gate.URL)
	const callers = 8
	errs := make(chan error, callers)
	for range callers {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			_, err := v.Verify(ctx, "eyJhbGciOiJSUzI1NiJ9.e30.sig")
			errs <- err
		}()
	}
	for range callers {
		select {
		case err := <-errs:
			if err == nil {
				t.Error("a caller verified against an issuer that never answered")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a caller was still waiting after its own context ended")
		}
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("discovery requests = %d, want 1", got)
	}
}
