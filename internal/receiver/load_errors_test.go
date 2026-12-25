package receiver

import (
	"os"
	"testing"
)

// A blob the server cannot read is its own fault, a 500; only one that was never pushed is the client's.
func TestPush_AnUnreadableBlobIsA500(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	forbid := func(t *testing.T, env *testEnv, d string) {
		t.Helper()
		dg, err := parseDigest(d)
		if err != nil {
			t.Fatal(err)
		}
		path := env.rc.store.blobPath(dg)
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	}
	t.Run("a layer", func(t *testing.T) {
		env := newEnv(t)
		c := env.client(t)
		img := buildImage(mediaOCIManifest, "base")
		img.push(c, "team/app")
		forbid(t, env, sum(img.layers[0]))
		expect(t, c.putManifest("team/app", "v1", img.mediaType, img.manifest), 500)
	})
	t.Run("the manifest of an index child", func(t *testing.T) {
		env := newEnv(t)
		c := env.client(t)
		img := buildImage(mediaOCIManifest, "base")
		img.push(c, "team/app")
		expect(t, c.putManifest("team/app", img.digest(), img.mediaType, img.manifest), 201)
		forbid(t, env, img.digest())
		index, mediaType := buildIndex(mediaOCIIndex, childOf(img, env.rc.os, env.rc.arch))
		expect(t, c.putManifest("team/app", "v1", mediaType, index), 500)
	})
}
