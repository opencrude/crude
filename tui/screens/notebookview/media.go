package notebookview

import (
	"encoding/json"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/internal/logger"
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
	// These are reuse caches. The rows under construction also keep their
	// own dependencies until they settle, even if a cache is smaller.
	maxPictures  = 256
	maxFigures   = 64
	maxHTMLDocs  = 128
	mediaWorkers = 2
)

// A media key identifies the data, format and (for pictures) width.
type mediaKey struct {
	hash string
	mime string
	cols int
}

type mediaEntries map[mediaKey]*mediaState

type mediaData struct {
	picture *ui.Picture
	raster  *ui.Picture
	scene   *scene3d.Scene
	doc     *htmlDoc
}

type visibleRaster struct {
	picture *ui.Picture
	frame   uint64
}

type mediaState struct {
	mediaData
	pending bool
	used    uint64
}

type mediaMsg struct {
	id     ui.ComponentID
	key    mediaKey
	job    *mediaState
	result mediaData
}

func (s *Screen) mediaCache(key mediaKey) (mediaEntries, int) {
	switch key.mime {
	case mimeHTML:
		return s.htmlDocs, maxHTMLDocs
	case scene3d.PlotlyMIME:
		return s.plotly, maxFigures
	default:
		return s.picCache, maxPictures
	}
}

// Eviction drops pixels, not the measurements retained by unfinished rows.
// Never retire the drawing that just arrived before its first placement.
func (s *Screen) evictMedia(cache mediaEntries, keep *mediaState) bool {
	var victim mediaKey
	var oldest *mediaState
	for key, entry := range cache {
		if entry != keep && !entry.pending && (oldest == nil || entry.used < oldest.used) {
			victim, oldest = key, entry
		}
	}
	if oldest == nil {
		return false
	}
	s.picBytes -= oldest.raster.RasterBytes()
	oldest.raster = nil
	delete(cache, victim)
	return true
}

// lookup admits work on the UI goroutine. A job keeps its slot until Apply,
// including while post is blocked. No goroutine or closure queues behind it:
// the next result revisits pending rows at the then-current geometry.
func (p *cellMedia) lookup(key mediaKey, inline bool, load func() mediaData) *mediaState {
	if st := p.refs[key]; st != nil {
		return st
	}
	s := p.s
	cache, limit := s.mediaCache(key)
	st := cache[key]
	if st == nil {
		if s.closed || !inline && len(s.mediaJobs) >= mediaWorkers {
			return &mediaState{pending: true}
		}
		if len(cache) >= limit {
			s.evictMedia(cache, nil)
		}
		st = &mediaState{pending: !inline}
		cache[key] = st
		if inline {
			st.mediaData = load()
		} else {
			s.mediaJobs[st] = true
			post, id, done := s.post, s.ID(), s.Context().Done()
			go func() {
				result := load()
				select {
				case <-done:
				default:
					post(mediaMsg{id: id, key: key, job: st, result: result})
				}
			}()
		}
	}
	st.used = s.layoutSeq
	if p.refs == nil {
		p.refs = make(mediaEntries)
	}
	p.refs[key] = st
	return st
}

func (s *Screen) applyMedia(msg mediaMsg) {
	if !s.mediaJobs[msg.job] {
		return
	}
	delete(s.mediaJobs, msg.job)
	cache, _ := s.mediaCache(msg.key)
	if cache[msg.key] == msg.job {
		msg.job.pending = false
		msg.job.mediaData = msg.result
		if pic := msg.result.raster; pic != nil {
			s.picBytes += pic.RasterBytes()
			// Two visible reloads may complete between frames, even if only
			// one fits in the reuse cache. Pin both until layout runs.
			if pin, visible := s.rasters[msg.key]; visible {
				pin.picture = pic
				s.rasters[msg.key] = pin
			}
			for s.picBytes > ui.DocumentPictureBudget && s.evictMedia(cache, msg.job) {
			}
		}
	}
	// A replaced picture source also frees a slot for the new source.
	s.mediaGen++
	s.dirty = true
}

// Rows keep only the output and its content identity, not a view, worker
// or decoded mesh after it has left the cache.
type figureRow struct {
	out *nbformat.Output
	key mediaKey
}

// sceneKey names the embedded 3D figure of one output.
type sceneKey struct {
	out *nbformat.Output
}

// sceneSlotView is an embedded 3D figure. A wheel turn over a figure that
// does not have focus scrolls the notebook.
type sceneSlotView struct {
	*sceneview.Screen
	owner   *Screen
	figure  mediaKey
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
		return v.owner.wheel(evt)
	}
	return v.Screen.Handle(ctx, evt)
}

// bundleRows renders the preferred MIME type of a display_data or
// execute_result output.
func (p *cellMedia) bundleRows(o *nbformat.Output, width, sceneRows int) ([]paintRow, bool) {
	s := p.s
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
			key := mediaKey{hash: imagepreview.ContentKey(raw), mime: mime}
			st := p.plotlyFor(key, raw)
			if st.pending {
				return noteRows("Reading the 3D figure…", width), true
			}
			if st.scene == nil {
				continue
			}
			figure := &figureRow{out: o, key: key}
			rows := make([]paintRow, sceneRows)
			for i := range rows {
				rows[i] = paintRow{line: blankLine(), scene: figure, sceneRow: i}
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
			st := p.pictureFor(data, mime, width)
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
			rows := s.markdownRows(text, width, p)
			return rows, p.pending
		case mime == mimeLaTeX || mime == mimeTypst:
			text, ok := o.DataText(mime)
			if !ok {
				continue
			}
			if formula := singleFormula(text, mime); formula != "" {
				if rows, pending := s.markdown.FormulaRows(formula, width, mime == mimeTypst, p.measurements()); len(rows) != 0 {
					return s.documentRows(rows, width), pending
				} else if pending {
					// A slow drawing: its text shows until it is done.
					wait = true
				}
			}
			if mime == mimeTypst {
				if has[mimePlain] {
					continue
				}
				return s.ansiRows(text, width, false), wait
			}
			if lines, ok := latexOutput(text, width); ok {
				rows := make([]paintRow, 0, len(lines))
				for _, line := range lines {
					rows = append(rows, s.ansiRows(line, width, false)...)
				}
				return rows, wait
			}
			if has[mimePlain] {
				continue
			}
			rows := noteRows("Crude cannot show this LaTeX output. The terminal shows its source text.", width)
			return append(rows, s.ansiRows(text, width, false)...), wait
		case mime == mimeHTML:
			text, ok := o.DataText(mime)
			if !ok {
				continue
			}
			rows, pending, use := p.htmlBundleRows(text, width, has[mimePlain])
			wait = wait || pending
			if !use {
				continue
			}
			return rows, pending
		case mime == mimeJSON:
			text, hidden, ok := o.Data.JSONPreview(mime, maxOutputLines)
			if !ok {
				continue
			}
			return s.outputRows(text, width, false, hidden), wait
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
func (p *cellMedia) htmlBundleRows(text string, width int, hasPlain bool) (rows []paintRow, pending, use bool) {
	if len(text) > maxHTMLBytes {
		if hasPlain {
			return nil, false, false
		}
		return noteRows("This HTML output is too large to show.", width), false, true
	}
	key := mediaKey{hash: imagepreview.TextKey(text), mime: mimeHTML}
	st := p.lookup(key, len(text) <= htmlInlineBytes, func() mediaData {
		return mediaData{doc: parseHTML(text)}
	})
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
	rows, pending = p.htmlRows(doc, width)
	return rows, pending, true
}

// pictureFor returns the picture of image data, and asks a worker to draw
// it the first time.
func (p *cellMedia) pictureFor(data, mime string, cols int) *mediaState {
	key := mediaKey{hash: imagepreview.TextKey(data), mime: mime, cols: cols}
	s := p.s
	pictures, gen := s.pictures, s.picGen
	return p.lookup(key, false, func() mediaData {
		pic := drawPicture(pictures, data, mime, cols)
		if pic == nil || pic.Cols <= 0 || pic.Rows <= 0 {
			return mediaData{}
		}
		// Rows retain dimensions and the source, not the decoded pixels.
		// Only the UI calls Visible, during placement and paint.
		measured := ui.MeasuredPicture(pic.Cols, pic.Rows, func() *ui.Picture {
			return s.visibleRaster(key, data, gen)
		})
		return mediaData{picture: measured, raster: pic}
	})
}

// visibleRaster keeps placement and paint on one image, even when the
// visible set is larger than the reuse cache. Only a visible miss reloads.
func (s *Screen) visibleRaster(key mediaKey, data string, gen uint64) *ui.Picture {
	if gen != s.picGen || s.closed {
		return nil
	}
	pin := s.rasters[key]
	if pin.picture == nil {
		st := s.picCache[key]
		if st == nil {
			st = (&cellMedia{s: s}).pictureFor(data, key.mime, key.cols)
		}
		pin.picture = st.raster
	}
	pin.frame = s.layoutSeq
	s.rasters[key] = pin
	return pin.picture
}

func (s *Screen) finishPictures() {
	s.markdown.FinishFrame()
	for key, pin := range s.rasters {
		if pin.frame != s.layoutSeq {
			delete(s.rasters, key)
		}
	}
}

// drawPicture draws image data on a worker. It returns nil when the image
// cannot be drawn.
func drawPicture(pictures markdownview.Pictures, data, mime string, cols int) (picture *ui.Picture) {
	defer func() {
		if recover() != nil {
			logger.RecoveredPanic("notebook picture", "redacted")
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

func (p *cellMedia) plotlyFor(key mediaKey, raw json.RawMessage) *mediaState {
	// Output.JSON returns an independent encoding owned by the worker.
	return p.lookup(key, false, func() mediaData {
		defer func() { _ = recover() }()
		if sc, err := scene3d.FromPlotly(raw); err == nil && sc != nil && sc.Drawable() {
			return mediaData{scene: sc}
		}
		return mediaData{}
	})
}

// sceneFor mounts a figure only when one of its rows is in view. A
// previously measured figure may need to reload after cache eviction.
func (s *Screen) sceneFor(figure *figureRow) *sceneSlotView {
	key := sceneKey{out: figure.out}
	if slot := s.scenes[key]; slot != nil && slot.figure == figure.key && !slot.closed {
		return slot
	} else if slot != nil {
		slot.close()
		delete(s.scenes, key)
	}
	st := s.plotly[figure.key]
	if st == nil {
		raw, _ := figure.out.JSON(scene3d.PlotlyMIME)
		st = (&cellMedia{s: s}).plotlyFor(figure.key, raw)
	}
	if st.scene == nil {
		return nil
	}
	s.sceneSeq++
	view := sceneview.New(s.th, ui.NewID(s.ID(), "scene-"+itoa(int(s.sceneSeq))), s.post)
	view.SetTokens(s.tokens)
	view.SetImageGraphics(s.graphics.Protocol, s.graphics.CellWidth, s.graphics.CellHeight)
	view.SetScene(st.scene)
	slot := &sceneSlotView{Screen: view, owner: s, figure: figure.key}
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
