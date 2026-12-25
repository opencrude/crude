package imagepreview

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/logger"
)

func TestCacheDrawPanicLogsStackWithoutContent(t *testing.T) {
	log, err := logger.OpenProcessLog(filepath.Join(t.TempDir(), "render.log"))
	if err != nil {
		t.Fatal(err)
	}
	logger.SetProcessLog(log)
	defer logger.SetProcessLog(nil)
	cache := NewCache[int](1, nil)
	defer cache.Close()
	const secret = "private-document-content"
	_, failure := cache.Load(t.Context(), secret, func(context.Context) (int, error) {
		panic(secret)
	})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log.Path())
	if err != nil || failure == nil || !bytes.Contains(data, []byte("cache_test.go")) ||
		bytes.Contains(data, []byte(secret)) || bytes.Contains([]byte(failure.Error()), []byte(secret)) {
		t.Fatal("expected a stack and a failure without document contents")
	}
}

func TestCacheDrawPanicDoesNotStrandReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := NewCache[int](1, nil)
		defer cache.Close()
		for i := range cacheWorkers {
			key := string(rune('a' + i))
			_, err := cache.Load(t.Context(), key, func(context.Context) (int, error) {
				panic("decode")
			})
			if _, ok, cached := cache.Lookup(key); !ok || err == nil || cached != err {
				t.Fatal("decoder failure did not reach other readers")
			}
		}
		synctest.Wait()
		cache.Start("next", func(context.Context) (int, error) { return 42, nil }, nil)
		synctest.Wait()
		if got, ok, _ := cache.Lookup("next"); !ok || got != 42 {
			t.Fatal("failed decodes stranded a later image")
		}
	})
}

func TestContentKeyIncludesTheMiddleAndMatchesText(t *testing.T) {
	data := bytes.Repeat([]byte("diagram"), 200000)
	key := ContentKey(data)
	if key != TextKey(string(data)) || len(key) != 16 {
		t.Fatal("the same bytes had different or unbounded keys")
	}
	data[len(data)/2] ^= 1
	if key == ContentKey(data) {
		t.Fatal("a middle edit with the same length retained the old key")
	}
}

func TestOversizeLoadDoesNotEvictWorkingSet(t *testing.T) {
	c := NewCache(8, func(n int) int64 { return int64(n) })
	defer c.Close()
	for _, n := range []int{1, 100} {
		if got, err := c.Load(t.Context(), string(rune(n)), func(context.Context) (int, error) { return n, nil }); err != nil || got != n {
			t.Fatal(got, err)
		}
	}
	if _, ok, _ := c.Lookup("\x01"); !ok || c.bytes > 8 {
		t.Fatal("an oversized result displaced the working set")
	}
}

func BenchmarkContentKey(b *testing.B) {
	src := bytes.Repeat([]byte("a"), 1<<20)
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		ContentKey(src)
	}
}

func TestCachePreparesEachKeyOnceAndRemembersFailures(t *testing.T) {
	cache := NewCache(1<<20, func(int) int64 { return 1 })
	defer cache.Close()
	var calls atomic.Int32
	release := make(chan struct{})
	prepare := func(context.Context) (int, error) {
		calls.Add(1)
		<-release
		return 7, nil
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if v, err := cache.Load(context.Background(), "a", prepare); v != 7 || err != nil {
				t.Errorf("Load = %d, %v", v, err)
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("four callers prepared the key %d times", calls.Load())
	}
	failed := errors.New("broken")
	if _, err := cache.Load(context.Background(), "b", func(context.Context) (int, error) { return 0, failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, ok, err := cache.Lookup("b"); !ok || !errors.Is(err, failed) {
		t.Fatal("a failure was not remembered")
	}
}

func TestCacheStartReportsOnceReadyAndCancelledWorkIsNotRemembered(t *testing.T) {
	cache := NewCache(1<<20, func(int) int64 { return 1 })
	defer cache.Close()
	done := make(chan struct{})
	cache.Start("a", func(context.Context) (int, error) { return 3, nil }, func() { close(done) })
	<-done
	if v, ok, err := cache.Lookup("a"); !ok || v != 3 || err != nil {
		t.Fatalf("Lookup = %d %t %v", v, ok, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.Load(ctx, "c", func(ctx context.Context) (int, error) { return 0, ctx.Err() }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, ok, _ := cache.Lookup("c"); ok {
		t.Fatal("a cancelled preparation was remembered")
	}
}

func TestCacheInlineAdmissionAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := NewCache(16, func(int) int64 { return 1 })
		defer cache.Close()
		var active, notices atomic.Int32
		block := func(ctx context.Context) (int, error) {
			active.Add(1)
			defer active.Add(-1)
			<-ctx.Done()
			return 0, ctx.Err()
		}
		notify := func() { notices.Add(1) }
		for i := range cacheQueued {
			cache.Start(string(rune('A'+i)), block, notify)
		}
		synctest.Wait()
		cache.StartInline("formula", func(context.Context) (int, error) { return 42, nil }, notify)
		synctest.Wait()
		if got, ok, _ := cache.Lookup("formula"); !ok || got != 42 || notices.Load() != 1 {
			t.Fatal("a full photo queue starved the inline formula")
		}
		cache.StartInline("next", block, notify)
		cache.StartInline("overflow", block, notify)
		synctest.Wait()
		if active.Load() != cacheWorkers+1 || cache.queued != cacheQueued+1 {
			t.Fatalf("preparing %d with %d queued", active.Load(), cache.queued)
		}
		cache.Close()
		synctest.Wait()
		if active.Load() != 0 || cache.queued != 0 || notices.Load() != 1 || len(cache.entries) != 0 {
			t.Fatal("close did not retire running and queued jobs without notifying the old view")
		}
	})
}

func TestCacheBlockedDeliveryOwnsWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := NewCache(1, func(int) int64 { return 1 })
		release := make(chan struct{})
		defer close(release)
		defer cache.Close()
		var prepared atomic.Int32
		for i := range 3 * cacheQueued {
			cache.Start(string(rune(i)), func(context.Context) (int, error) {
				prepared.Add(1)
				return i, nil
			}, func() { <-release })
			synctest.Wait()
		}
		if got := prepared.Load(); got != cacheWorkers {
			t.Fatalf("%d results retained behind a stopped consumer; want %d workers", got, cacheWorkers)
		}
		if _, ok, _ := cache.Lookup(string(rune(cacheWorkers - 1))); !ok {
			t.Fatal("blocked delivery hid a completed picture")
		}
	})
}

func TestCacheEvictsTheLeastRecentlyUsedOverItsLimit(t *testing.T) {
	cache := NewCache(2, func(int) int64 { return 1 })
	defer cache.Close()
	for _, key := range []string{"a", "b"} {
		_, _ = cache.Load(context.Background(), key, func(context.Context) (int, error) { return 1, nil })
	}
	_, _, _ = cache.Lookup("a") // a is now the most recent
	_, _ = cache.Load(context.Background(), "c", func(context.Context) (int, error) { return 1, nil })
	if _, ok, _ := cache.Lookup("b"); ok {
		t.Fatal("the least recently used image stayed past the limit")
	}
	if _, ok, _ := cache.Lookup("a"); !ok {
		t.Fatal("a recently used image was evicted")
	}
	cache.Close()
	if _, err := cache.Load(context.Background(), "d", func(context.Context) (int, error) { return 1, nil }); err == nil {
		t.Fatal("a closed cache prepared an image")
	}
}
