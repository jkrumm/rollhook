package middleware

import (
	"testing"

	"github.com/jkrumm/rollhook/internal/token"
)

// The table is default deny: what it does not list is closed to every access token, and a
// read token never reaches an operate operation.
func TestAccessAllowed_ScopeTable(t *testing.T) {
	tests := []struct {
		operation string
		read      bool
		operate   bool
	}{
		{"get-whoami", true, true},
		{"get-services", true, true},
		{"get-jobs", true, true},
		{"get-job", true, true},
		{"stream-job-logs", true, true},
		{"get-job-container-logs", true, true},
		{"post-deploy-check", true, true},
		{"post-deploy", false, true},
		{"post-rollback", false, true},
		{"post-auth-token", false, false}, // a push credential never comes from an access token
		{"get-ready", false, false},
		{"", false, false},
	}
	for _, tc := range tests {
		for scope, want := range map[token.Scope]bool{token.Read: tc.read, token.Operate: tc.operate} {
			if got := accessAllowed(token.Claims{Scope: scope}, tc.operation); got != want {
				t.Errorf("accessAllowed(%s, %q) = %v, want %v", scope, tc.operation, got, want)
			}
		}
	}
}

func TestAccessAllowed_UnknownScopeIsRefused(t *testing.T) {
	if accessAllowed(token.Claims{Scope: "admin"}, "get-jobs") {
		t.Error("a scope the table does not know was allowed")
	}
}
