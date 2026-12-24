package chatprojection

import (
	"crypto/sha256"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/alecthomas/chroma/v2"
)

// diffSyntaxSyncBytes is the most diff text one row lexes on the caller's
// goroutine. Chroma lexes on the order of a kilobyte a millisecond (several
// times slower for Markdown and on Windows), and file edits render expanded on
// the UI goroutine during history materialization, so a small edit is colored
// at once while a larger one paints with its diff bands and receives its
// syntax colors from the background lexer within one activity phase.
const diffSyntaxSyncBytes = 1 << 10

// diffSyntaxCacheBytes bounds the retained syntax results.
const diffSyntaxCacheBytes = 16 << 20

// diffSyntaxJobKey names the ordered segments and lexer, so the shared lock
// covers small fixed-size map operations, never hashing a large text.
type diffSyntaxJobKey struct {
	lexer string
	sum   [sha256.Size]byte
}

type diffSyntaxJob struct {
	key   diffSyntaxJobKey
	lexer chroma.Lexer
	text  string
	lines int
}

type diffSyntaxEntry struct {
	key  diffSyntaxJobKey
	size int
}

// diffSyntax holds immutable tokens, never the band, gutter or row role.
// Reflow and paging can rebuild the rows without lexing unchanged edits. Rows that
// found their file pending mark themselves frame-sensitive, so the renderer
// repaints them on the next activity phase and picks the result up here.
var diffSyntax struct {
	mu     sync.Mutex
	done   map[diffSyntaxJobKey][][]RowSpan
	order  []diffSyntaxEntry // retained results, oldest first
	bytes  int
	queued map[diffSyntaxJobKey]bool
	queue  []diffSyntaxJob
	// running is written under mu and read without it: View asks it every
	// frame and must never wait for the worker.
	running atomic.Bool
}

// prepareDiffSyntax fills cache with tokens for texts, lexing synchronously
// while the row's remaining budget covers them. It reports false when the
// file is being lexed in the background; its rows then use the fallback role
// colors (cache holds empty tokens so no row lexes on its own).
func prepareDiffSyntax(lexer chroma.Lexer, texts []string, cache map[diffSyntaxKey][]RowSpan, budget *int) bool {
	if lexer == nil || cache == nil {
		return true
	}
	pending := pendingDiffSegments(texts, cache)
	if len(pending) == 0 {
		return true
	}
	// Segments never contain newlines. Their join identifies the exact
	// lexer input, including any wrap points that changed with the width.
	text := strings.Join(pending, "\n")
	key := diffSyntaxJobKey{lexer: lexer.Config().Name, sum: sha256.Sum256([]byte(text))}
	job := diffSyntaxJob{key: key, lexer: lexer, text: text, lines: len(pending)}
	inline := len(text)+1 <= *budget
	lines, ready := lookupDiffSyntax(job, inline)
	if !ready && inline {
		*budget -= len(text) + 1
		lines = job.lex()
		ready = true
	}
	for i, text := range pending {
		var tokens []RowSpan
		if ready {
			tokens = lines[i]
		}
		cache[diffSyntaxKey{text: text, role: tokensRole}] = tokens
	}
	return ready
}

// lookupDiffSyntax queues only misses that are too large for the caller.
func lookupDiffSyntax(job diffSyntaxJob, inline bool) ([][]RowSpan, bool) {
	diffSyntax.mu.Lock()
	defer diffSyntax.mu.Unlock()
	if lines, ok := diffSyntax.done[job.key]; ok {
		return lines, true
	}
	if inline {
		return nil, false
	}
	if diffSyntax.queued == nil {
		diffSyntax.queued = make(map[diffSyntaxJobKey]bool)
	}
	if !diffSyntax.queued[job.key] {
		diffSyntax.queued[job.key] = true
		diffSyntax.queue = append(diffSyntax.queue, job)
		if !diffSyntax.running.Load() {
			diffSyntax.running.Store(true)
			go runDiffSyntax()
		}
	}
	return nil, false
}

// runDiffSyntax drains the queue in arrival order and exits when it is empty.
// Lexing is pure computation over immutable inputs; nothing here touches a
// renderer.
func runDiffSyntax() {
	for {
		diffSyntax.mu.Lock()
		if len(diffSyntax.queue) == 0 {
			diffSyntax.running.Store(false)
			diffSyntax.mu.Unlock()
			return
		}
		job := diffSyntax.queue[0]
		diffSyntax.queue[0] = diffSyntaxJob{}
		diffSyntax.queue = diffSyntax.queue[1:]
		diffSyntax.mu.Unlock()

		job.lex()

		diffSyntax.mu.Lock()
		delete(diffSyntax.queued, job.key)
		diffSyntax.mu.Unlock()
	}
}

func (job diffSyntaxJob) lex() [][]RowSpan {
	lines := lexDiffLines(job.lexer, job.text, job.lines)
	// Count backing arrays, not just source bytes: even a short line can
	// produce many tokens. Do this outside the lock, like lexing itself.
	size := len(job.text) + int(reflect.TypeFor[diffSyntaxEntry]().Size()) +
		len(lines)*int(reflect.TypeFor[[]RowSpan]().Size())
	for _, line := range lines {
		size += cap(line) * int(reflect.TypeFor[RowSpan]().Size())
	}
	diffSyntax.mu.Lock()
	defer diffSyntax.mu.Unlock()
	// A concurrent paint may have finished the same small edit first.
	if existing, ok := diffSyntax.done[job.key]; ok {
		return existing
	}
	if diffSyntax.done == nil {
		diffSyntax.done = make(map[diffSyntaxJobKey][][]RowSpan)
	}
	diffSyntax.done[job.key] = lines
	diffSyntax.order = append(diffSyntax.order, diffSyntaxEntry{key: job.key, size: size})
	diffSyntax.bytes += size
	for len(diffSyntax.order) > 1 && diffSyntax.bytes > diffSyntaxCacheBytes {
		oldest := diffSyntax.order[0]
		diffSyntax.order = diffSyntax.order[1:]
		diffSyntax.bytes -= oldest.size
		delete(diffSyntax.done, oldest.key)
	}
	return lines
}

// DiffSyntaxBusy reports whether background diff lexing is in progress, so a
// transcript keeps repainting until its rows have their colors.
func DiffSyntaxBusy() bool { return diffSyntax.running.Load() }
