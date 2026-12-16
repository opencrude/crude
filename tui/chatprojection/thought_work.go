package chatprojection

import (
	"strings"
	"sync/atomic"
	"time"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

// A borrowed thought result is immutable: thoughtBody assembles a new row
// slice for each revision and never changes the rows of an assembled result.
// Only the work lane touches the Markdown renderer and its block cache.
type thoughtWork struct {
	submit   func(func()) bool
	busy     bool
	visible  *thoughtResult
	result   atomic.Pointer[thoughtResult]
	body     thoughtBody
	geometry thoughtRequest
	prepared preparedThought
}

// preparedThought is a source as the renderer reads it. A settled thought
// keeps one source for every job, so a job does not scan it again.
type preparedThought struct {
	raw, text string
	plain     bool
	valid     bool
}

// Each assembly copies every row of the thought, and so does each frame that
// adopts the result. A job therefore renders at least this many times as long
// as its last assembly took: the copies stay a small share of the work, and a
// thought of any length completes in time linear in its length.
const thoughtAssemblyShare = 4

type thoughtRequest struct {
	id                  string
	source              string
	generation          uint64
	width               int
	theme               *theme.Theme
	paths               *rendering.ProjectPaths
	active, interrupted bool
	view                thoughtView
}

func (r thoughtRequest) sameSource(other thoughtRequest) bool {
	return r.id == other.id && r.generation == other.generation && r.paths == other.paths && r.active == other.active && r.interrupted == other.interrupted
}

func (r thoughtRequest) sameGeometry(other thoughtRequest) bool {
	return r.sameSource(other) && r.width == other.width && r.theme == other.theme
}

type thoughtResult struct {
	request    thoughtRequest
	rows       messageLines
	more       bool
	continuing bool // This job still owns the block cache after publication.
}

// SetThoughtExecutor supplies the shell-owned work lane. A standalone
// projection without a shell computes the same rows synchronously.
func (r *Renderer) SetThoughtExecutor(submit func(func()) bool) {
	if (submit == nil) == (r.thoughtWork == nil) {
		return
	}
	r.thoughtWork = nil
	if submit != nil {
		r.thoughtWork = &thoughtWork{submit: submit}
	}
	r.InvalidateAllMessages()
}

// rows never waits. It adopts a result from the same source and geometry,
// then asks for the latest input. An append can display the prior prefix;
// a replaced source or width cannot install an earlier result.
func (w *thoughtWork) rows(req thoughtRequest, budget time.Duration) (messageLines, bool) {
	if result := w.result.Swap(nil); result != nil {
		w.busy = result.continuing
		if req.sameGeometry(result.request) && strings.HasPrefix(req.source, result.request.source) {
			w.visible = result
		}
	}
	if w.visible != nil && (!req.sameSource(w.visible.request) || !strings.HasPrefix(req.source, w.visible.request.source)) {
		w.visible = nil
	}
	if current := w.visible; current != nil && req.sameGeometry(current.request) && current.request.source == req.source && !current.more {
		return current.rows, false
	}
	if !w.busy {
		w.busy = w.submit(func() { w.render(req, budget) })
	}
	if w.visible != nil {
		return w.visible.rows, true
	}
	return bodyProjection([]PaintLine{{Spans: []RowSpan{{Text: "Preparing thought…", Role: ui.ColorMuted}}}}), true
}

func (w *thoughtWork) render(req thoughtRequest, budget time.Duration) {
	if w.geometry.id != req.id || w.geometry.generation != req.generation || w.geometry.paths != req.paths {
		w.body = thoughtBody{}
	}
	if !w.prepared.valid || w.prepared.raw != req.source {
		source := rendering.SanitizeForTerminal(req.source)
		w.prepared = preparedThought{raw: req.source, plain: plainMarkdown(source), valid: true}
		if w.prepared.plain {
			w.prepared.text = thinkingBody(source)
		} else {
			w.prepared.text = presentPlan(source, true)
		}
	}
	var rows messageLines
	if w.prepared.plain {
		rows = w.body.rawBody(req.id, w.prepared.text, req.width, req.active, req.interrupted)
	} else {
		md := w.body.md
		if md == nil || w.geometry.theme != req.theme || w.geometry.width != req.width {
			md = rendering.MakeProjectMarkdown(max(20, req.width), req.theme, ui.FileLabels{Paths: req.paths, Tokens: ui.NewTokenSet(req.theme)}.LinkLabel)
		}
		text, tokens := w.prepared.text, ui.NewTokenSet(req.theme)
		render := func() messageLines {
			slice := budget
			if share := thoughtAssemblyShare * w.body.assembly; budget > 0 && share > budget {
				slice = share
			}
			return w.body.markdownBody(req.id, text, md, tokens, req.width, slice, time.Now, req.view)
		}
		rows = render()
		if !req.active && budget > 0 && w.body.parsedEnd == len(text) && w.body.waiting > 0 {
			// Publish before doing more work. For a settled, fully parsed
			// thought the worker can format one more slice without waiting
			// for a paint to ask again. Then yield to other panes. Never
			// speculate on a growing stream or an unfinished parse window.
			w.result.Store(&thoughtResult{request: req, rows: rows, more: true, continuing: true})
			rows = render()
		}
	}
	w.geometry = req
	w.result.Store(&thoughtResult{request: req, rows: rows, more: w.body.pending()})
}
