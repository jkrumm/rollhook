package docker

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

// A readiness probe pings without a span: it must not become a trace of its own.
func TestPing_WithoutAParentSpanLeavesNoSpan(t *testing.T) {
	rec := telemetrytest.Install(t)
	e := stubEngine(t, func(w http.ResponseWriter, _ *http.Request) {})

	if err := e.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := rec.SpanNames(); len(got) != 0 {
		t.Errorf("spans = %v, want none", got)
	}

	ctx, parent := telemetry.StartSpan(context.Background(), "parent")
	if err := e.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	parent.End()
	if got := rec.SpanNames(); len(got) != 2 {
		t.Errorf("spans = %v, want the ping under its parent", got)
	}
}

func TestSpanNames_HoldNoContainerIDOrImageRef(t *testing.T) {
	rec := telemetrytest.Install(t)
	e := stubEngine(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"no such thing"}`))
	})
	const id = "0123456789abcdef"
	const ref = "registry.example.com/org/app:v1"
	ctx, parent := telemetry.StartSpan(context.Background(), "parent")
	_, _ = e.InspectContainer(ctx, id)
	_ = e.StopContainer(ctx, id)
	_ = e.RemoveContainer(ctx, id)
	_, _ = e.InspectImage(ctx, ref)
	_ = e.TagImage(ctx, ref, ref)
	_ = e.RemoveImage(ctx, "sha256:"+id)
	_, _ = e.ListImages(ctx, "registry.example.com/org/app")
	parent.End()

	names := rec.SpanNames()
	for _, name := range names {
		if strings.Contains(name, id) || strings.Contains(name, "registry") {
			t.Errorf("span name %q holds an id or a ref", name)
		}
	}
	for _, want := range []string{
		"GET /containers/{id}/json", "POST /containers/{id}/stop", "DELETE /containers/{id}",
		"GET /images/{name}/json", "POST /images/{name}/tag", "DELETE /images/{name}", "GET /images/json",
	} {
		rec.Span(t, want)
	}
}
