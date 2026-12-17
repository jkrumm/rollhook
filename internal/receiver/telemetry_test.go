package receiver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

// serveTraced puts the receiver behind the server span middleware the way main does.
func serveTraced(t *testing.T, env *testEnv) {
	t.Helper()
	env.srv.Close()
	env.srv = httptest.NewServer(telemetry.Handler(env.rc, func(r *http.Request) bool { return !TracedRequest(r) }))
	t.Cleanup(env.srv.Close)
}

// A push is one span, the manifest PUT that loads the image, with the load as its
// child: the blob uploads, a ping and a manifest by digest add none.
func TestPush_OneSpanWithTheLoadAsChild(t *testing.T) {
	rec := telemetrytest.Install(t)
	env := newEnv(t)
	serveTraced(t, env)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "base", "app")
	for _, blob := range img.blobs() {
		c.pushBlobChunked("team/app", blob, 3)
	}
	expect(t, c.do("GET", "/v2/", nil), 200)
	expect(t, c.putManifest("team/app", img.digest(), img.mediaType, img.manifest), 201)
	expect(t, c.putManifest("team/app", "v1", img.mediaType, img.manifest), 201)

	if names := rec.SpanNames(); len(names) != 2 {
		t.Fatalf("spans = %v, want the push and its load", names)
	}
	push := rec.Span(t, "push team/app:v1")
	load := rec.Span(t, "load image")
	if load.Parent().SpanID() != push.SpanContext().SpanID() {
		t.Error("the load is not a child of the push span")
	}
	for _, s := range rec.Spans() {
		for _, kv := range s.Attributes() {
			if strings.Contains(kv.Value.String(), "Basic ") || strings.Contains(kv.Value.String(), testSecret) {
				t.Errorf("span %s exports %s=%s", s.Name(), kv.Key, kv.Value.String())
			}
		}
	}
}

func TestPush_RecordsLoadDurationAndBytes(t *testing.T) {
	rec := telemetrytest.Install(t)
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "base", "app")
	var want int64
	for _, blob := range img.blobs() {
		c.pushBlobChunked("app", blob, 2)
		want += int64(len(blob))
	}
	expect(t, c.putManifest("app", "v1", img.mediaType, img.manifest), 201)

	var bytes int64 = -1
	var loads uint64
	for _, m := range rec.Metrics(t) {
		switch m.Name {
		case "rollhook.push.bytes":
			if s, ok := m.Data.(metricdata.Sum[int64]); ok && len(s.DataPoints) == 1 {
				bytes = s.DataPoints[0].Value
			}
		case "rollhook.image.load.duration":
			if h, ok := m.Data.(metricdata.Histogram[float64]); ok && len(h.DataPoints) == 1 {
				loads = h.DataPoints[0].Count
				if v, _ := h.DataPoints[0].Attributes.Value("result"); v.AsString() != "ok" {
					t.Errorf("load result = %v", v)
				}
			}
		}
	}
	if bytes != want {
		t.Errorf("rollhook.push.bytes = %d, want the %d blob bytes pushed", bytes, want)
	}
	if loads != 1 {
		t.Errorf("rollhook.image.load.duration count = %d, want 1", loads)
	}
}
