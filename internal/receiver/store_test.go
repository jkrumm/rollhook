package receiver

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mtime(t *testing.T, env *testEnv, d digest) time.Time {
	t.Helper()
	st, err := os.Stat(env.rc.store.blobPath(d))
	if err != nil {
		t.Fatal(err)
	}
	return st.ModTime()
}

// blobAged stores size bytes under a unique digest and dates their last use age ago.
func blobAged(t *testing.T, s *store, clock *fakeClock, label string, size int, age time.Duration) digest {
	t.Helper()
	data := []byte(label + strings.Repeat("x", size-len(label)))
	d := digestOf(data)
	if err := s.putBytes(d, data); err != nil {
		t.Fatal(err)
	}
	used := clock.Now().Add(-age)
	if err := os.Chtimes(s.blobPath(d), used, used); err != nil {
		t.Fatal(err)
	}
	return d
}

func newTestStore(t *testing.T) (*store, *fakeClock) {
	t.Helper()
	clock := newClock()
	s, err := newStore(t.TempDir(), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	return s, clock
}

func wantStored(t *testing.T, s *store, want map[digest]bool) {
	t.Helper()
	for d, w := range want {
		if _, got := s.size(d); got != w {
			t.Errorf("blob %.14s stored = %v, want %v", d, got, w)
		}
	}
}

func TestCacheDeletesBlobsUntouchedForSevenDays(t *testing.T) {
	s, clock := newTestStore(t)
	old := blobAged(t, s, clock, "old", 10, cacheMaxAge+time.Second)
	edge := blobAged(t, s, clock, "edge", 10, cacheMaxAge)
	fresh := blobAged(t, s, clock, "fresh", 10, 6*24*time.Hour)
	s.gc()
	wantStored(t, s, map[digest]bool{old: false, edge: true, fresh: true})
}

func TestCacheDeletesLeastRecentlyUsedAboveTheSizeCap(t *testing.T) {
	s, clock := newTestStore(t)
	s.maxBytes = 100
	oldest := blobAged(t, s, clock, "a", 60, 5*time.Hour)
	middle := blobAged(t, s, clock, "b", 60, 3*time.Hour)
	newest := blobAged(t, s, clock, "c", 60, 2*time.Hour)
	s.gc()
	wantStored(t, s, map[digest]bool{oldest: false, middle: false, newest: true})
}

func TestCacheStopsAtTheSizeCap(t *testing.T) {
	s, clock := newTestStore(t)
	s.maxBytes = 100
	a := blobAged(t, s, clock, "a", 60, 5*time.Hour)
	b := blobAged(t, s, clock, "b", 60, 3*time.Hour)
	s.gc()
	wantStored(t, s, map[digest]bool{a: false, b: true})
}

func TestCacheKeepsWhatWasTouchedInTheLastHour(t *testing.T) {
	s, clock := newTestStore(t)
	s.maxBytes = 10
	stale := blobAged(t, s, clock, "stale", 60, 2*time.Hour)
	recent := blobAged(t, s, clock, "recent", 60, 59*time.Minute)
	justNow := blobAged(t, s, clock, "now", 60, 0)
	s.gc()
	wantStored(t, s, map[digest]bool{stale: false, recent: true, justNow: true})
}

func TestCacheUsesTheLastUseNotTheCreationOrder(t *testing.T) {
	s, clock := newTestStore(t)
	s.maxBytes = 70
	first := blobAged(t, s, clock, "first", 60, 6*time.Hour)
	second := blobAged(t, s, clock, "second", 60, 4*time.Hour)
	s.touch(first) // used again: now the most recent
	clock.Advance(2 * time.Hour)
	s.gc()
	wantStored(t, s, map[digest]bool{first: true, second: false})
}

func TestCacheDeletesOldUploadsAtStartAndAfterALoad(t *testing.T) {
	clock := newClock()
	dir := t.TempDir()
	uploads := filepath.Join(dir, "uploads")
	if err := os.MkdirAll(uploads, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, age time.Duration) string {
		p := filepath.Join(uploads, name)
		if err := os.WriteFile(p, []byte("partial"), 0o644); err != nil {
			t.Fatal(err)
		}
		used := clock.Now().Add(-age)
		if err := os.Chtimes(p, used, used); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale, recent := write("stale", uploadMaxAge+time.Minute), write("recent", uploadMaxAge-time.Minute)

	daemon := &fakeDaemon{}
	rc, err := New(Config{Dir: dir, Secret: testSecret, PublicURL: "https://rollhook.example.com", Loader: daemon, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("an upload older than 24 h survived the start")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Errorf("a recent upload was deleted: %v", err)
	}

	clock.Advance(2 * time.Hour) // recent is now 24 h and 1 min old
	rc.store.gc()
	if _, err := os.Stat(recent); err == nil {
		t.Error("an upload older than 24 h survived gc")
	}
}

func TestCacheRunsAfterEachLoad(t *testing.T) {
	env := newEnv(t)
	c := env.client(t)
	old := buildImage(mediaOCIManifest, "old-release")
	old.push(c, "app")
	expect(t, c.putManifest("app", "v1", old.mediaType, old.manifest), 201)

	env.clock.Advance(cacheMaxAge + time.Hour)
	next := buildImage(mediaOCIManifest, "new-release")
	next.push(c, "app")
	expect(t, c.putManifest("app", "v2", next.mediaType, next.manifest), 201)

	for _, b := range append(old.blobs(), old.manifest) {
		if _, ok := env.rc.store.size(digest(sum(b))); ok {
			t.Errorf("blob %.14s of the old release survived", sum(b))
		}
	}
	for _, b := range append(next.blobs(), next.manifest) {
		if _, ok := env.rc.store.size(digest(sum(b))); !ok {
			t.Errorf("blob %.14s of the new release was deleted", sum(b))
		}
	}
	// The old release's marks went with its blobs, so the client re-uploads them.
	expect(t, c.do("HEAD", "/v2/app/blobs/"+sum(old.config), nil), 404)
	expect(t, c.do("HEAD", "/v2/app/blobs/"+sum(next.config), nil), 200)
	if marks, _ := filepath.Glob(filepath.Join(env.dir, "marks", "*", strings.TrimPrefix(sum(old.config), "sha256:"))); len(marks) != 0 {
		t.Errorf("marks of a deleted blob survived: %v", marks)
	}
}

func TestEvictedBlobDoesNotBreakARunningLoad(t *testing.T) {
	// The archive is opened before it is streamed, so a gc that deletes a layer
	// while the daemon reads cannot take it away.
	env := newEnv(t)
	c := env.client(t)
	img := buildImage(mediaOCIManifest, "inflight")
	img.push(c, "app")
	env.daemon.onLoad = func() {
		for _, b := range img.layers {
			_ = os.Remove(env.rc.store.blobPath(digest(sum(b))))
		}
	}
	expect(t, c.putManifest("app", "v1", img.mediaType, img.manifest), 201)
	if n := len(env.daemon.loaded()); n != 1 {
		t.Fatalf("daemon got %d loads", n)
	}
	if got := env.daemon.loaded()[0]["blobs/sha256/"+strings.TrimPrefix(sum(img.layers[0]), "sha256:")]; !bytes.Equal(got, img.layers[0]) {
		t.Error("the layer deleted during the load did not reach the daemon whole")
	}
}

func TestKeyedLockSerialisesOneKey(t *testing.T) {
	var k keyedLock
	var inside, worst int
	var arrived atomic.Int32
	done := make(chan struct{})
	for range 8 {
		go func() {
			arrived.Add(1)
			unlock := k.lock("sha256:a")
			inside++
			worst = max(worst, inside)
			// Hold the lock until all eight have arrived: a lock that let a second one in
			// would show two holders at once. Arriving does not need the lock, so this cannot block.
			for arrived.Load() < 8 {
				runtime.Gosched()
			}
			inside--
			unlock()
			done <- struct{}{}
		}()
	}
	for range 8 {
		<-done
	}
	if worst != 1 {
		t.Errorf("%d holders at once", worst)
	}
	if len(k.m) != 0 {
		t.Errorf("%d locks leaked", len(k.m))
	}
}

func TestCacheCountsUnfinishedUploadsInTheSize(t *testing.T) {
	s, clock := newTestStore(t)
	s.maxBytes = 100
	// The blob fits the cap alone; with the 50 bytes of an unfinished upload the cache is over it.
	blob := blobAged(t, s, clock, "a", 60, 5*time.Hour)
	id, err := s.newUpload()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.appendUpload(id, strings.NewReader(strings.Repeat("u", 50))); err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	if err := os.Chtimes(filepath.Join(s.dir, "uploads", id), now, now); err != nil {
		t.Fatal(err)
	}
	s.gc()
	wantStored(t, s, map[digest]bool{blob: false})
	if _, err := s.uploadSize(id); err != nil {
		t.Errorf("a recent upload was deleted: %v", err)
	}
}

func TestCacheDoesNotCountAnUploadItDeletes(t *testing.T) {
	s, clock := newTestStore(t)
	s.maxBytes = 100
	blob := blobAged(t, s, clock, "a", 60, 5*time.Hour)
	id, err := s.newUpload()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.appendUpload(id, strings.NewReader(strings.Repeat("u", 80))); err != nil {
		t.Fatal(err)
	}
	started := clock.Now()
	if err := os.Chtimes(filepath.Join(s.dir, "uploads", id), started, started); err != nil {
		t.Fatal(err)
	}
	clock.Advance(uploadMaxAge + time.Minute)
	s.gc()
	wantStored(t, s, map[digest]bool{blob: true})
	if _, err := s.uploadSize(id); err == nil {
		t.Error("an upload older than 24 h survived gc")
	}
}

func TestSweepAppliesTheCacheRulesWithoutALoad(t *testing.T) {
	env := newEnv(t)
	d := blobAged(t, env.rc.store, env.clock, "old", 10, cacheMaxAge+time.Second)
	env.rc.Sweep()
	wantStored(t, env.rc.store, map[digest]bool{d: false})
}
