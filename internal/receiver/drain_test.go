package receiver

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// An upload that began before the signal finishes: its remaining chunks and its
// final PUT are let in, a new upload is refused with 503 and Retry-After.
func TestDrainLetsStartedUploadFinishAndRefusesNewOnes(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	data := []byte(strings.Repeat("layer bytes ", 100))

	resp := c.do("POST", "/v2/app/blobs/uploads/", nil)
	loc := resp.Header.Get("Location")
	expect(t, resp, 202)
	expect(t, c.do("PATCH", loc, data[:50]), 202)

	if !env.rc.Drain(time.Second) {
		t.Fatal("Drain reported requests in flight between two requests")
	}

	// The upload that began earlier completes.
	loc2 := ""
	resp = c.do("PATCH", loc, data[50:])
	loc2 = resp.Header.Get("Location")
	expect(t, resp, 202)
	expect(t, c.do("PUT", loc2+"?digest="+sum(data), nil), 201)
	expect(t, c.do("HEAD", "/v2/app/blobs/"+sum(data), nil), 200)

	// A new one is refused, by POST and by the monolithic form.
	for _, path := range []string{"/v2/app/blobs/uploads/", "/v2/app/blobs/uploads/?digest=" + sum([]byte("x"))} {
		resp = c.do("POST", path, []byte("x"))
		if got := resp.Header.Get("Retry-After"); got == "" {
			t.Errorf("POST %s: no Retry-After", path)
		}
		expect(t, resp, 503)
	}
	expect(t, c.do("PUT", "/v2/app/manifests/v1", []byte("{}"), "Content-Type", mediaOCIManifest), 503)
	// Reads still work.
	expect(t, c.do("GET", "/v2/", nil), 200)
}

// A load that is running when the signal comes finishes; Drain waits for it, and a
// new load is refused meanwhile.
func TestDrainWaitsForRunningLoad(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	finishLoad := sync.OnceFunc(func() { close(release) })
	env := newEnv(t)
	t.Cleanup(finishLoad) // before the server's Close, which waits for the load
	env.daemon.onLoad = func() {
		close(started)
		<-release
	}
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "base")
	img.push(c, "app")

	done := make(chan int, 1)
	go func() {
		resp := c.putManifest("app", "v1", img.mediaType, img.manifest)
		done <- resp.StatusCode
	}()
	<-started

	if env.rc.Drain(20 * time.Millisecond) {
		t.Fatal("Drain returned true while a load was running")
	}
	expect(t, c.putManifest("app", "v2", img.mediaType, img.manifest), 503)
	finishLoad()
	if !env.rc.Drain(5 * time.Second) {
		t.Fatal("Drain did not see the load finish")
	}
	if got := <-done; got != 201 {
		t.Errorf("the load that was running answered %d, want 201", got)
	}
	if n := len(env.daemon.loaded()); n != 1 {
		t.Errorf("daemon got %d loads, want 1", n)
	}
}
