package jobs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	"github.com/jkrumm/rollhook/internal/notifier"
	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

const deployImage = "registry.example.com/org/myapp:v2"

// deployFixture is an executor over a fake daemon that runs one service of one compose
// file, and the channel its finished jobs arrive on.
type deployFixture struct {
	e        *Executor
	store    *db.Store
	finished chan db.Job
}

func newDeployFixture(t *testing.T, daemon bool, rollout rolloutFunc) *deployFixture {
	t.Helper()
	cli := dockertest.New()
	if daemon {
		compose := filepath.Join(t.TempDir(), "compose.yml")
		content := "services:\n  web:\n    image: ${IMAGE_TAG:-registry.example.com/org/myapp:v1}\n    healthcheck:\n      test: [CMD, 'true']\n"
		if err := os.WriteFile(compose, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		cli.AddContainer(dockerpkg.Container{
			ID: "web1", Image: "registry.example.com/org/myapp:v1", State: "running", Created: 1,
			Labels: map[string]string{
				"com.docker.compose.project":              "shop",
				"com.docker.compose.service":              "web",
				"com.docker.compose.project.config_files": compose,
			},
		})
	}
	dataDir := t.TempDir()
	sqlDB, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	f := &deployFixture{store: db.NewStore(sqlDB), finished: make(chan db.Job, 4)}
	f.e = &Executor{
		docker:  cli,
		store:   f.store,
		dataDir: dataDir,
		cfg:     config.Config{DataDir: dataDir, HealthTimeoutMS: 1000},
		queue:   NewQueue(context.Background()),
		rollout: rollout,
		notify:  func(_ context.Context, _ notifier.Config, j db.Job) { f.finished <- j },
	}
	return f
}

func okRollout(context.Context, dockerpkg.API, composecheck.Stack, string, string, int, int, func(string), steps.Hooks) error {
	return nil
}

// submit queues a job from inside a request span, as the API does, and waits for it to finish.
func (f *deployFixture) submit(t *testing.T) (db.Job, trace.SpanContext) {
	t.Helper()
	reqCtx, req := telemetry.StartSpan(context.Background(), "POST /deploy")
	job := NewJob(deployImage)
	if err := f.e.Submit(reqCtx, job); err != nil {
		t.Fatal(err)
	}
	req.End()
	select {
	case got := <-f.finished:
		f.e.Drain(2 * time.Second)
		return got, req.SpanContext()
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not finish")
		return db.Job{}, trace.SpanContext{}
	}
}

func attrOf(s sdktrace.ReadOnlySpan, key string) string {
	v, _ := telemetrytest.Attr(s.Attributes(), key)
	return v
}

func TestDeploySpans_Success(t *testing.T) {
	rec := telemetrytest.Install(t)
	f := newDeployFixture(t, true, okRollout)
	job, reqSC := f.submit(t)
	if job.Status != db.StatusSuccess {
		t.Fatalf("job = %+v, want success", job)
	}

	root := rec.Span(t, "deploy myapp")
	if root.SpanContext().TraceID() != reqSC.TraceID() || root.Parent().SpanID() != reqSC.SpanID() {
		t.Errorf("the job span is not a child of the request span: trace %s parent %s, request %s/%s",
			root.SpanContext().TraceID(), root.Parent().SpanID(), reqSC.TraceID(), reqSC.SpanID())
	}
	for _, name := range []string{"discover", "validate", "image", "rollout", "prune"} {
		s := rec.Span(t, name)
		if s.Parent().SpanID() != root.SpanContext().SpanID() || s.SpanContext().TraceID() != reqSC.TraceID() {
			t.Errorf("step %s is not a child of the job span in the request's trace", name)
		}
		if s.Status().Code == codes.Error {
			t.Errorf("step %s failed: %+v", name, s.Status())
		}
	}
	if len(rec.Spans()) != 7 {
		t.Errorf("spans = %v, want the request, the job and its five steps", rec.SpanNames())
	}
	if root.Status().Code == codes.Error {
		t.Errorf("job span status = %+v", root.Status())
	}
	if got := attrOf(root, "deploy.status"); got != "success" {
		t.Errorf("deploy.status = %q", got)
	}

	stored, err := f.store.Get(job.ID)
	if err != nil || stored == nil {
		t.Fatalf("get job: %v %v", stored, err)
	}
	if stored.TraceID != reqSC.TraceID().String() {
		t.Errorf("stored trace id = %q, want the request's %s", stored.TraceID, reqSC.TraceID())
	}

	// The one log record per finished job keeps its body, severity and deploy.* attributes, inside the job's span.
	var rc *struct {
		body string
		sev  otellog.Severity
		attr map[string]string
		tid  trace.TraceID
		sid  trace.SpanID
	}
	for _, r := range rec.Logs() {
		if r.Body().AsString() != "Deploy: myapp "+deployImage {
			continue
		}
		rc = &struct {
			body string
			sev  otellog.Severity
			attr map[string]string
			tid  trace.TraceID
			sid  trace.SpanID
		}{r.Body().AsString(), r.Severity(), map[string]string{}, r.TraceID(), r.SpanID()}
		r.WalkAttributes(func(kv attribute.KeyValue) bool { rc.attr[string(kv.Key)] = kv.Value.String(); return true })
	}
	if rc == nil {
		t.Fatalf("no \"Deploy: myapp ...\" log record among %d records", len(rec.Logs()))
	}
	if rc.sev != otellog.SeverityInfo {
		t.Errorf("severity = %v, want info", rc.sev)
	}
	for k, want := range map[string]string{"deploy.service": "myapp", "deploy.image_tag": deployImage, "deploy.status": "success", "deploy.job_id": job.ID} {
		if rc.attr[k] != want {
			t.Errorf("%s = %q, want %q", k, rc.attr[k], want)
		}
	}
	if _, has := rc.attr["deploy.failure.kind"]; has {
		t.Error("a successful deploy's record carries a failure")
	}
	if rc.tid != root.SpanContext().TraceID() || rc.sid != root.SpanContext().SpanID() {
		t.Errorf("the record is not in the job's span: %s/%s", rc.tid, rc.sid)
	}

	attrs := durationPoint(t, rec)
	if v, _ := attrs.Value("service"); v.AsString() != "myapp" {
		t.Errorf("duration service = %v", v)
	}
	if v, _ := attrs.Value("result"); v.AsString() != "success" {
		t.Errorf("duration result = %v", v)
	}
	if _, has := attrs.Value("failure.kind"); has {
		t.Error("a successful deploy's duration carries a failure kind")
	}
}

func TestDeploySpans_Failure(t *testing.T) {
	rec := telemetrytest.Install(t)
	f := newDeployFixture(t, false, nil) // an empty daemon: discovery finds no service
	job, reqSC := f.submit(t)
	if job.Status != db.StatusFailed {
		t.Fatalf("job = %+v, want failed", job)
	}

	root := rec.Span(t, "deploy myapp")
	if root.Status().Code != codes.Error || root.Status().Description != string(db.FailureServiceNotFound) {
		t.Errorf("job span status = %+v, want error with the kind", root.Status())
	}
	if got := attrOf(root, "failure.kind"); got != string(db.FailureServiceNotFound) {
		t.Errorf("failure.kind = %q", got)
	}
	disc := rec.Span(t, "discover")
	if disc.Status().Code != codes.Error || attrOf(disc, "failure.kind") != string(db.FailureServiceNotFound) {
		t.Errorf("discover span = %+v %q", disc.Status(), attrOf(disc, "failure.kind"))
	}
	for _, s := range rec.Spans() {
		if s.Name() == "validate" || s.Name() == "rollout" {
			t.Errorf("a failed discover still ran %s", s.Name())
		}
		if s.SpanContext().TraceID() != reqSC.TraceID() {
			t.Errorf("span %s left the request's trace", s.Name())
		}
	}

	var found bool
	for _, r := range rec.Logs() {
		if r.Body().AsString() != "Deploy: myapp "+deployImage {
			continue
		}
		found = true
		if r.Severity() != otellog.SeverityError {
			t.Errorf("severity = %v, want error", r.Severity())
		}
		attrs := map[string]string{}
		r.WalkAttributes(func(kv attribute.KeyValue) bool { attrs[string(kv.Key)] = kv.Value.String(); return true })
		if attrs["deploy.status"] != "failed" || attrs["deploy.failure.kind"] != string(db.FailureServiceNotFound) ||
			attrs["deploy.failure.message"] == "" || attrs["deploy.failure.hint"] == "" {
			t.Errorf("failed record attributes = %v", attrs)
		}
	}
	if !found {
		t.Error("no deploy log record")
	}

	attrs := durationPoint(t, rec)
	if v, _ := attrs.Value("result"); v.AsString() != "failed" {
		t.Errorf("duration result = %v", v)
	}
	if v, _ := attrs.Value("failure.kind"); v.AsString() != string(db.FailureServiceNotFound) {
		t.Errorf("duration failure.kind = %v", v)
	}
}

func durationPoint(t *testing.T, rec *telemetrytest.Recorder) attribute.Set {
	t.Helper()
	for _, m := range rec.Metrics(t) {
		if m.Name != "rollhook.deploy.duration" {
			continue
		}
		h, ok := m.Data.(metricdata.Histogram[float64])
		if !ok || len(h.DataPoints) != 1 || h.DataPoints[0].Count != 1 {
			t.Fatalf("rollhook.deploy.duration = %+v, want one point of one deploy", m.Data)
		}
		return h.DataPoints[0].Attributes
	}
	t.Fatal("no rollhook.deploy.duration metric")
	return attribute.Set{}
}

func TestQueueDepthGauge(t *testing.T) {
	rec := telemetrytest.Install(t)
	started, release := make(chan struct{}), make(chan struct{})
	f := newDeployFixture(t, true, func(context.Context, dockerpkg.API, composecheck.Stack, string, string, int, int, func(string), steps.Hooks) error {
		close(started)
		<-release
		return nil
	})
	telemetry.ObserveQueueDepth(f.e.pending.Load)
	if err := f.e.Submit(context.Background(), NewJob(deployImage)); err != nil {
		t.Fatal(err)
	}
	<-started

	var depth int64 = -1
	for _, m := range rec.Metrics(t) {
		if g, ok := m.Data.(metricdata.Gauge[int64]); ok && m.Name == "rollhook.queue.depth" && len(g.DataPoints) == 1 {
			depth = g.DataPoints[0].Value
		}
	}
	close(release)
	<-f.finished
	f.e.Drain(2 * time.Second)
	if depth != 1 {
		t.Errorf("queue depth while one job runs = %d, want 1", depth)
	}
}

// A collector that never answers must not change how long a deploy takes: the
// exporters work off the job's path.
func TestHangingCollectorLeavesDeployDurationUnchanged(t *testing.T) {
	timeDeploy := func() time.Duration {
		f := newDeployFixture(t, true, okRollout)
		began := time.Now()
		if job, _ := f.submit(t); job.Status != db.StatusSuccess {
			t.Fatalf("job = %+v", job)
		}
		return time.Since(began)
	}
	baseline := timeDeploy()

	release := make(chan struct{})
	collector := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(collector.Close)
	t.Cleanup(func() { close(release) })
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)
	tele, err := telemetry.Setup(context.Background())
	if err != nil || !tele.Active() {
		t.Fatalf("Setup: active=%v err=%v", tele.Active(), err)
	}

	withCollector := timeDeploy()
	if withCollector > baseline+500*time.Millisecond {
		t.Errorf("a deploy took %s with a collector that never answers, %s without telemetry", withCollector, baseline)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	_ = tele.Shutdown(ctx)
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("Shutdown took %s with a 300ms bound", d)
	}
}
