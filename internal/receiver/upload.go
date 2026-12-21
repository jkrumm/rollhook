package receiver

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jkrumm/rollhook/internal/telemetry"
)

// countedBody reads from a request body and counts the bytes for rollhook.push.bytes.
type countedBody struct {
	r io.Reader
	n int64
}

func (c *countedBody) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// countBody wraps the body of r, capped at limit bytes; the returned function adds
// what was read to the metric.
func countBody(w http.ResponseWriter, r *http.Request, limit int64) (io.Reader, func()) {
	c := &countedBody{r: http.MaxBytesReader(w, r.Body, limit)}
	return c, func() { telemetry.AddPushBytes(r.Context(), c.n) }
}

func uploadLocation(name, id string) string { return "/v2/" + name + "/blobs/uploads/" + id }

// startUpload answers POST .../blobs/uploads/. ?mount= and ?from= are ignored, so
// the client uploads the blob itself. A POST with ?digest= carries the whole blob
// and completes at once.
func (rc *Receiver) startUpload(w http.ResponseWriter, r *http.Request, repository, name string) {
	id, err := rc.store.newUpload()
	if err != nil {
		serverError(w, "create upload", err)
		return
	}
	if r.URL.Query().Has("digest") {
		rc.finishUpload(w, r, repository, name, id)
		return
	}
	w.Header().Set("Location", uploadLocation(name, id))
	w.Header().Set("Range", "0-0")
	w.Header().Set("Docker-Upload-UUID", id)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusAccepted)
}

// patchUpload appends a chunk and answers 202 with the range received so far.
func (rc *Receiver) patchUpload(w http.ResponseWriter, r *http.Request, name, id string) {
	if cr := r.Header.Get("Content-Range"); cr != "" {
		size, err := rc.store.uploadSize(id)
		if err != nil {
			uploadError(w, err)
			return
		}
		var start, end int64
		if _, err := fmt.Sscanf(cr, "%d-%d", &start, &end); err != nil || start != size {
			writeError(w, http.StatusRequestedRangeNotSatisfiable, "BLOB_UPLOAD_INVALID", "the chunk does not continue the upload")
			return
		}
	}
	body, counted := countBody(w, r, rc.store.maxBytes)
	defer counted()
	size, err := rc.store.appendUpload(id, body)
	if err != nil {
		uploadError(w, err)
		return
	}
	last := max(size-1, 0)
	w.Header().Set("Location", uploadLocation(name, id))
	w.Header().Set("Range", fmt.Sprintf("0-%d", last))
	w.Header().Set("Docker-Upload-UUID", id)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusAccepted)
}

// finishUpload appends the body, checks the sha256 of the whole upload against
// ?digest=, moves it to the blob store and marks it as pushed by this repository.
func (rc *Receiver) finishUpload(w http.ResponseWriter, r *http.Request, repository, name, id string) {
	want, err := parseDigest(r.URL.Query().Get("digest"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "DIGEST_INVALID", err.Error())
		return
	}
	body, counted := countBody(w, r, rc.store.maxBytes)
	defer counted()
	if _, err := rc.store.appendUpload(id, body); err != nil {
		uploadError(w, err)
		return
	}
	if err := rc.store.commitUpload(id, want); err != nil {
		uploadError(w, err)
		return
	}
	if err := rc.store.mark(repository, want); err != nil {
		serverError(w, "mark blob", err)
		return
	}
	w.Header().Set("Location", "/v2/"+name+"/blobs/"+string(want))
	w.Header().Set("Docker-Content-Digest", string(want))
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}

// headBlob answers 200 only for a blob this repository pushed, so one repository
// never learns what another pushed and the client uploads what is not its own.
func (rc *Receiver) headBlob(w http.ResponseWriter, repository, ref string) {
	d, err := parseDigest(ref)
	if err != nil {
		writeError(w, http.StatusBadRequest, "DIGEST_INVALID", err.Error())
		return
	}
	size, ok := rc.store.size(d)
	if !ok || !rc.store.marked(repository, d) {
		writeError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to this repository")
		return
	}
	rc.store.touch(d)
	w.Header().Set("Content-Length", fmt.Sprint(size))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Docker-Content-Digest", string(d))
	w.WriteHeader(http.StatusOK)
}

func uploadError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "the request body is larger than the cache cap")
	case errors.Is(err, errUploadUnknown):
		writeError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload unknown")
	case errors.Is(err, errDigestMismatch):
		writeError(w, http.StatusBadRequest, "DIGEST_INVALID", "the digest does not match the uploaded content")
	default:
		serverError(w, "upload", err)
	}
}

func serverError(w http.ResponseWriter, what string, err error) {
	slog.Error("receiver: "+what+" failed", "err", err)
	writeError(w, http.StatusInternalServerError, "UNKNOWN", strings.TrimSpace(what+" failed"))
}
