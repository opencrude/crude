package worktree

import (
	"bytes"
	"maps"
	"sync"
	"time"
)

// evidenceCache keeps the decoded, verified files of an execution for a short
// time. A review, a discard review and a cleanup of the same execution follow
// each other within seconds; each decoded the whole saved baseline again and
// hashed every file, which took seconds on a large project.
//
// The cache saves only decoding, never verification: a caller checks that the
// evidence on disk still has its digest before it uses a cached copy, so
// missing or changed evidence fails as it does without the cache. The cache
// holds private copies and returns new ones, so no caller can change what it
// holds. Entries go when unused for idleEvidence, when their execution is
// removed and when the byte limit is reached, so the core never keeps a
// project's copy for good.
type evidenceCache struct {
	mu      sync.Mutex
	limit   int64
	bytes   int64
	entries map[string]*cachedEvidence
}

type cachedEvidence struct {
	files     map[string]File
	revisions map[string]uint64
	size      int64
	used      time.Time
	timer     *time.Timer
}

// idleEvidence is how long an unused entry stays.
const idleEvidence = 2 * time.Minute

func newEvidenceCache(limit int64) *evidenceCache {
	return &evidenceCache{limit: limit, entries: map[string]*cachedEvidence{}}
}

// cloneFiles copies files and their data.
func cloneFiles(files map[string]File) map[string]File {
	if files == nil {
		return nil
	}
	out := make(map[string]File, len(files))
	for p, f := range files {
		f.Data = bytes.Clone(f.Data)
		out[p] = f
	}
	return out
}

// get returns copies of the files and revisions cached under digest.
func (c *evidenceCache) get(digest string) (map[string]File, map[string]uint64, bool) {
	if c == nil || digest == "" {
		return nil, nil, false
	}
	c.mu.Lock()
	e := c.entries[digest]
	if e != nil {
		e.used = time.Now()
		e.timer.Reset(idleEvidence)
	}
	c.mu.Unlock()
	if e == nil {
		return nil, nil, false
	}
	// Entries are never changed after put, so copying outside the lock is safe.
	return cloneFiles(e.files), maps.Clone(e.revisions), true
}

// put keeps copies of files and revisions under digest. size is the size of
// the evidence on disk.
func (c *evidenceCache) put(digest string, files map[string]File, revisions map[string]uint64, size int64) {
	if c == nil || digest == "" || size > c.limit {
		return
	}
	e := &cachedEvidence{files: cloneFiles(files), revisions: maps.Clone(revisions), size: size}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.entries[digest]; old != nil {
		old.used = time.Now()
		old.timer.Reset(idleEvidence)
		return
	}
	for c.bytes+size > c.limit && len(c.entries) > 0 {
		var oldest string
		for d, x := range c.entries {
			if oldest == "" || x.used.Before(c.entries[oldest].used) {
				oldest = d
			}
		}
		c.dropLocked(oldest)
	}
	e.used = time.Now()
	e.timer = time.AfterFunc(idleEvidence, func() { c.expire(digest, e) })
	c.entries[digest] = e
	c.bytes += size
}

// expire drops e when its timer fires, unless it was used since or replaced.
// A get that resets the timer while this callback waits for the lock keeps
// the entry.
func (c *evidenceCache) expire(digest string, e *cachedEvidence) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[digest] != e || time.Since(e.used) < idleEvidence {
		return
	}
	c.dropLocked(digest)
}

func (c *evidenceCache) drop(digest string) {
	if c == nil || digest == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked(digest)
}

func (c *evidenceCache) dropLocked(digest string) {
	e := c.entries[digest]
	if e == nil {
		return
	}
	e.timer.Stop()
	delete(c.entries, digest)
	c.bytes -= e.size
}
