package receiver

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

func (e *testEnv) ref(name, tag string) string {
	return strings.TrimPrefix(e.srv.URL, "http://") + "/" + name + ":" + tag
}

// A second push of one tag removes the image the tag named before, unless something still needs it.
func TestPushOfAUsedTagRemovesTheSupersededImage(t *testing.T) {
	tests := []struct {
		name  string
		setup func(f *dockertest.Fake)
		tags  []string // further tags of the first image
		want  []string
	}{
		{name: "no container uses it", want: []string{"first"}},
		{name: "a container uses it", setup: func(f *dockertest.Fake) {
			f.AddContainer(docker.Container{ID: "c1", State: "exited", ImageID: "first"})
		}},
		{name: "another tag names it", tags: []string{"team/app:v1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newEnv(t)
			c := env.client(t)
			ref := env.ref("team/app", "latest")
			// The daemon moves the tag to the image it loads.
			loads := 0
			env.daemon.onLoad = func() {
				loads++
				if loads == 1 {
					env.daemon.AddImage(docker.Image{ID: "first", RepoTags: append([]string{ref}, tt.tags...)})
					return
				}
				env.daemon.Untag(ref)
				env.daemon.AddImage(docker.Image{ID: "second", RepoTags: []string{ref}})
			}
			if tt.setup != nil {
				tt.setup(env.daemon.Fake)
			}
			for _, layer := range []string{"one", "two"} {
				img := buildImage(mediaOCIManifest, layer)
				img.push(c, "team/app")
				expect(t, c.putManifest("team/app", "latest", img.mediaType, img.manifest), 201)
			}
			if got := env.daemon.RemovedImages(); !slices.Equal(got, tt.want) {
				t.Errorf("removed images = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPushLoadsOCIImage(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "base", "app")
	img.push(c, "team/app")

	resp := c.putManifest("team/app", "v1", img.mediaType, img.manifest)
	if got := resp.Header.Get("Docker-Content-Digest"); got != img.digest() {
		t.Errorf("Docker-Content-Digest = %q, want %q", got, img.digest())
	}
	expect(t, resp, 201)

	loads := env.daemon.loaded()
	if len(loads) != 1 {
		t.Fatalf("daemon got %d loads, want 1", len(loads))
	}
	wantArchive(t, loads[0], env.ref("team/app", "v1"), "v1", img.mediaType, img.manifest, img,
		append(img.blobs(), img.manifest)...)
	if got := env.daemon.order[0][:3]; strings.Join(got, ",") != "oci-layout,index.json,manifest.json" {
		t.Errorf("first entries = %v", got)
	}
}

func TestPushLoadsDockerSchema2Image(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaDockerManifest, "only")
	img.push(c, "app")
	expect(t, c.putManifest("app", "latest", img.mediaType, img.manifest), 201)

	loads := env.daemon.loaded()
	if len(loads) != 1 {
		t.Fatalf("daemon got %d loads, want 1", len(loads))
	}
	wantArchive(t, loads[0], env.ref("app", "latest"), "latest", mediaDockerManifest, img.manifest, img,
		append(img.blobs(), img.manifest)...)
}

func TestPushLoadsIndexWithAttestations(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	host := buildImage(mediaOCIManifest, "arm-base", "arm-app")
	att := buildImage(mediaOCIManifest, "attestation")
	host.push(c, "app")
	att.push(c, "app")
	expect(t, c.putManifest("app", host.digest(), host.mediaType, host.manifest), 201)
	expect(t, c.putManifest("app", att.digest(), att.mediaType, att.manifest), 201)
	if n := len(env.daemon.loaded()); n != 0 {
		t.Fatalf("a push by digest loaded %d images", n)
	}

	index, mt := buildIndex(mediaOCIIndex, childOf(host, "linux", "arm64"), childOf(att, "unknown", "unknown"))
	expect(t, c.putManifest("app", "v2", mt, index), 201)

	loads := env.daemon.loaded()
	if len(loads) != 1 {
		t.Fatalf("daemon got %d loads, want 1", len(loads))
	}
	want := append(append(host.blobs(), att.blobs()...), host.manifest, att.manifest, index)
	wantArchive(t, loads[0], env.ref("app", "v2"), "v2", mediaOCIIndex, index, host, want...)
}

func TestPushLoadsDockerManifestList(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	host := buildImage(mediaDockerManifest, "list")
	host.push(c, "app")
	expect(t, c.putManifest("app", host.digest(), host.mediaType, host.manifest), 201)
	index, mt := buildIndex(mediaDockerList, childOf(host, "linux", "arm64"))
	expect(t, c.putManifest("app", "v1", mt, index), 201)

	wantArchive(t, env.daemon.loaded()[0], env.ref("app", "v1"), "v1", mediaDockerList, index, host,
		append(host.blobs(), host.manifest, index)...)
}

func TestIndexSkipsChildrenNeverPushed(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	host := buildImage(mediaOCIManifest, "arm")
	other := buildImage(mediaOCIManifest, "amd") // never pushed
	host.push(c, "app")
	expect(t, c.putManifest("app", host.digest(), host.mediaType, host.manifest), 201)

	index, mt := buildIndex(mediaOCIIndex, childOf(other, "linux", "amd64"), childOf(host, "linux", "arm64"))
	expect(t, c.putManifest("app", "v1", mt, index), 201)

	got := env.daemon.loaded()[0]
	wantArchive(t, got, env.ref("app", "v1"), "v1", mediaOCIIndex, index, host,
		append(host.blobs(), host.manifest, index)...)
	for name := range got {
		if strings.Contains(name, strings.TrimPrefix(other.digest(), "sha256:")) {
			t.Errorf("archive holds the child that was never pushed: %s", name)
		}
	}
}

func TestIndexWithoutHostPlatformIsRefused(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	other := buildImage(mediaOCIManifest, "amd")
	other.push(c, "app")
	expect(t, c.putManifest("app", other.digest(), other.mediaType, other.manifest), 201)
	index, mt := buildIndex(mediaOCIIndex, childOf(other, "linux", "amd64"))

	body := expect(t, c.putManifest("app", "v1", mt, index), 400)
	if !strings.Contains(body, "MANIFEST_BLOB_UNKNOWN") || !strings.Contains(body, "linux/arm64") {
		t.Errorf("body = %s", body)
	}
	if n := len(env.daemon.loaded()); n != 0 {
		t.Errorf("daemon got %d loads", n)
	}
}

func TestMissingLayerIsRefused(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "one", "two")
	c.pushBlob("app", img.config)
	c.pushBlob("app", img.layers[0]) // the second layer is never pushed

	body := expect(t, c.putManifest("app", "v1", img.mediaType, img.manifest), 400)
	if !strings.Contains(body, "MANIFEST_BLOB_UNKNOWN") || !strings.Contains(body, sum(img.layers[1])) {
		t.Errorf("body = %s", body)
	}
	if n := len(env.daemon.loaded()); n != 0 {
		t.Errorf("daemon got %d loads", n)
	}
}

func TestMissingLayerOfHostChildInIndexIsRefused(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	host := buildImage(mediaOCIManifest, "one", "two")
	c.pushBlob("app", host.config)
	c.pushBlob("app", host.layers[0])
	expect(t, c.putManifest("app", host.digest(), host.mediaType, host.manifest), 201)
	index, mt := buildIndex(mediaOCIIndex, childOf(host, "linux", "arm64"))

	body := expect(t, c.putManifest("app", "v1", mt, index), 400)
	if !strings.Contains(body, sum(host.layers[1])) {
		t.Errorf("body = %s", body)
	}
}

func TestBlobOfAnotherRepositoryIsNotUsed(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "shared")
	img.push(c, "one")
	// "two" never pushed these blobs: it must not load them by naming their digests.
	body := expect(t, c.putManifest("two", "v1", img.mediaType, img.manifest), 400)
	if !strings.Contains(body, "MANIFEST_BLOB_UNKNOWN") {
		t.Errorf("body = %s", body)
	}
}

func TestLoadErrorInsideA200Answer(t *testing.T) {
	env := newEnv(t)
	env.daemon.answer = `{"stream":"Loading layer"}` + "\n" + `{"errorDetail":{"message":"invalid tar header"},"error":"invalid tar header"}` + "\n"
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "bad")
	img.push(c, "app")

	body := expect(t, c.putManifest("app", "v1", img.mediaType, img.manifest), 400)
	if !strings.Contains(body, "invalid tar header") || !strings.Contains(body, `"errors"`) {
		t.Errorf("body = %s", body)
	}
}

func TestDaemonUnreachableAnswers503(t *testing.T) {
	env := newEnv(t)
	env.daemon.err = fmt.Errorf("dial: %w", docker.ErrDaemonUnreachable)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "down")
	img.push(c, "app")

	body := expect(t, c.putManifest("app", "v1", img.mediaType, img.manifest), 503)
	if !strings.Contains(body, "UNAVAILABLE") {
		t.Errorf("body = %s", body)
	}
}

func TestOtherLoadErrorAnswers500WithDockerMessage(t *testing.T) {
	env := newEnv(t)
	env.daemon.err = errors.New("no space left on device")
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "full")
	img.push(c, "app")

	body := expect(t, c.putManifest("app", "v1", img.mediaType, img.manifest), 500)
	if !strings.Contains(body, "no space left on device") {
		t.Errorf("body = %s", body)
	}
}

func TestParallelPushesShareALayer(t *testing.T) {
	env := newEnv(t)
	// Overlap shows only if the pushes happen to collide; the lock held during every load is the proof.
	env.daemon.onLoad = func() {
		if env.rc.loadMu.TryLock() {
			env.rc.loadMu.Unlock()
			t.Error("a load ran without the load lock")
		}
	}
	c := env.client(t)

	type push struct{ name, tag string }
	pushes := []push{{"one", "v1"}, {"one", "v2"}, {"two", "v1"}, {"two", "v2"}}
	var wg sync.WaitGroup
	for i, p := range pushes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Every image has the same first layer and one of its own.
			img := buildImage(mediaOCIManifest, "shared", fmt.Sprint("own-", i))
			img.push(c, p.name)
			expect(t, c.putManifest(p.name, p.tag, img.mediaType, img.manifest), 201)
		}()
	}
	wg.Wait()

	loads := env.daemon.loaded()
	if len(loads) != len(pushes) {
		t.Fatalf("daemon got %d loads, want %d", len(loads), len(pushes))
	}
	shared := "blobs/sha256/" + strings.TrimPrefix(sum(buildImage(mediaOCIManifest, "shared").layers[0]), "sha256:")
	for _, l := range loads {
		if len(l[shared]) == 0 {
			t.Errorf("a load is missing the shared layer")
		}
	}
	if m := env.daemon.maxActive.Load(); m != 1 {
		t.Errorf("%d loads ran at once, want 1", m)
	}
}
