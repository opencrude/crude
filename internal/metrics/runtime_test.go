package metrics

import (
	"runtime"
	"testing"
	"time"
)

// The CPU reading must follow the operating system. The CPU classes of the Go
// runtime change only when a garbage collection ends. A process that collects
// once a minute then shows the work of the whole minute as one second, and the
// dashboard stays red until the next collection.
func TestCPUReadingDoesNotDependOnGarbageCollection(t *testing.T) {
	Start("test")
	sampler := newCPUContextSampler()
	runtime.GC()
	time.Sleep(1200 * time.Millisecond)
	reading := func() int64 {
		for _, gauge := range Take(Query{}).Gauges {
			if gauge.Meta.Name == "runtime.cpu" {
				return gauge.Current
			}
		}
		return 0
	}
	sampler.read()
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); {
		for busy := time.Now().Add(50 * time.Millisecond); time.Now().Before(busy); {
		}
		time.Sleep(50 * time.Millisecond)
	}
	runtime.GC()
	var highest int64
	for range 15 {
		time.Sleep(100 * time.Millisecond)
		highest = max(highest, reading())
	}
	used, _ := sampler.read()
	if used < 0 {
		t.Skip("this system does not report the time of a process")
	}
	t.Logf("the process used %.0f%% of one core; the reading went up to %d%%", used, highest)
	if highest > 150 {
		t.Fatal("the reading joins the work of several seconds")
	}
}
