package notebookview

import (
	"bytes"
	"encoding/json"
	"hash/fnv"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/text/nbformat"
	"crude/tui/chatprojection"
	"crude/tui/imagepreview"
	"crude/tui/rendering"
	"crude/tui/scene3d"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/sceneview"
	"crude/tui/ui"
)

// MIME types of Jupyter outputs, in the order the screen prefers them. This
// is euporie's order, with the 3D figure first.
const (
	mimeWidget   = "application/vnd.jupyter.widget-view+json"
	mimePNG      = "image/png"
	mimeJPEG     = "image/jpeg"
	mimeGIF      = "image/gif"
	mimeSVG      = "image/svg+xml"
	mimeMarkdown = "text/markdown"
	mimeLaTeX    = "text/latex"
	mimeTypst    = "text/typst"
	mimeHTML     = "text/html"
	mimeJSON     = "application/json"
	mimePlain    = "text/plain"
)

var mimeOrder = slices.Concat([]string{scene3d.PlotlyMIME, mimeWidget}, attachmentImages, []string{mimeMarkdown, mimeLaTeX, mimeTypst, mimeHTML, mimeJSON, mimePlain})

// Media limits.
const (
	// svgRows is the most rows an SVG output takes.
	svgRows = 20
	// maxPictures and maxFigures bound the drawn pictures and read 3D
	// figures the screen keeps. A full cache drops the finished ones; the
	// cells in view draw theirs again.
	maxPictures = 256
	maxFigures  = 64
)

// pictureKey names one drawn picture: its data and its size limit.
type pictureKey struct {
	hash string
	mime string
	cols int
}

// pictureState is a picture that a worker draws or drew.
type pictureState struct {
	pending bool
	picture *ui.Picture
}

// plotlyState is a Plotly figure that a worker reads or read.
type plotlyState struct {
	pending bool
	scene   *scene3d.Scene
}

// Worker results for pictures and 3D figures.
type (
	pictureMsg struct {
		id      ui.ComponentID
		gen     uint64
		key     pictureKey
		picture *ui.Picture
	}
	plotlyMsg struct {
		id    ui.ComponentID
		key   uint64
		scene *scene3d.Scene
	}
)

// sceneKey names the embedded 3D figure of one output.
type sceneKey struct {
	out *nbformat.Output
}

// sceneSlotView is an embedded 3D figure. A wheel turn over a figure that
// does not have focus scrolls the notebook.
type sceneSlotView struct {
	*sceneview.Screen
	owner   *Screen
	scene   *scene3d.Scene
	lastUse uint64
	mounted bool
	closed  bool
}

// close stops the figure's worker.
func (v *sceneSlotView) close() {
	if !v.closed {
		v.closed = true
		v.Close()
	}
}

// Handle gives a wheel turn to the notebook unless the figure has focus.
func (v *sceneSlotView) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.Kind == ui.EventMouseWheel && !ctx.Focused {
		return v.owner.wheel(evt.MouseWheel)
	}
	return v.Screen.Handle(ctx, evt)
}

func hashString(text string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	return h.Sum64()
}

// bundleRows renders the preferred MIME type of a display_data or
// execute_result output.
func (s *Screen) bundleRows(o *nbformat.Output, width, sceneRows int) ([]paintRow, bool) {
	// wait reports a richer form that a worker still prepares while a
	// simpler form shows.
	wait := false
	types := o.MIMETypes()
	has := make(map[string]bool, len(types))
	for _, mime := range types {
		has[mime] = true
	}
	for _, mime := range mimeOrder {
		if !has[mime] {
			continue
		}
		switch {
		case mime == scene3d.PlotlyMIME:
			raw, ok := o.JSON(mime)
			if !ok {
				continue
			}
			st := s.plotlyFor(raw)
			if st.pending {
				return noteRows("Reading the 3D figure…", width), true
			}
			if st.scene == nil {
				continue
			}
			slot := s.sceneFor(o, st.scene)
			s.lastSlot = slot
			rows := make([]paintRow, sceneRows)
			for i := range rows {
				rows[i] = paintRow{line: blankLine(), scene: slot, sceneRow: i}
			}
			return rows, false
		case mime == mimeWidget:
			rows := noteRows("Widget output is not supported in the terminal.", width)
			if text, ok := o.DataText(mimePlain); ok && strings.TrimSpace(text) != "" {
				rows = append(rows, s.ansiRows(text, width, false)...)
			}
			return rows, wait
		case slices.Contains(attachmentImages, mime):
			data, ok := o.DataText(mime)
			if !ok || s.pictures == nil {
				continue
			}
			st := s.pictureFor(data, mime, width)
			if st.pending {
				return noteRows("Drawing the image…", width), true
			}
			if st.picture == nil || st.picture.Cols > width {
				continue
			}
			var rows []paintRow
			for _, pl := range chatprojection.PictureRows(st.picture, "", nil, 0, width) {
				rows = append(rows, paintRow{line: pl})
			}
			return rows, false
		case mime == mimeMarkdown:
			text, ok := o.DataText(mime)
			if !ok {
				continue
			}
			pics := &notebookPictures{s: s}
			rows := s.markdownRows(text, width, pics)
			return rows, pics.pending
		case mime == mimeLaTeX || mime == mimeTypst:
			text, ok := o.DataText(mime)
			if !ok {
				continue
			}
			if formula := singleFormula(text, mime); formula != "" {
				if rows, pending := s.markdown.FormulaRows(formula, width, mime == mimeTypst); len(rows) != 0 {
					return s.documentRows(rows, width), pending
				}
			}
			if mime == mimeTypst {
				if has[mimePlain] {
					continue
				}
				return s.ansiRows(text, width, false), false
			}
			if lines, ok := latexOutput(text, width); ok {
				rows := make([]paintRow, 0, len(lines))
				for _, line := range lines {
					rows = append(rows, s.ansiRows(line, width, false)...)
				}
				return rows, false
			}
			if has[mimePlain] {
				continue
			}
			rows := noteRows("Crude cannot show this LaTeX output. The terminal shows its source text.", width)
			return append(rows, s.ansiRows(text, width, false)...), false
		case mime == mimeHTML:
			text, ok := o.DataText(mime)
			if !ok {
				continue
			}
			rows, pending, use := s.htmlBundleRows(text, width, has[mimePlain])
			wait = wait || pending
			if !use {
				continue
			}
			return rows, pending
		case mime == mimeJSON:
			raw, ok := o.JSON(mime)
			if !ok {
				continue
			}
			var b bytes.Buffer
			if json.Indent(&b, raw, "", "  ") != nil {
				b.Reset()
				b.Write(raw)
			}
			return s.ansiRows(b.String(), width, false), wait
		case mime == mimePlain:
			text, _ := o.DataText(mime)
			return s.ansiRows(text, width, false), wait
		}
	}
	if len(types) == 0 {
		return nil, false
	}
	return noteRows("Crude cannot show this output ("+strings.Join(types, ", ")+").", width), false
}

// htmlBundleRows shows an HTML output. use is false when the bundle's
// text/plain form shows instead: the HTML is plain text in one paragraph,
// it has no text, or a worker still parses it (pending is then true).
func (s *Screen) htmlBundleRows(text string, width int, hasPlain bool) (rows []paintRow, pending, use bool) {
	if len(text) > maxHTMLBytes {
		if hasPlain {
			return nil, false, false
		}
		return noteRows("This HTML output is too large to show.", width), false, true
	}
	st := s.htmlFor(text)
	if st.pending {
		if hasPlain {
			return nil, true, false
		}
		return noteRows("Reading the HTML output…", width), true, true
	}
	doc := st.doc
	if len(doc.blocks) == 0 {
		if hasPlain {
			return nil, false, false
		}
		return noteRows("This HTML output has no text that the terminal can show.", width), false, true
	}
	if hasPlain && !doc.structured() {
		return nil, false, false
	}
	rows, pending = s.htmlRows(doc, width)
	return rows, pending, true
}

// pictureFor returns the picture of image data, and asks a worker to draw
// it the first time.
func (s *Screen) pictureFor(data, mime string, cols int) *pictureState {
	key := pictureKey{hash: imagepreview.TextKey(data), mime: mime, cols: cols}
	if st := s.picCache[key]; st != nil {
		return st
	}
	if len(s.picCache) >= maxPictures {
		for k, old := range s.picCache {
			if !old.pending {
				delete(s.picCache, k)
			}
		}
	}
	st := &pictureState{pending: true}
	s.picCache[key] = st
	pictures, slots, post, id, gen := s.pictures, s.picSlots, s.post, s.ID(), s.picGen
	go func() {
		slots <- struct{}{}
		defer func() { <-slots }()
		post(pictureMsg{id: id, gen: gen, key: key, picture: drawPicture(pictures, data, mime, cols)})
	}()
	return st
}

// drawPicture draws image data on a worker. It returns nil when the image
// cannot be drawn.
func drawPicture(pictures markdownview.Pictures, data, mime string, cols int) (picture *ui.Picture) {
	defer func() {
		if recover() != nil {
			picture = nil
		}
	}()
	if mime == mimeSVG {
		drawn, err := pictures.Draw([]byte(data), cols, svgRows)
		if err != nil {
			return nil
		}
		return drawn.Picture
	}
	encoded := strings.Join(strings.Fields(data), "")
	picture, _ = pictures.Picture(rendering.MarkdownImage{Destination: "data:" + mime + ";base64," + encoded}, cols)
	return picture
}

func (s *Screen) applyPicture(msg pictureMsg) {
	if msg.gen != s.picGen {
		return
	}
	st := s.picCache[msg.key]
	if st == nil {
		return
	}
	st.pending, st.picture = false, msg.picture
	if st.picture != nil && (st.picture.Cols <= 0 || st.picture.Rows <= 0) {
		st.picture = nil
	}
	s.mediaGen++
	s.dirty = true
}

// plotlyFor returns the 3D scene of a Plotly figure, and asks a worker to
// read it the first time.
func (s *Screen) plotlyFor(raw json.RawMessage) *plotlyState {
	key := hashString(string(raw))
	if st := s.plotly[key]; st != nil {
		return st
	}
	if len(s.plotly) >= maxFigures {
		for k, old := range s.plotly {
			if !old.pending {
				delete(s.plotly, k)
			}
		}
	}
	st := &plotlyState{pending: true}
	s.plotly[key] = st
	post, id := s.post, s.ID()
	fig := append([]byte(nil), raw...)
	go func() {
		var scene *scene3d.Scene
		func() {
			defer func() { _ = recover() }()
			if sc, err := scene3d.FromPlotly(fig); err == nil && sc != nil && sc.Drawable() {
				scene = sc
			}
		}()
		post(plotlyMsg{id: id, key: key, scene: scene})
	}()
	return st
}

func (s *Screen) applyPlotly(msg plotlyMsg) {
	st := s.plotly[msg.key]
	if st == nil {
		return
	}
	st.pending, st.scene = false, msg.scene
	s.mediaGen++
	s.dirty = true
}

// sceneFor returns the embedded 3D figure of an output.
func (s *Screen) sceneFor(o *nbformat.Output, scene *scene3d.Scene) *sceneSlotView {
	key := sceneKey{out: o}
	if slot := s.scenes[key]; slot != nil && slot.scene == scene && !slot.closed {
		return slot
	} else if slot != nil {
		slot.close()
	}
	s.sceneSeq++
	view := sceneview.New(s.th, ui.NewID(s.ID(), "scene-"+itoa(int(s.sceneSeq))), s.post)
	view.SetTokens(s.tokens)
	view.SetImageGraphics(s.graphics.Protocol, s.graphics.CellWidth, s.graphics.CellHeight)
	view.SetScene(scene)
	slot := &sceneSlotView{Screen: view, owner: s, scene: scene}
	s.scenes[key] = slot
	return slot
}

// maxIdleScenes is how many 3D figures out of view keep their view.
const maxIdleScenes = 4

// pruneScenes closes the 3D figures that left the view longest ago, and
// every figure whose output is gone.
func (s *Screen) pruneScenes(live func(*nbformat.Output) bool) {
	idle := 0
	for key, slot := range s.scenes {
		if !live(key.out) {
			slot.close()
			delete(s.scenes, key)
			continue
		}
		if !slot.mounted {
			idle++
		}
	}
	for idle > maxIdleScenes {
		var oldest sceneKey
		var found *sceneSlotView
		for key, slot := range s.scenes {
			if !slot.mounted && (found == nil || slot.lastUse < found.lastUse) {
				oldest, found = key, slot
			}
		}
		if found == nil {
			break
		}
		found.close()
		delete(s.scenes, oldest)
		idle--
	}
}

// applyFrame routes a frame to the embedded 3D figure that asked for it.
func (s *Screen) applyFrame(msg sceneview.FrameMsg) bool {
	for _, slot := range s.scenes {
		if slot.ID() == msg.ID {
			slot.Apply(msg)
			return true
		}
	}
	return false
}

// AppendImagePlacements publishes the pictures in view that the terminal
// draws itself. Embedded 3D figures publish their own.
func (s *Screen) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	for _, p := range s.placed {
		placement := s.graphics.Placement(p)
		placement.KeepUpload = true
		out = append(out, placement)
	}
	return out
}
