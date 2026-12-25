package receiver

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/telemetry"
)

// apiError is a failure that is answered to the client as an OCI error body.
type apiError struct {
	status int
	code   string
	msg    string
}

func (e *apiError) Error() string { return e.code + ": " + e.msg }

// loadFailed is a failure the Docker daemon reported inside a 200 answer.
type loadFailed struct{ msg string }

func (e *loadFailed) Error() string { return e.msg }

func writeLoadError(w http.ResponseWriter, err error) {
	var api *apiError
	var failed *loadFailed
	switch {
	case errors.As(err, &api):
		writeError(w, api.status, api.code, api.msg)
	case errors.As(err, &failed):
		writeError(w, http.StatusBadRequest, "MANIFEST_INVALID", failed.msg)
	case errors.Is(err, docker.ErrDaemonUnreachable):
		writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "the Docker daemon is unreachable: "+err.Error())
	default:
		slog.Error("receiver: image load failed", "err", err)
		writeError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
	}
}

// tarFile is one entry of the archive: bytes held in memory, or a blob streamed
// from its open file.
type tarFile struct {
	name string
	data []byte
	f    *os.File
	size int64
}

// loadPlan is what one tagged push puts into the archive.
type loadPlan struct {
	ref     string // <host>/<path>:<tag>
	index   []byte // index.json
	listing []byte // manifest.json of the classic image store
	blobs   []digest
}

func blobName(d digest) string { return "blobs/sha256/" + d.hex() }

// Sweep applies the cache rules outside a load, for the daily sweep: a blob or an
// unfinished upload is collected even when no push follows. It waits for a running load.
func (rc *Receiver) Sweep() {
	rc.loadMu.Lock()
	defer rc.loadMu.Unlock()
	rc.store.gc()
}

// load puts the tagged image into Docker. One load runs at a time; the cache rules
// run after it. The archive is an OCI layout (the containerd image store reads it)
// with the docker-save manifest.json next to it (the classic overlay2 store reads
// that). Layers are streamed from disk, never held in memory.
func (rc *Receiver) load(ctx context.Context, repository, tag string, top digest, topMedia string, body []byte, doc *manifestDoc) (err error) {
	rc.loadMu.Lock()
	defer rc.loadMu.Unlock()
	defer rc.store.gc()

	start := time.Now()
	ctx, span := telemetry.StartSpan(ctx, "load image")
	defer func() {
		telemetry.EndSpan(span, err)
		result := "ok"
		if err != nil {
			result = "error"
		}
		telemetry.RecordImageLoad(ctx, result, time.Since(start))
	}()
	pl, err := rc.plan(repository, tag, top, topMedia, body, doc)
	if err != nil {
		return err
	}

	files := []tarFile{
		{name: "oci-layout", data: []byte(`{"imageLayoutVersion":"1.0.0"}`)},
		{name: "index.json", data: pl.index},
	}
	if pl.listing != nil {
		files = append(files, tarFile{name: "manifest.json", data: pl.listing})
	}
	for _, d := range pl.blobs {
		f, err := rc.store.open(d)
		if errors.Is(err, fs.ErrNotExist) {
			return &apiError{http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN", "blob " + string(d) + " is no longer stored"}
		}
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		rc.store.touch(d)
		files = append(files, tarFile{name: blobName(d), f: f, size: st.Size()})
	}

	previous := rc.imageID(ctx, pl.ref)
	if err := rc.stream(ctx, files); err != nil {
		return err
	}
	slog.Info("image loaded", "ref", pl.ref, "blobs", len(pl.blobs), "ms", time.Since(start).Milliseconds())
	rc.removeSuperseded(ctx, previous)
	return nil
}

// cleanupTimeout bounds the removal of a superseded image: it holds up the push's answer.
const cleanupTimeout = 30 * time.Second

// imageID is the id of the image ref names, "" for none. Best effort.
func (rc *Receiver) imageID(ctx context.Context, ref string) string {
	// A list, not an inspect: the daemon answers 404 to an inspect of a tag it has not seen,
	// which every new tag is, and the trace records it as an error.
	images, err := rc.loader.ListImages(ctx, docker.RepoFromRef(ref))
	if err != nil {
		slog.Warn("receiver: could not read the image the tag names", "ref", ref, "err", err)
		return ""
	}
	for _, img := range images {
		if slices.Contains(img.RepoTags, ref) {
			return img.ID
		}
	}
	return ""
}

// removeSuperseded removes the image a moving tag such as :latest named before this push,
// once no container uses it and no tag names it: a deploy of it that failed left nothing else
// that would. It never fails the push.
func (rc *Receiver) removeSuperseded(ctx context.Context, id string) {
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	logFn := func(line string) { slog.Info("receiver: " + line) }
	if err := docker.RemoveSupersededImages(ctx, rc.loader, []string{id}, nil, logFn); err != nil {
		slog.Warn("receiver: could not remove the superseded image", "err", err)
	}
}

// plan picks what the daemon needs: the pushed manifest or index, and for the host's
// platform its config and layers, each blob once. A child of an index that was never
// pushed (another platform) is skipped; a config or layer of the host's platform
// that was never pushed is an error.
func (rc *Receiver) plan(repository, tag string, top digest, topMedia string, body []byte, doc *manifestDoc) (*loadPlan, error) {
	var blobs []digest
	seen := map[digest]bool{}
	add := func(ds ...digest) {
		for _, d := range ds {
			if !seen[d] {
				seen[d] = true
				blobs = append(blobs, d)
			}
		}
	}
	add(top)

	var host *imageBlobs
	if doc.isIndex() {
		for _, child := range doc.Manifests {
			cd, err := parseDigest(child.Digest)
			if err != nil || !rc.store.marked(repository, cd) {
				continue
			}
			cm, err := rc.readManifest(cd, child.MediaType)
			// A child that does not parse is skipped; one the disk does not give up is the server's fault.
			var unreadable *fs.PathError
			if errors.As(err, &unreadable) && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			if err != nil || cm.isIndex() {
				continue
			}
			ib, missing := rc.imageBlobs(repository, cm)
			isHost := child.Platform != nil && child.Platform.OS == rc.os && child.Platform.Architecture == rc.arch
			if missing != "" {
				if isHost {
					return nil, missingBlob(missing)
				}
				continue
			}
			add(cd, ib.config)
			add(ib.layers...)
			if isHost && host == nil {
				host = ib
			}
		}
		if host == nil {
			return nil, &apiError{http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN",
				fmt.Sprintf("the index has no pushed manifest for %s/%s", rc.os, rc.arch)}
		}
	} else {
		ib, missing := rc.imageBlobs(repository, doc)
		if missing != "" {
			return nil, missingBlob(missing)
		}
		add(ib.config)
		add(ib.layers...)
		host = ib
	}

	ref := repository + ":" + tag
	index, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     mediaOCIIndex,
		"manifests": []descriptor{{
			MediaType: topMedia,
			Digest:    string(top),
			Size:      int64(len(body)),
			Annotations: map[string]string{
				"io.containerd.image.name":          ref,
				"org.opencontainers.image.ref.name": tag,
			},
		}},
	})
	if err != nil {
		return nil, err
	}
	layers := make([]string, len(host.layers))
	for i, l := range host.layers {
		layers[i] = blobName(l)
	}
	listing, err := json.Marshal([]map[string]any{{
		"Config":   blobName(host.config),
		"RepoTags": []string{ref},
		"Layers":   layers,
	}})
	if err != nil {
		return nil, err
	}
	return &loadPlan{ref: ref, index: index, listing: listing, blobs: blobs}, nil
}

func missingBlob(d string) *apiError {
	return &apiError{http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN", "blob " + d + " was never pushed to this repository"}
}

// imageBlobs is the config and the layers of one image manifest, in order.
type imageBlobs struct {
	config digest
	layers []digest
}

// imageBlobs returns the blobs of m, or the first one this repository never pushed.
func (rc *Receiver) imageBlobs(repository string, m *manifestDoc) (ib *imageBlobs, missing string) {
	out := &imageBlobs{}
	for i, d := range append([]descriptor{*m.Config}, m.Layers...) {
		bd, err := parseDigest(d.Digest)
		if err != nil {
			return nil, d.Digest
		}
		if !rc.store.marked(repository, bd) {
			return nil, d.Digest
		}
		if i == 0 {
			out.config = bd
			continue
		}
		out.layers = append(out.layers, bd)
	}
	return out, ""
}

func (rc *Receiver) readManifest(d digest, mediaType string) (*manifestDoc, error) {
	b, err := rc.store.read(d, maxManifestBytes)
	if err != nil {
		return nil, err
	}
	doc, _, err := parseManifest(b, mediaType)
	return doc, err
}

// stream sends the archive to the daemon and reads its answer to the end, because
// Docker reports a failed load inside a 200.
func (rc *Receiver) stream(ctx context.Context, files []tarFile) error {
	pr, pw := io.Pipe()
	written := make(chan error, 1)
	go func() {
		err := writeTar(pw, files)
		pw.CloseWithError(err)
		written <- err
	}()

	resp, err := rc.loader.LoadImage(ctx, pr)
	if err != nil {
		pr.CloseWithError(err)
		// The writer stops on the pipe error, which is err again; anything else is news.
		if werr := <-written; werr != nil && !errors.Is(werr, err) {
			err = errors.Join(err, werr)
		}
		return err
	}
	answer := readLoadStream(resp)
	resp.Close()
	_ = pr.Close() // the daemon is done with the archive: stop a writer still sending
	werr := <-written

	if answer != nil {
		return answer
	}
	if werr != nil && !errors.Is(werr, io.ErrClosedPipe) {
		return werr
	}
	return nil
}

func writeTar(w io.Writer, files []tarFile) error {
	tw := tar.NewWriter(w)
	for _, f := range files {
		size := int64(len(f.data))
		if f.f != nil {
			size = f.size
		}
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: f.name, Mode: 0o644, Size: size, ModTime: time.Unix(0, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		var err error
		if f.f != nil {
			_, err = io.CopyN(tw, f.f, size)
		} else {
			_, err = tw.Write(f.data)
		}
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// readLoadStream reads the daemon's NDJSON answer to the end and returns the first
// failure it reports.
func readLoadStream(r io.Reader) error {
	dec := json.NewDecoder(r)
	var failure error
	for {
		var msg struct {
			Error       string `json:"error"`
			ErrorDetail *struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		err := dec.Decode(&msg)
		if errors.Is(err, io.EOF) {
			return failure
		}
		if err != nil {
			if failure != nil {
				return failure
			}
			return fmt.Errorf("read the daemon's answer: %w", err)
		}
		if failure != nil {
			continue
		}
		switch {
		case msg.ErrorDetail != nil && msg.ErrorDetail.Message != "":
			failure = &loadFailed{msg.ErrorDetail.Message}
		case msg.Error != "":
			failure = &loadFailed{msg.Error}
		}
	}
}
