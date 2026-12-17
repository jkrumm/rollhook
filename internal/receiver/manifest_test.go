package receiver

import (
	"strings"
	"testing"
)

func TestManifestByDigestIsStoredButNotLoaded(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "bydigest")
	img.push(c, "app")

	resp := c.putManifest("app", img.digest(), img.mediaType, img.manifest)
	if got := resp.Header.Get("Docker-Content-Digest"); got != img.digest() {
		t.Errorf("Docker-Content-Digest = %q", got)
	}
	expect(t, resp, 201)
	if n := len(env.daemon.loaded()); n != 0 {
		t.Errorf("daemon got %d loads", n)
	}
	if _, ok := env.rc.store.size(digest(img.digest())); !ok {
		t.Error("manifest was not stored")
	}
}

func TestManifestDigestMustMatchTheBody(t *testing.T) {
	c := newEnv(t).client(t)
	img := buildImage(mediaOCIManifest, "mismatch")
	body := expect(t, c.putManifest("app", sum([]byte("other")), img.mediaType, img.manifest), 400)
	if !strings.Contains(body, "DIGEST_INVALID") {
		t.Errorf("body = %s", body)
	}
}

func TestInvalidManifestsAreRefused(t *testing.T) {
	c := newEnv(t).client(t)
	cases := map[string]struct {
		mediaType string
		body      string
	}{
		"not json":          {mediaOCIManifest, "{"},
		"schema 1":          {"application/vnd.docker.distribution.manifest.v1+prettyjws", `{"schemaVersion":1}`},
		"schema version 1":  {mediaDockerManifest, `{"schemaVersion":1,"config":{"digest":"sha256:` + strings.Repeat("a", 64) + `"}}`},
		"no config":         {mediaOCIManifest, `{"schemaVersion":2}`},
		"bad config digest": {mediaOCIManifest, `{"schemaVersion":2,"config":{"digest":"sha256:../x"}}`},
		"bad layer digest":  {mediaOCIManifest, `{"schemaVersion":2,"config":{"digest":"sha256:` + strings.Repeat("a", 64) + `"},"layers":[{"digest":"../etc"}]}`},
		"bad child digest":  {mediaOCIIndex, `{"schemaVersion":2,"manifests":[{"digest":"sha256:../.."}]}`},
		"index with config": {mediaOCIIndex, `{"schemaVersion":2,"config":{"digest":"sha256:` + strings.Repeat("a", 64) + `"},"manifests":[]}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			body := expect(t, c.putManifest("app", "v1", tc.mediaType, []byte(tc.body)), 400)
			if !strings.Contains(body, "MANIFEST_INVALID") {
				t.Errorf("body = %s", body)
			}
		})
	}
}

func TestOCIManifestWithoutMediaTypeIsAccepted(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "untyped")
	img.push(c, "app")
	// Content-Type is what the client sends; the document itself need not name a type.
	untyped := strings.Replace(string(img.manifest), `"mediaType":"`+mediaOCIManifest+`",`, "", 1)
	if untyped == string(img.manifest) {
		t.Fatal("test setup: mediaType not removed")
	}
	expect(t, c.putManifest("app", "v1", mediaOCIManifest, []byte(untyped)), 201)
	if n := len(env.daemon.loaded()); n != 1 {
		t.Errorf("daemon got %d loads", n)
	}
}

func TestOversizedManifestIsRefused(t *testing.T) {
	c := newEnv(t).client(t)
	body := expect(t, c.putManifest("app", "v1", mediaOCIManifest, []byte(strings.Repeat(" ", maxManifestBytes+1))), 400)
	if !strings.Contains(body, "too large") {
		t.Errorf("body = %s", body)
	}
}

func TestParseRoute(t *testing.T) {
	cases := []struct {
		path string
		want route
	}{
		{"/v2/", route{routePing, "", ""}},
		{"/v2", route{routePing, "", ""}},
		{"/v2/app/blobs/uploads/", route{routeUploadNew, "app", ""}},
		{"/v2/org/app/blobs/uploads/abc", route{routeUpload, "org/app", "abc"}},
		{"/v2/app/blobs/sha256:abc", route{routeBlob, "app", "sha256:abc"}},
		{"/v2/app/manifests/v1", route{routeManifest, "app", "v1"}},
		{"/v2/org/blobs/manifests/v1", route{routeManifest, "org/blobs", "v1"}},
		{"/v2/org/manifests/blobs/uploads/", route{routeUploadNew, "org/manifests", ""}},
		{"/v2/app/tags/list", route{}},
		{"/v2/_catalog", route{}},
		{"/v2x/app/blobs/uploads/", route{}},
		{"/", route{}},
	}
	for _, tc := range cases {
		if got := parseRoute(tc.path); got != tc.want {
			t.Errorf("parseRoute(%q) = %+v, want %+v", tc.path, got, tc.want)
		}
	}
}
