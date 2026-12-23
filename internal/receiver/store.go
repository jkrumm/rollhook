package receiver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Cache rules. They are constants on purpose: the receiver is a cache of what was
// pushed, and nothing about it is configured.
const (
	cacheMaxAge   = 7 * 24 * time.Hour // a blob untouched this long is deleted
	cacheMaxBytes = 2 << 30            // above this the least recently used blobs go
	cacheProtect  = time.Hour          // a blob touched this recently is never deleted for size
	uploadMaxAge  = 24 * time.Hour     // an unfinished upload older than this is deleted
)

var (
	errDigestMismatch = errors.New("digest does not match the content")
	errUploadUnknown  = errors.New("upload unknown")
	uploadIDPattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// digest is a validated "sha256:<64 lower-case hex>" string. Only parseDigest and
// digestOf make one, so a digest from the wire never reaches a file path unchecked.
type digest string

func parseDigest(s string) (digest, error) {
	h, ok := strings.CutPrefix(s, "sha256:")
	if !ok || len(h) != 64 {
		return "", fmt.Errorf("invalid digest %q", s)
	}
	for _, c := range h {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", fmt.Errorf("invalid digest %q", s)
		}
	}
	return digest(s), nil
}

func digestOf(b []byte) digest {
	sum := sha256.Sum256(b)
	return digest("sha256:" + hex.EncodeToString(sum[:]))
}

func (d digest) hex() string { return strings.TrimPrefix(string(d), "sha256:") }

// store keeps pushed content on disk under dir:
//
//	blobs/sha256/<hex>     layers, configs and manifests, keyed by digest
//	uploads/<id>           unfinished uploads and temporary files
//	marks/<sha256(repo)>/<hex>   "this repository pushed this blob"
//
// A blob's mtime is its last use; the cache rules read it.
type store struct {
	dir      string
	now      func() time.Time
	maxBytes int64
	locks    keyedLock
}

func newStore(dir string, now func() time.Time) (*store, error) {
	for _, sub := range []string{"blobs/sha256", "uploads", "marks"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	return &store{dir: dir, now: now, maxBytes: cacheMaxBytes}, nil
}

func (s *store) blobPath(d digest) string { return filepath.Join(s.dir, "blobs", "sha256", d.hex()) }

func (s *store) markPath(repo string, d digest) string {
	sum := sha256.Sum256([]byte(repo))
	return filepath.Join(s.dir, "marks", hex.EncodeToString(sum[:]), d.hex())
}

func (s *store) uploadPath(id string) (string, error) {
	if !uploadIDPattern.MatchString(id) {
		return "", errUploadUnknown
	}
	return filepath.Join(s.dir, "uploads", id), nil
}

// newUpload creates an empty upload file under an unguessable unique id.
func (s *store) newUpload() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw[:])
	f, err := os.OpenFile(filepath.Join(s.dir, "uploads", id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	return id, f.Close()
}

// appendUpload appends body to upload id and returns its new size.
func (s *store) appendUpload(id string, body io.Reader) (int64, error) {
	path, err := s.uploadPath(id)
	if err != nil {
		return 0, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, errUploadUnknown
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if _, err := io.Copy(f, body); err != nil {
		return 0, err
	}
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

func (s *store) uploadSize(id string) (int64, error) {
	path, err := s.uploadPath(id)
	if err != nil {
		return 0, err
	}
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, errUploadUnknown
	}
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// commitUpload checks that upload id hashes to want and moves it to the blob store
// atomically. A mismatching upload is deleted.
func (s *store) commitUpload(id string, want digest) error {
	path, err := s.uploadPath(id)
	if err != nil {
		return err
	}
	unlock := s.locks.lock(want)
	defer unlock()

	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errUploadUnknown
	}
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return err
	}
	if digest("sha256:"+hex.EncodeToString(h.Sum(nil))) != want {
		os.Remove(path)
		return errDigestMismatch
	}
	return s.install(path, want)
}

// putBytes stores b as the blob want, which must be its digest.
func (s *store) putBytes(want digest, b []byte) error {
	if digestOf(b) != want {
		return errDigestMismatch
	}
	tmp, err := os.CreateTemp(filepath.Join(s.dir, "uploads"), "tmp-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	unlock := s.locks.lock(want)
	defer unlock()
	return s.install(tmp.Name(), want)
}

// install renames a verified file to its blob path and stamps its use. The caller
// holds the digest's lock.
func (s *store) install(path string, d digest) error {
	if err := os.Chmod(path, 0o644); err != nil {
		return err
	}
	if err := os.Rename(path, s.blobPath(d)); err != nil {
		return err
	}
	return s.touchLocked(d)
}

// size returns the size of blob d, or false when it is not stored.
func (s *store) size(d digest) (int64, bool) {
	st, err := os.Stat(s.blobPath(d))
	if err != nil {
		return 0, false
	}
	return st.Size(), true
}

func (s *store) open(d digest) (*os.File, error) { return os.Open(s.blobPath(d)) }

func (s *store) read(d digest, limit int64) ([]byte, error) {
	f, err := s.open(d)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("blob %s is larger than %d bytes", d, limit)
	}
	return b, nil
}

func (s *store) touch(d digest) {
	unlock := s.locks.lock(d)
	defer unlock()
	_ = s.touchLocked(d)
}

func (s *store) touchLocked(d digest) error {
	now := s.now()
	return os.Chtimes(s.blobPath(d), now, now)
}

// mark records that repo pushed d. It holds the digest's lock, as does the sweep
// that deletes the mark of a missing blob, and it makes the directory again when the
// sweep removed it as empty between the two calls.
func (s *store) mark(repo string, d digest) error {
	unlock := s.locks.lock(d)
	defer unlock()
	path := s.markPath(repo, d)
	var err error
	for range 2 {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err = os.WriteFile(path, nil, 0o644); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return err
}

// marked reports whether repo pushed d and the blob is still stored.
func (s *store) marked(repo string, d digest) bool {
	if _, err := os.Stat(s.markPath(repo, d)); err != nil {
		return false
	}
	_, ok := s.size(d)
	return ok
}

type cachedBlob struct {
	d     digest
	size  int64
	mtime time.Time
}

// gc applies the cache rules: upload files older than uploadMaxAge go; blobs untouched
// for cacheMaxAge go; then the least recently used blobs go while blobs and unfinished
// uploads together exceed the size cap, never one touched within cacheProtect; marks of
// deleted blobs go.
func (s *store) gc() {
	now := s.now()
	total := s.sweepUploads(now)
	entries, err := os.ReadDir(filepath.Join(s.dir, "blobs", "sha256"))
	if err != nil {
		slog.Warn("receiver cache: list blobs failed", "err", err)
		return
	}
	var kept []cachedBlob
	for _, e := range entries {
		d, err := parseDigest("sha256:" + e.Name())
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		b := cachedBlob{d: d, size: info.Size(), mtime: info.ModTime()}
		if now.Sub(b.mtime) > cacheMaxAge && s.remove(b, now.Add(-cacheMaxAge)) {
			continue
		}
		kept = append(kept, b)
		total += b.size
	}

	slices.SortFunc(kept, func(a, b cachedBlob) int { return a.mtime.Compare(b.mtime) })
	for _, b := range kept {
		if total <= s.maxBytes || now.Sub(b.mtime) < cacheProtect {
			break
		}
		if s.remove(b, now.Add(-cacheProtect)) {
			total -= b.size
		}
	}

	s.sweepMarks()
}

// remove deletes blob b unless it was touched after notAfter since it was listed.
func (s *store) remove(b cachedBlob, notAfter time.Time) bool {
	unlock := s.locks.lock(b.d)
	defer unlock()
	st, err := os.Stat(s.blobPath(b.d))
	if err != nil || st.ModTime().After(notAfter) {
		return false
	}
	return os.Remove(s.blobPath(b.d)) == nil
}

// sweepUploads deletes the upload files older than uploadMaxAge and returns the size of
// those that stay: they take disk like a blob does.
func (s *store) sweepUploads(now time.Time) (kept int64) {
	entries, err := os.ReadDir(filepath.Join(s.dir, "uploads"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("receiver cache: list uploads failed", "err", err)
		}
		return 0
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > uploadMaxAge {
			err := os.Remove(filepath.Join(s.dir, "uploads", e.Name()))
			if err == nil || errors.Is(err, fs.ErrNotExist) {
				continue
			}
			slog.Warn("receiver cache: remove expired upload failed", "err", err)
		}
		kept += info.Size()
	}
	return kept
}

func (s *store) sweepMarks() {
	root := filepath.Join(s.dir, "marks")
	repos, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, repo := range repos {
		dir := filepath.Join(root, repo.Name())
		marks, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		left := len(marks)
		for _, m := range marks {
			if s.removeDanglingMark(dir, m.Name()) {
				left--
			}
		}
		if left == 0 {
			os.Remove(dir)
		}
	}
}

// removeDanglingMark deletes a mark whose blob is gone. Under the digest's lock, so
// a blob uploaded again meanwhile keeps the mark that upload wrote.
func (s *store) removeDanglingMark(dir, name string) bool {
	d, err := parseDigest("sha256:" + name)
	if err != nil {
		return false
	}
	unlock := s.locks.lock(d)
	defer unlock()
	if _, err := os.Stat(s.blobPath(d)); err == nil {
		return false
	}
	return os.Remove(filepath.Join(dir, name)) == nil
}

// keyedLock is a mutex per digest, freed again when nobody holds or waits for it.
type keyedLock struct {
	mu sync.Mutex
	m  map[digest]*lockEntry
}

type lockEntry struct {
	mu   sync.Mutex
	refs int
}

func (k *keyedLock) lock(d digest) (unlock func()) {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[digest]*lockEntry{}
	}
	e := k.m[d]
	if e == nil {
		e = &lockEntry{}
		k.m[d] = e
	}
	e.refs++
	k.mu.Unlock()

	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		k.mu.Lock()
		if e.refs--; e.refs == 0 {
			delete(k.m, d)
		}
		k.mu.Unlock()
	}
}
