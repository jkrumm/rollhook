package receiver

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/jkrumm/rollhook/internal/telemetry"
)

const maxManifestBytes = 4 << 20

const (
	mediaOCIManifest    = "application/vnd.oci.image.manifest.v1+json"
	mediaOCIIndex       = "application/vnd.oci.image.index.v1+json"
	mediaDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	mediaDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
)

type platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
}

type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Platform    *platform         `json:"platform,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// manifestDoc is an image manifest (Config and Layers) or an index (Manifests).
type manifestDoc struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        *descriptor  `json:"config"`
	Layers        []descriptor `json:"layers"`
	Manifests     []descriptor `json:"manifests"`
}

func (m *manifestDoc) isIndex() bool { return m.Manifests != nil }

var errUnsupportedManifest = errors.New("unsupported manifest: only OCI and Docker schema 2 images and indexes are accepted")

// parseManifest reads a manifest or index and checks that every digest it names is
// well formed, so no later step meets an unvalidated digest. mediaType is the
// Content-Type of the push; the document's own mediaType is the fallback.
func parseManifest(body []byte, mediaType string) (*manifestDoc, string, error) {
	var doc manifestDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, "", errors.New("manifest is not valid JSON")
	}
	if mediaType == "" {
		mediaType = doc.MediaType
	}
	if mediaType == "" { // an OCI document may leave its mediaType out
		switch {
		case doc.Config != nil:
			mediaType = mediaOCIManifest
		case doc.Manifests != nil:
			mediaType = mediaOCIIndex
		}
	}
	switch mediaType {
	case mediaOCIManifest, mediaDockerManifest:
		if doc.Config == nil || doc.isIndex() {
			return nil, "", errors.New("manifest has no config")
		}
	case mediaOCIIndex, mediaDockerList:
		if doc.Manifests == nil || doc.Config != nil {
			return nil, "", errors.New("index has no manifests")
		}
	default:
		return nil, "", errUnsupportedManifest
	}
	if doc.SchemaVersion != 2 {
		return nil, "", errUnsupportedManifest
	}
	for _, d := range doc.digests() {
		if _, err := parseDigest(d); err != nil {
			return nil, "", err
		}
	}
	return &doc, mediaType, nil
}

func (m *manifestDoc) digests() []string {
	var out []string
	if m.Config != nil {
		out = append(out, m.Config.Digest)
	}
	for _, l := range m.Layers {
		out = append(out, l.Digest)
	}
	for _, c := range m.Manifests {
		out = append(out, c.Digest)
	}
	return out
}

// putManifest stores a manifest. By digest it only checks and stores; by tag it
// also loads the image into Docker and answers 201 only once the load succeeded,
// so a finished docker push means the image is in Docker.
func (rc *Receiver) putManifest(w http.ResponseWriter, r *http.Request, repository, name, ref string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxManifestBytes+1))
	if err != nil {
		serverError(w, "read manifest", err)
		return
	}
	if len(body) > maxManifestBytes {
		writeError(w, http.StatusBadRequest, "MANIFEST_INVALID", "manifest is too large")
		return
	}
	sum := digestOf(body)

	isTag := !strings.HasPrefix(ref, "sha256:")
	if isTag {
		if !validTag(ref) {
			writeError(w, http.StatusBadRequest, "TAG_INVALID", "invalid tag")
			return
		}
	} else {
		want, err := parseDigest(ref)
		if err != nil || want != sum {
			writeError(w, http.StatusBadRequest, "DIGEST_INVALID", "the digest does not match the manifest")
			return
		}
	}

	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	doc, mediaType, err := parseManifest(body, contentType)
	if err != nil {
		writeError(w, http.StatusBadRequest, "MANIFEST_INVALID", err.Error())
		return
	}
	if err := rc.store.putBytes(sum, body); err != nil {
		serverError(w, "store manifest", err)
		return
	}
	if err := rc.store.mark(repository, sum); err != nil {
		serverError(w, "mark manifest", err)
		return
	}

	if isTag {
		telemetry.NameSpan(r.Context(), "push "+name+":"+ref)
		if err := rc.load(r.Context(), repository, ref, sum, mediaType, body, doc); err != nil {
			writeLoadError(w, err)
			return
		}
	}
	w.Header().Set("Location", "/v2/"+name+"/manifests/"+string(sum))
	w.Header().Set("Docker-Content-Digest", string(sum))
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}
