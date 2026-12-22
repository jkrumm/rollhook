package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jkrumm/rollhook/internal/token"
)

func TestWhoami(t *testing.T) {
	srv, _, _ := fullServer(t)
	for _, tc := range []struct {
		name, auth, kind, scope, holder string
		status                          int
	}{
		{"the secret is no token", "Bearer " + testSecret, "", "", "", http.StatusUnauthorized},
		{"read token", accessHeader(token.Read), "access", "read", "test", http.StatusOK},
		{"operate token", accessHeader(token.Operate), "access", "operate", "test", http.StatusOK},
		{"push token", accessHeader(token.Push), "access", "push", "test", http.StatusOK},
		{"deploy token", deployTokenHeader(), "", "", "", http.StatusForbidden},
		{"wrong token", "Bearer nope", "", "", "", http.StatusUnauthorized},
		{"no token", "", "", "", "", http.StatusUnauthorized},
	} {
		w := doRequest(t, srv, http.MethodGet, "/whoami", "", tc.auth)
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d: %s", tc.name, w.Code, tc.status, w.Body.String())
			continue
		}
		if tc.status != http.StatusOK {
			continue
		}
		var got struct{ Kind, Scope, Name string }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v: %s", tc.name, err, w.Body.String())
		}
		if got.Kind != tc.kind || got.Scope != tc.scope || got.Name != tc.holder {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}
