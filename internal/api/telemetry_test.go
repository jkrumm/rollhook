package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

// A request that arrives with a traceparent is the parent of its job: the job
// span is in the caller's trace, the job stores the trace id and GET /jobs/{id} returns it.
func TestDeploy_JobJoinsTheCallersTrace(t *testing.T) {
	rec := telemetrytest.Install(t)
	srv, _, _, exec := newTestServerExec(t)
	handler := telemetry.Handler(srv, func(*http.Request) bool { return false })

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy?async=true", strings.NewReader(`{"image_tag":"localhost:7700/myapp:v1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader())
	req.Header.Set("traceparent", "00-"+traceID+"-00f067aa0ba902b7-01")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("deploy = %d: %s", w.Code, w.Body.String())
	}
	var deployed struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &deployed); err != nil {
		t.Fatal(err)
	}
	exec.Drain(5 * time.Second) // the job fails at discovery on the empty daemon: its spans end

	get := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/"+deployed.JobID, nil)
	get.Header.Set("Authorization", authHeader())
	gw := httptest.NewRecorder()
	handler.ServeHTTP(gw, get)
	var job struct {
		TraceID string `json:"trace_id"`
	}
	if err := json.Unmarshal(gw.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if job.TraceID != traceID {
		t.Errorf("GET /jobs/{id} trace_id = %q, want the caller's %s", job.TraceID, traceID)
	}

	deploySpan := rec.Span(t, "deploy myapp")
	if got := deploySpan.SpanContext().TraceID().String(); got != traceID {
		t.Errorf("the job span is in trace %s, want %s", got, traceID)
	}
	request := rec.Span(t, "POST")
	if deploySpan.Parent().SpanID() != request.SpanContext().SpanID() {
		t.Errorf("the job span's parent is %s, want the request's span %s", deploySpan.Parent().SpanID(), request.SpanContext().SpanID())
	}
}
