package receiver

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/token"
)

const testSecret = "test-secret"

// pushToken is the credential of the tests' client.
var pushToken = token.Mint(testSecret, token.Access, token.Claims{Scope: token.Push}, 0)

// fakeClock is the clock of the receiver under test.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeDaemon stands in for Docker: it records the entries of every archive it
// is sent and answers with a canned NDJSON body.
type fakeDaemon struct {
	*dockertest.Fake // the images and containers of the daemon

	mu        sync.Mutex
	loads     []map[string][]byte
	order     [][]string
	answer    string
	err       error
	onLoad    func() // called when a load starts, before the archive is read
	active    atomic.Int32
	maxActive atomic.Int32
}

func (d *fakeDaemon) LoadImage(_ context.Context, archive io.Reader) (io.ReadCloser, error) {
	if d.onLoad != nil {
		d.onLoad()
	}
	n := d.active.Add(1)
	defer d.active.Add(-1)
	for {
		m := d.maxActive.Load()
		if n <= m || d.maxActive.CompareAndSwap(m, n) {
			break
		}
	}
	entries := map[string][]byte{}
	var order []string
	tr := tar.NewReader(archive)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		entries[hdr.Name] = b
		order = append(order, hdr.Name)
	}
	if d.err != nil {
		return nil, d.err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loads = append(d.loads, entries)
	d.order = append(d.order, order)
	return io.NopCloser(strings.NewReader(d.answer)), nil
}

func (d *fakeDaemon) loaded() []map[string][]byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]map[string][]byte(nil), d.loads...)
}

type testEnv struct {
	rc     *Receiver
	srv    *httptest.Server
	daemon *fakeDaemon
	clock  *fakeClock
	dir    string
}

type envOption func(*Config)

func newEnv(t *testing.T, opts ...envOption) *testEnv {
	t.Helper()
	env := &testEnv{daemon: &fakeDaemon{Fake: dockertest.New()}, clock: newClock(), dir: t.TempDir()}
	cfg := Config{Dir: env.dir, Secret: testSecret, Loader: env.daemon, Now: env.clock.Now, OS: "linux", Arch: "arm64"}
	// The receiver names every image under the host of its public URL: the test server's own.
	env.srv = httptest.NewUnstartedServer(nil)
	cfg.PublicURL = "http://" + env.srv.Listener.Addr().String()
	for _, o := range opts {
		o(&cfg)
	}
	rc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	env.rc = rc
	env.srv.Config.Handler = rc
	env.srv.Start()
	t.Cleanup(env.srv.Close)
	return env
}

// client talks to the receiver as docker would.
type client struct {
	t    *testing.T
	base string
	cred string // the Basic password
	host string // overrides the Host header when set
}

func (e *testEnv) client(t *testing.T) *client {
	return &client{t: t, base: e.srv.URL, cred: pushToken}
}

func (c *client) with(cred, host string) *client {
	cp := *c
	cp.cred, cp.host = cred, host
	return &cp
}

// reply is a response read to its end: the body is closed before the test sees it.
type reply struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

func (c *client) do(method, path string, body []byte, headers ...string) *reply {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.base+path, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if c.cred != "" {
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("user:"+c.cred)))
	}
	if c.host != "" {
		req.Host = c.host
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return &reply{StatusCode: resp.StatusCode, Header: resp.Header, Body: data}
}

// expect fails unless resp has the wanted status, and returns the body.
func expect(t *testing.T, resp *reply, status int) string {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d: %s", resp.StatusCode, status, resp.Body)
	}
	return string(resp.Body)
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// pushBlobChunked uploads data with one POST, one PATCH per chunk and a final PUT.
func (c *client) pushBlobChunked(name string, data []byte, chunks int) {
	c.t.Helper()
	resp := c.do("POST", "/v2/"+name+"/blobs/uploads/", nil)
	loc := resp.Header.Get("Location")
	expect(c.t, resp, 202)
	size := (len(data) + chunks - 1) / max(chunks, 1)
	for off := 0; off < len(data); off += size {
		end := min(off+size, len(data))
		resp = c.do("PATCH", loc, data[off:end])
		loc = resp.Header.Get("Location")
		if got, want := resp.Header.Get("Range"), fmt.Sprintf("0-%d", end-1); got != want {
			c.t.Fatalf("Range = %q, want %q", got, want)
		}
		expect(c.t, resp, 202)
	}
	resp = c.do("PUT", loc+"?digest="+sum(data), nil)
	if got := resp.Header.Get("Docker-Content-Digest"); got != sum(data) {
		c.t.Fatalf("Docker-Content-Digest = %q", got)
	}
	expect(c.t, resp, 201)
}

// pushBlob uploads data with a single POST ?digest=.
func (c *client) pushBlob(name string, data []byte) {
	c.t.Helper()
	expect(c.t, c.do("POST", "/v2/"+name+"/blobs/uploads/?digest="+sum(data), data), 201)
}

func (c *client) putManifest(name, ref, mediaType string, body []byte) *reply {
	c.t.Helper()
	return c.do("PUT", "/v2/"+name+"/manifests/"+ref, body, "Content-Type", mediaType)
}

// image is a manifest with its config and layers.
type image struct {
	manifest  []byte
	mediaType string
	config    []byte
	layers    [][]byte
}

func (i image) digest() string { return sum(i.manifest) }

func (i image) blobs() [][]byte { return append([][]byte{i.config}, i.layers...) }

func (i image) push(c *client, name string) {
	c.t.Helper()
	for n, b := range i.blobs() {
		if n%2 == 0 {
			c.pushBlob(name, b)
		} else {
			c.pushBlobChunked(name, b, 3)
		}
	}
}

func buildImage(mediaType string, layers ...string) image {
	cfgType, layerType := "application/vnd.oci.image.config.v1+json", "application/vnd.oci.image.layer.v1.tar+gzip"
	if mediaType == mediaDockerManifest {
		cfgType, layerType = "application/vnd.docker.container.image.v1+json", "application/vnd.docker.image.rootfs.diff.tar.gzip"
	}
	img := image{mediaType: mediaType, config: []byte(`{"architecture":"arm64","os":"linux","layers":` + fmt.Sprint(len(layers)) + `,"id":"` + strings.Join(layers, "") + `"}`)}
	desc := func(typ string, b []byte) descriptor {
		return descriptor{MediaType: typ, Digest: sum(b), Size: int64(len(b))}
	}
	doc := manifestDoc{SchemaVersion: 2, MediaType: mediaType, Config: &descriptor{}}
	*doc.Config = desc(cfgType, img.config)
	for _, l := range layers {
		b := []byte("layer:" + l + strings.Repeat("-", 4096))
		img.layers = append(img.layers, b)
		doc.Layers = append(doc.Layers, desc(layerType, b))
	}
	img.manifest, _ = json.Marshal(doc)
	return img
}

func buildIndex(mediaType string, children ...descriptor) ([]byte, string) {
	b, _ := json.Marshal(manifestDoc{SchemaVersion: 2, MediaType: mediaType, Manifests: append([]descriptor{}, children...)})
	return b, mediaType
}

func childOf(i image, os, arch string) descriptor {
	d := descriptor{MediaType: i.mediaType, Digest: i.digest(), Size: int64(len(i.manifest))}
	if os != "" {
		d.Platform = &platform{OS: os, Architecture: arch}
	}
	return d
}

// wantArchive fails unless the archive has exactly the OCI layout files, the
// docker-save listing of host, and the given blobs (and the manifests among them).
func wantArchive(t *testing.T, got map[string][]byte, ref, tag, topMedia string, top []byte, host image, blobs ...[]byte) {
	t.Helper()
	want := map[string][]byte{}
	for _, b := range blobs {
		want["blobs/sha256/"+strings.TrimPrefix(sum(b), "sha256:")] = b
	}
	for name := range got {
		if name == "oci-layout" || name == "index.json" || name == "manifest.json" {
			continue
		}
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected archive entry %s", name)
		}
	}
	for name, b := range want {
		if !bytes.Equal(got[name], b) {
			t.Errorf("archive entry %s differs or is missing", name)
		}
	}
	if string(got["oci-layout"]) != `{"imageLayoutVersion":"1.0.0"}` {
		t.Errorf("oci-layout = %s", got["oci-layout"])
	}

	var index struct {
		Manifests []descriptor `json:"manifests"`
	}
	if err := json.Unmarshal(got["index.json"], &index); err != nil || len(index.Manifests) != 1 {
		t.Fatalf("index.json = %s (%v)", got["index.json"], err)
	}
	m := index.Manifests[0]
	if m.Digest != sum(top) || m.MediaType != topMedia || m.Size != int64(len(top)) {
		t.Errorf("index.json descriptor = %+v", m)
	}
	if m.Annotations["io.containerd.image.name"] != ref || m.Annotations["org.opencontainers.image.ref.name"] != tag {
		t.Errorf("index.json annotations = %v", m.Annotations)
	}

	var listing []struct {
		Config   string
		RepoTags []string
		Layers   []string
	}
	if err := json.Unmarshal(got["manifest.json"], &listing); err != nil || len(listing) != 1 {
		t.Fatalf("manifest.json = %s (%v)", got["manifest.json"], err)
	}
	var hostDoc manifestDoc
	_ = json.Unmarshal(host.manifest, &hostDoc)
	wantLayers := make([]string, len(hostDoc.Layers))
	for i, l := range hostDoc.Layers {
		wantLayers[i] = "blobs/sha256/" + strings.TrimPrefix(l.Digest, "sha256:")
	}
	if listing[0].Config != "blobs/sha256/"+strings.TrimPrefix(hostDoc.Config.Digest, "sha256:") ||
		len(listing[0].RepoTags) != 1 || listing[0].RepoTags[0] != ref ||
		strings.Join(listing[0].Layers, ",") != strings.Join(wantLayers, ",") {
		t.Errorf("manifest.json = %s", got["manifest.json"])
	}
}
