package docker

import (
	"net/http"
	"slices"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/trace"
)

// traceOptions keep the client's spans to what a reader can group: none for a ping nobody
// asked for, such as a readiness probe, and a name per route, never per container or image.
func traceOptions() []otelhttp.Option {
	return []otelhttp.Option{
		otelhttp.WithFilter(func(r *http.Request) bool {
			return !strings.HasSuffix(r.URL.Path, "/_ping") || trace.SpanContextFromContext(r.Context()).IsValid()
		}),
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return r.Method + " " + route(r.URL.Path)
		}),
	}
}

// route is the Engine API path with its version dropped and its container id or image
// reference, which may hold slashes, replaced.
func route(path string) string {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if len(segs) > 1 && strings.HasPrefix(segs[0], "v") && strings.Contains(segs[0], ".") {
		segs = segs[1:]
	}
	if len(segs) < 2 || (len(segs) == 2 && slices.Contains([]string{"json", "create", "load", "prune"}, segs[1])) {
		return "/" + strings.Join(segs, "/")
	}
	name := "{id}"
	if segs[0] == "images" {
		name = "{name}"
	}
	out := "/" + segs[0] + "/" + name
	if last := segs[len(segs)-1]; len(segs) > 2 && slices.Contains([]string{"json", "stop", "logs", "tag"}, last) {
		out += "/" + last
	}
	return out
}
