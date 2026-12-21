package receiver

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestUploadByPatchAndBySinglePost(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	data := []byte(strings.Repeat("layer bytes ", 1000))

	c.pushBlobChunked("team/app", data, 4)
	c.pushBlob("team/other", []byte("single post"))

	for name, blob := range map[string][]byte{"team/app": data, "team/other": []byte("single post")} {
		resp := c.do("HEAD", "/v2/"+name+"/blobs/"+sum(blob), nil)
		if got := resp.Header.Get("Content-Length"); got != fmt.Sprint(len(blob)) {
			t.Errorf("%s: Content-Length = %q, want %d", name, got, len(blob))
		}
		expect(t, resp, 200)
	}
}

func TestStartUploadAnswers202WithLocationAndRange(t *testing.T) {
	c := newEnv(t).client(t)
	resp := c.do("POST", "/v2/app/blobs/uploads/", nil)
	if !strings.HasPrefix(resp.Header.Get("Location"), "/v2/app/blobs/uploads/") || resp.Header.Get("Range") != "0-0" {
		t.Errorf("Location = %q, Range = %q", resp.Header.Get("Location"), resp.Header.Get("Range"))
	}
	expect(t, resp, 202)
}

func TestMountAndFromAreIgnored(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	other := []byte("somewhere else")
	c.pushBlob("one", other)

	resp := c.do("POST", "/v2/two/blobs/uploads/?mount="+sum(other)+"&from=one", nil)
	if !strings.HasPrefix(resp.Header.Get("Location"), "/v2/two/blobs/uploads/") {
		t.Errorf("Location = %q", resp.Header.Get("Location"))
	}
	expect(t, resp, 202)
	// The mount did not happen: "two" still has to upload the blob itself.
	expect(t, c.do("HEAD", "/v2/two/blobs/"+sum(other), nil), 404)
}

func TestDigestMismatchIsRefused(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	data := []byte("the real bytes")
	wrong := sum([]byte("other bytes"))

	t.Run("patch then put", func(t *testing.T) {
		resp := c.do("POST", "/v2/app/blobs/uploads/", nil)
		loc := resp.Header.Get("Location")
		expect(t, resp, 202)
		loc = patch(t, c, loc, data)
		body := expect(t, c.do("PUT", loc+"?digest="+wrong, nil), 400)
		if !strings.Contains(body, "DIGEST_INVALID") {
			t.Errorf("body = %s", body)
		}
		// The failed upload is gone.
		expect(t, c.do("PATCH", loc, data), 404)
	})
	t.Run("single post", func(t *testing.T) {
		expect(t, c.do("POST", "/v2/app/blobs/uploads/?digest="+wrong, data), 400)
	})
	if _, ok := env.rc.store.size(digest(sum(data))); ok {
		t.Error("the blob was stored")
	}
	if _, ok := env.rc.store.size(digest(wrong)); ok {
		t.Error("a blob was stored under the wrong digest")
	}
}

func patch(t *testing.T, c *client, loc string, data []byte) string {
	t.Helper()
	resp := c.do("PATCH", loc, data)
	next := resp.Header.Get("Location")
	expect(t, resp, 202)
	return next
}

func TestPatchRangeMustContinueTheUpload(t *testing.T) {
	c := newEnv(t).client(t)
	resp := c.do("POST", "/v2/app/blobs/uploads/", nil)
	loc := resp.Header.Get("Location")
	expect(t, resp, 202)
	loc = patch(t, c, loc, []byte("12345"))
	expect(t, c.do("PATCH", loc, []byte("x"), "Content-Range", "0-0"), 416)
	expect(t, c.do("PATCH", loc, []byte("6789"), "Content-Range", "5-8"), 202)
}

func TestUnknownUploadIs404(t *testing.T) {
	c := newEnv(t).client(t)
	id := strings.Repeat("0", 32)
	expect(t, c.do("PATCH", "/v2/app/blobs/uploads/"+id, []byte("x")), 404)
	expect(t, c.do("PUT", "/v2/app/blobs/uploads/"+id+"?digest="+sum(nil), nil), 404)
	expect(t, c.do("PATCH", "/v2/app/blobs/uploads/not-an-id", []byte("x")), 404)
}

func TestPathTraversalIsRefused(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	data := []byte("x")
	cases := []struct{ name, method, path string }{
		{"name with ..", "POST", "/v2/a/../b/blobs/uploads/"},
		{"name starting with ..", "POST", "/v2/../blobs/uploads/"},
		{"name with encoded ..", "POST", "/v2/a/%2e%2e/b/blobs/uploads/"},
		{"upper case name", "POST", "/v2/App/blobs/uploads/"},
		{"digest that is ..", "HEAD", "/v2/app/blobs/.."},
		{"digest with .. in the hex", "HEAD", "/v2/app/blobs/sha256:" + strings.Repeat(".", 64)},
		{"digest query with ..", "PUT", "/v2/app/blobs/uploads/" + strings.Repeat("0", 32) + "?digest=sha256:../x"},
		{"manifest digest with ..", "PUT", "/v2/app/manifests/sha256:.."},
		{"tag with ..", "PUT", "/v2/app/manifests/v1..2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := c.do(tc.method, tc.path, data, "Content-Type", mediaOCIManifest)
			if resp.StatusCode != 400 {
				t.Errorf("status = %d, want 400", resp.StatusCode)
			}
		})
	}
}

func TestHeadOfAnotherRepositorysBlobIs404(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	data := []byte("pushed to one")
	c.pushBlob("one", data)

	expect(t, c.do("HEAD", "/v2/one/blobs/"+sum(data), nil), 200)
	expect(t, c.do("HEAD", "/v2/two/blobs/"+sum(data), nil), 404)
	expect(t, c.do("HEAD", "/v2/one/blobs/"+sum([]byte("never pushed")), nil), 404)
}

func TestHeadAndPutTouchTheBlob(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	data := []byte("touched")
	d := digest(sum(data))
	c.pushBlob("app", data)
	if got := mtime(t, env, d); !got.Equal(env.clock.Now()) {
		t.Fatalf("mtime after PUT = %v, want %v", got, env.clock.Now())
	}

	env.clock.Advance(3 * 24 * time.Hour)
	expect(t, c.do("HEAD", "/v2/app/blobs/"+string(d), nil), 200)
	if got := mtime(t, env, d); !got.Equal(env.clock.Now()) {
		t.Errorf("mtime after HEAD = %v, want %v", got, env.clock.Now())
	}

	env.clock.Advance(3 * 24 * time.Hour)
	c.pushBlob("app", data) // pushed again
	if got := mtime(t, env, d); !got.Equal(env.clock.Now()) {
		t.Errorf("mtime after a second PUT = %v, want %v", got, env.clock.Now())
	}
}

func TestARequestBodyAboveTheCacheCapIsRefused(t *testing.T) {
	env := newEnv(t)
	env.rc.store.maxBytes = 10
	c := env.client(t)
	big := []byte(strings.Repeat("x", 11))

	expect(t, c.do("POST", "/v2/app/blobs/uploads/?digest="+sum(big), big), 413)

	resp := c.do("POST", "/v2/app/blobs/uploads/", nil)
	loc := resp.Header.Get("Location")
	expect(t, resp, 202)
	expect(t, c.do("PATCH", loc, big), 413)
	expect(t, c.do("PUT", loc+"?digest="+sum(big), big), 413)

	small := []byte(strings.Repeat("x", 10))
	c.pushBlob("app", small)
}
