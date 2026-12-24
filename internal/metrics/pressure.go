package metrics

import (
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"
)

// The runtime sampler owns this watermark. These are capture triggers, not
// resource limits. A normal sample does no profiling, logging or allocation.
type pressureWatch struct {
	goroutines, live uint64
	last             time.Time
}

func (w *pressureWatch) observe(now time.Time, goroutines, heap, live, mapped uint64) {
	const firstGoroutines, firstLive = 512, 512 << 20
	if goroutines < firstGoroutines && live < firstLive {
		if !w.last.IsZero() && now.Sub(w.last) >= time.Minute {
			*w = pressureWatch{}
		}
		return
	}
	if goroutines < max(firstGoroutines, 2*w.goroutines) && live < max(firstLive, 2*w.live) {
		return
	}
	w.goroutines, w.live, w.last = max(w.goroutines, goroutines), max(w.live, live), now
	// Log the rise first, even if a process dies before profile collection.
	slog.Warn("runtime_pressure", "role", processName(), "pid", os.Getpid(), "goroutines", goroutines, "heap_bytes", heap, "last_gc_live_bytes", live, "go_mapped_bytes", mapped)
	count, stack := commonStack()
	bytes, allocation := largestAllocation()
	slog.Warn("runtime_pressure_stacks", "pid", os.Getpid(), "same_stack", count, "goroutine_stack", stack, "sampled_in_use_bytes", bytes, "allocation_stack", allocation)
}

// Bound scratch space during the very incident being diagnosed. Neither
// collector forces GC or saves goroutine arguments or document contents.
const profileBudget = 4 << 20

func commonStack() (int, string) {
	n := runtime.NumGoroutine() + 32
	if n > profileBudget/(32*8) {
		return 0, "too many goroutines to sample"
	}
	records := make([]runtime.StackRecord, n)
	n, ok := runtime.GoroutineProfile(records)
	if !ok {
		return 0, "goroutine count changed during sampling"
	}
	// Group records in place. A map with one key per distinct stack can
	// use more memory than the whole profile during a runaway.
	records = records[:n]
	slices.SortFunc(records, func(a, b runtime.StackRecord) int {
		return slices.Compare(a.Stack(), b.Stack())
	})
	var best runtime.StackRecord
	start, most := 0, 0
	for i := range records {
		if records[i] != records[start] {
			start = i
		}
		if count := i - start + 1; count > most {
			most, best = count, records[i]
		}
	}
	return most, strings.Join(formatUIStack(best.Stack()), " <- ")
}

func largestAllocation() (int64, string) {
	n, _ := runtime.MemProfile(nil, false)
	if n+32 > profileBudget/(32*8+32) {
		return 0, "too many allocation sites to sample"
	}
	records := make([]runtime.MemProfileRecord, n+32)
	n, ok := runtime.MemProfile(records, false)
	if !ok {
		return 0, "allocation sites changed during sampling"
	}
	var best runtime.MemProfileRecord
	for i := range records[:n] {
		if records[i].InUseBytes() > best.InUseBytes() {
			best = records[i]
		}
	}
	if best.InUseBytes() == 0 {
		return 0, "no live heap samples"
	}
	return best.InUseBytes(), strings.Join(formatUIStack(best.Stack()), " <- ")
}
