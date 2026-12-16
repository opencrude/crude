package metrics

import (
	"bufio"
	"bytes"
	"path"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// UI stall evidence. When one UI loop iteration is still running after
// uiStallCapture, a watchdog records the UI goroutine's stack while it is
// stalled. This shows where it was sampled, not how long it spent there.
//
// Cost: BeginUIWork and EndUIWork reset and stop one reused timer. Only a
// slow iteration pays for a capture. The goroutine profile collects stacks while the
// program runs, with two brief stop-the-world pauses; runtime.Stack with all
// goroutines would stop the world for the whole dump. Captures are rate
// limited.
const (
	// Start before a 33 ms paint or 50 ms update can cross its stall limit.
	uiStallCapture  = 25 * time.Millisecond
	uiStallInterval = time.Second
	maxStallFrames  = 32
	maxFrameText    = 200
)

// UIStallEvidence is the exact-phase sample from the UI watchdog. A late
// timer can indicate process-wide pressure; it does not identify the cause.
type UIStallEvidence struct {
	Stack               []string
	WatchdogSampled     bool
	WatchdogDelayMicros int64
	StackNote           string
	pending             *stackSample
}

// A profile is taken during the measured phase. Resolving its PCs can outlive
// that phase. The event ring and watchdog exchange the result under events.mu;
// neither the UI nor a snapshot reader waits for symbol resolution.
type stackSample struct {
	slot  int
	stack []string
	note  string
}

func (s *stackSample) finish(stack []string, note string) {
	events.mu.Lock()
	defer events.mu.Unlock()
	s.stack, s.note = stack, note
	if events.pending[s.slot] == s {
		events.ring[s.slot].Stack, events.ring[s.slot].StackNote = stack, note
		events.pending[s.slot] = nil
		events.seq++
	}
}

var uiWork struct {
	mu            sync.Mutex
	timer         *time.Timer
	seq           uint64 // current iteration
	busy          bool
	evidence      UIStallEvidence
	evidencePhase uint32
	phase         atomic.Uint32
	started       time.Time
	last          time.Time
	// Functions on the UI goroutine's stack when it was bound. They identify
	// it among all goroutines; a stalled UI stack shares its loop frames.
	signature map[string]struct{}
}

// BeginUIWork marks the start of one UI loop iteration. Call it on the UI
// goroutine, then EndUIWork when the iteration has handed off its frame.
func BeginUIWork() {
	uiWork.mu.Lock()
	uiWork.seq++
	uiWork.busy, uiWork.evidence = true, UIStallEvidence{}
	uiWork.started = time.Now()
	uiWork.evidencePhase = 0
	uiWork.phase.Store(0)
	if uiWork.signature != nil {
		if uiWork.timer == nil {
			uiWork.timer = time.AfterFunc(uiStallCapture, captureUIStall)
		} else {
			uiWork.timer.Reset(uiStallCapture)
		}
	}
	uiWork.mu.Unlock()
}

// EndUIWork ends the iteration and returns any exact-phase watchdog sample.
func EndUIWork() (uint32, UIStallEvidence) {
	uiWork.mu.Lock()
	defer uiWork.mu.Unlock()
	uiWork.busy = false
	if uiWork.timer != nil {
		uiWork.timer.Stop()
	}
	evidence := uiWork.evidence
	if pending := evidence.pending; pending != nil {
		events.mu.Lock()
		evidence.Stack, evidence.StackNote = pending.stack, pending.note
		events.mu.Unlock()
	} else if evidence.StackNote == "" {
		evidence.StackNote = "The UI finished before the watchdog could sample it."
	}
	uiWork.evidence = UIStallEvidence{}
	return uiWork.evidencePhase, evidence
}

// SetUIWorkPhase marks the current phase of the watched iteration.
func SetUIWorkPhase(phase uint32) { uiWork.phase.Store(phase) }

// bindUISignature runs once, on the UI goroutine, when it is bound.
func bindUISignature() {
	var pcs [64]uintptr
	n := runtime.Callers(1, pcs[:])
	signature := make(map[string]struct{}, n)
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		if frame.Function != "" && !strings.HasPrefix(frame.Function, "runtime.") && !strings.HasPrefix(frame.Function, "testing.") {
			signature[frame.Function] = struct{}{}
		}
		if !more {
			break
		}
	}
	uiWork.mu.Lock()
	uiWork.signature = signature
	uiWork.mu.Unlock()
}

func captureUIStall() {
	uiWork.mu.Lock()
	at := time.Now()
	if !uiWork.busy || uiWork.evidence.pending != nil {
		uiWork.mu.Unlock()
		return
	}
	// A callback already queued at Stop can run in the next iteration.
	// Never record that iteration before it reaches the capture threshold.
	wakeDelay := time.Since(uiWork.started) - uiStallCapture
	if wakeDelay < 0 {
		uiWork.timer.Reset(-wakeDelay)
		uiWork.mu.Unlock()
		return
	}
	if at.Sub(uiWork.last) < uiStallInterval {
		uiWork.evidence.StackNote = "The watchdog limits stack captures to one per second."
		uiWork.mu.Unlock()
		return
	}
	seq, phase, signature := uiWork.seq, uiWork.phase.Load(), uiWork.signature
	uiWork.last = at
	sample := &stackSample{note: "The watchdog is collecting the stack."}
	uiWork.evidence = UIStallEvidence{WatchdogSampled: true, WatchdogDelayMicros: wakeDelay.Microseconds(), pending: sample}
	uiWork.evidencePhase = phase
	uiWork.mu.Unlock()

	// Validate the acquisition, not the later work of inspecting, formatting
	// and publishing the stack. A profile that spans phases is not evidence.
	current := func() bool {
		uiWork.mu.Lock()
		defer uiWork.mu.Unlock()
		return uiWork.busy && uiWork.seq == seq && uiWork.phase.Load() == phase
	}
	stack, note := collectUIStack(signature, current)
	sample.finish(stack, note)
}

const phaseEnded = "The UI phase changed during stack capture."
const noUIStack = "The watchdog could not identify a unique UI stack."

// collectUIStack gets raw PCs with the concurrent runtime profiler. Unlike a
// text dump it needs no sorting or symbolization before the phase fence.
func collectUIStack(signature map[string]struct{}, current func() bool) ([]string, string) {
	n := runtime.NumGoroutine()
	for range 3 {
		records := make([]runtime.StackRecord, n+16)
		count, ok := runtime.GoroutineProfile(records)
		if !current() {
			return nil, phaseEnded
		}
		if !ok {
			n = count
			continue
		}
		best, truncated := uiStackPCs(records[:count], signature)
		if best != nil {
			return formatUIStack(best), ""
		}
		// StackRecord stops at 32 PCs. A deep layout or parser stack can
		// hide every loop frame. Only then request the extended profile.
		if truncated && current() {
			var profile bytes.Buffer
			err := pprof.Lookup("goroutine").WriteTo(&profile, 1)
			if !current() {
				return nil, phaseEnded
			}
			if err == nil {
				if stack := uiStack(profile.Bytes(), signature); stack != nil {
					return stack, ""
				}
			}
		}
		return nil, noUIStack
	}
	return nil, "The number of goroutines changed too quickly to capture a profile."
}

func uiStackPCs(records []runtime.StackRecord, signature map[string]struct{}) ([]uintptr, bool) {
	var best []uintptr
	bestScore, truncated := 0, false
	for i := range records {
		pcs := records[i].Stack()
		truncated = truncated || len(pcs) == len(records[i].Stack0)
		score := 0
		for _, pc := range pcs {
			if f := runtime.FuncForPC(pc - 1); f != nil {
				if _, ok := signature[f.Name()]; ok {
					score++
				}
			}
		}
		switch {
		case score > bestScore:
			best, bestScore = pcs, score
		case score == bestScore:
			best = nil
		}
	}
	return best, truncated
}

func formatUIStack(pcs []uintptr) []string {
	var stack []string
	frames := runtime.CallersFrames(pcs)
	for more := true; more && len(stack) < maxStallFrames; {
		var frame runtime.Frame
		frame, more = frames.Next()
		name := frame.Function
		if name == "" || name == "runtime.goexit" || len(stack) == 0 && (strings.HasPrefix(name, "runtime.") || strings.HasPrefix(name, "internal/runtime/")) {
			continue
		}
		stack = append(stack, stallFrame(name, frame.File, strconv.Itoa(frame.Line)))
	}
	return stack
}

func stallFrame(name, file, line string) string {
	frame := name + " (" + path.Base(strings.ReplaceAll(file, `\`, "/")) + ":" + line + ")"
	return frame[:min(len(frame), maxFrameText)]
}

// uiStack returns the frames of the goroutine-profile record that shares the
// most functions with signature, outermost frames last. The profile hides
// runtime frames, so only the UI goroutine's own loop frames can match; an
// ambiguous best match returns nil.
func uiStack(profile []byte, signature map[string]struct{}) []string {
	var best []string
	bestScore, tied := 0, false
	var record []string
	score := 0
	flush := func() {
		switch {
		case score > bestScore:
			best, bestScore, tied = record, score, false
		case score == bestScore && score > 0:
			tied = true
		}
		record, score = nil, 0
	}
	lines := bufio.NewScanner(bytes.NewReader(profile))
	lines.Buffer(make([]byte, 0, 4096), 1<<20)
	for lines.Scan() {
		line := lines.Text()
		if line == "" {
			flush()
			continue
		}
		// "#\t0x4a5b6c\tpkg.Func+0x12\t\tC:/path/file.go:123"; a tab writer
		// aligns the columns, so empty fields separate them.
		fields := slices.DeleteFunc(strings.Split(line, "\t"), func(field string) bool { return field == "" })
		if len(fields) != 4 || fields[0] != "#" {
			continue
		}
		function, _, _ := strings.Cut(fields[2], "+0x")
		if _, ok := signature[function]; ok {
			score++
		}
		if len(record) < maxStallFrames {
			file, lineNumber, _ := strings.Cut(path.Base(strings.ReplaceAll(fields[3], `\`, "/")), ":")
			record = append(record, stallFrame(function, file, lineNumber))
		}
	}
	flush()
	if tied {
		return nil
	}
	return best
}
