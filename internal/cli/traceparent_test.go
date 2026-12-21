package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_SendsTraceparentWhenSet(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	c := newClient(srv.URL, "token", "test", nil)

	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	tests := []struct {
		name, traceparent, tracestate string
		want, wantState               string
	}{
		{"unset", "", "", "", ""},
		{"valid", tp, "", tp, ""},
		{"valid with state", tp, "vendor=1", tp, "vendor=1"},
		{"malformed is not sent", "not-a-traceparent", "vendor=1", "", ""},
		{"an injected header line is not sent", tp + "\r\nX-Evil: 1", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRACEPARENT", tc.traceparent)
			t.Setenv("TRACESTATE", tc.tracestate)
			if _, err := c.services(context.Background(), ""); err != nil {
				t.Fatal(err)
			}
			if v := got.Get("traceparent"); v != tc.want {
				t.Errorf("traceparent = %q, want %q", v, tc.want)
			}
			if v := got.Get("tracestate"); v != tc.wantState {
				t.Errorf("tracestate = %q, want %q", v, tc.wantState)
			}
		})
	}
}
