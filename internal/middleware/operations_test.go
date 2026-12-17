package middleware

import (
	"testing"

	"github.com/jkrumm/rollhook/internal/accesstoken"
)

// The table is default deny: what it does not list is closed to every access token, and a
// read token never reaches an operate operation.
func TestAccessAllowed_ScopeTable(t *testing.T) {
	tests := []struct {
		operation string
		read      bool
		operate   bool
	}{
		{"get-services", true, true},
		{"get-jobs", true, true},
		{"get-job", true, true},
		{"stream-job-logs", true, true},
		{"get-job-container-logs", true, true},
		{"post-deploy", false, true},
		{"post-rollback", false, true},
		{"post-auth-token", false, false}, // a push credential never comes from an access token
		{"get-ready", false, false},
		{"", false, false},
	}
	for _, tc := range tests {
		for scope, want := range map[accesstoken.Scope]bool{accesstoken.Read: tc.read, accesstoken.Operate: tc.operate} {
			if got := accessAllowed(accesstoken.Claims{Scope: scope}, tc.operation); got != want {
				t.Errorf("accessAllowed(%s, %q) = %v, want %v", scope, tc.operation, got, want)
			}
		}
	}
}

func TestAccessAllowed_UnknownScopeIsRefused(t *testing.T) {
	if accessAllowed(accesstoken.Claims{Scope: "admin"}, "get-jobs") {
		t.Error("a scope the table does not know was allowed")
	}
}

func TestHasVerifier(t *testing.T) {
	if hasVerifier(nil) {
		t.Error("a nil interface is no verifier")
	}
	var typedNil *fakeVerifier
	if hasVerifier(typedNil) {
		t.Error("a typed nil pointer is no verifier")
	}
	if !hasVerifier(&fakeVerifier{}) {
		t.Error("a live verifier was not recognised")
	}
}
