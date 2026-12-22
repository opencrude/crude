package pdfdoc

import (
	"context"
	"errors"
	"image"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/klippa-app/go-pdfium/enums"
	pdfiumerrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/structs"
)

// Limits that keep a hostile file from holding memory or time.
const (
	// MaxPages is the most pages a document may have.
	MaxPages = 200_000
	// PageWindow bounds initial page-tree traversal and subsequent
	// measurement batches. Distant labels still resolve through FindLabel.
	PageWindow = 8
	// maxOutline bounds the outline entries read, and maxOutlineDepth their
	// nesting.
	maxOutline      = 20_000
	maxOutlineDepth = 24
	// MaxBitmapPixels bounds one Render call.
	MaxBitmapPixels = 16 << 20
)

// ErrPassword reports that the document needs a password, or that the one
// given is wrong.
var ErrPassword error = &textError{"the PDF needs a password", "This PDF needs a password."}

// ErrDamaged reports a file that PDFium cannot read as a PDF.
var ErrDamaged error = &textError{"the file is not a PDF or it is damaged", "This file is not a PDF, or it is damaged."}

// Page is one page's size in points (1/72 inch), as it shows: a page that
// the file turns by 90 degrees has its width and height swapped. Label is
// the page's own number, such as "iv", or empty.
type Page struct {
	W, H  float64
	Label string
}

// OutlineItem is one entry of the document's table of contents. Page is
// -1 when the entry goes nowhere in the document. Y is the place on the page
// in points from its top, or -1 for the top of the page.
type OutlineItem struct {
	Title string
	Depth int
	Page  int
	Y     float64
}

// Info describes an open document.
type Info struct {
	Title   string
	Pages   []Page
	Outline []OutlineItem
	// MoreOutline means the view has only the first entries. ReadOutline
	// returns the complete bounded tree without changing this snapshot.
	MoreOutline bool
}

// Document is an open PDF. Its methods are safe for concurrent use and
// block: call them off the UI goroutine.
type Document struct {
	*Snapshot
	closed atomic.Bool
	mu     sync.Mutex
	plain  map[int]string
	size   int
}

// Snapshot holds immutable source and page metadata. Only a complete,
// unprotected in-memory source may be retained by the viewer's library.
type Snapshot struct {
	src      Source
	password string
	info     Info
}

// View opens another independent view of a retained snapshot.
func (s *Snapshot) View() *Document {
	shared.opened()
	return &Document{Snapshot: s, plain: make(map[int]string)}
}

// maxPlainBytes bounds the page text that a document keeps for search.
const maxPlainBytes = 64 << 20

// Open reads the document's pages and outline. password may be empty. It
// returns ErrPassword when the file needs a password that was not given or
// is wrong.
func Open(ctx context.Context, src Source, password string) (*Document, error) {
	return openWithOutline(ctx, src, password, maxOutline)
}

// OpenPreview reads enough metadata to display the first viewport. The
// viewer schedules remaining bookmarks behind visible tiles and text.
func OpenPreview(ctx context.Context, src Source, password string) (*Document, error) {
	return openWithOutline(ctx, src, password, PageWindow)
}

func openWithOutline(ctx context.Context, src Source, password string, entries int) (*Document, error) {
	if src == nil || src.Size() <= 0 {
		return nil, ErrDamaged
	}
	if src.Size() > math.MaxUint32 {
		return nil, &textError{"PDF exceeds 32-bit file range", "This PDF is larger than 4 GiB. Open a smaller file."}
	}
	d := (&Snapshot{src: src, password: password}).View()
	err := d.with(ctx, func(inst *instance, od *openDoc) error {
		info, err := readInfo(inst, od.handle, entries)
		d.info = info
		return err
	})
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// Info returns the document's pages, title and outline.
func (d *Document) Info() Info { return d.info }

// Close releases the document. Calls that run keep working until they
// return; later calls return ErrClosed.
func (d *Document) Close() {
	if d.closed.Swap(true) {
		return
	}
	shared.closed()
}

func (d *Document) isClosed() bool { return d.closed.Load() }

// with runs fn with the document open in a free instance.
func (d *Document) with(ctx context.Context, fn func(*instance, *openDoc) error) (err error) {
	if d.isClosed() {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	inst, err := shared.acquire(ctx)
	if err != nil {
		return err
	}
	// The binding uses an instance context for calls, not the context
	// passed to Borrow. Interrupt a stuck module, never its next borrower.
	bound, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	killed := make(chan struct{})
	stop := context.AfterFunc(bound, func() { _ = inst.api.Kill(); close(killed) })
	defer func() {
		trapped := recover() != nil
		switch {
		case !stop():
			<-killed
			inst = nil
			err = bound.Err()
		case trapped || err != nil && isTrap(err):
			_ = inst.api.Kill()
			inst = nil
			err = ErrDamaged
		}
		shared.free <- inst
		if err != nil {
			err = d.explain(err)
		}
	}()
	od, err := inst.open(d)
	if err != nil {
		return err
	}
	err = fn(inst, od)
	if s, ok := d.src.(sourceError); ok && s.Err() != nil {
		return s.Err()
	}
	return err
}

// explain turns PDFium's errors into this package's.
func (d *Document) explain(err error) error {
	if s, ok := d.src.(sourceError); ok {
		if serr := s.Err(); serr != nil {
			if errors.Is(serr, ErrChanged) {
				return ErrChanged
			}
			return serr
		}
	}
	switch {
	case errors.Is(err, ErrClosed), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, ErrEngine):
		return err
	case errors.Is(err, pdfiumerrors.ErrPassword), errors.Is(err, pdfiumerrors.ErrSecurity):
		return ErrPassword
	}
	return ErrDamaged
}

// isTrap reports an error that a WebAssembly trap or a broken instance
// caused, not PDFium.
func isTrap(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "wasm error") || strings.Contains(msg, "module closed") ||
		strings.Contains(msg, "panic occurred")
}

func pageRef(od *openDoc, page int) requests.Page {
	return requests.Page{ByIndex: &requests.PageByIndex{Document: od.handle, Index: page}}
}

func readInfo(inst *instance, doc references.FPDF_DOCUMENT, entries int) (Info, error) {
	count, err := inst.api.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc})
	if err != nil {
		return Info{}, err
	}
	if count.PageCount <= 0 || count.PageCount > MaxPages {
		return Info{}, ErrDamaged
	}
	info := Info{Pages: make([]Page, count.PageCount)}
	// Do not walk a remote page tree to display its first page. Unmeasured
	// pages are represented by zero dimensions until they approach the viewport.
	for i := range min(PageWindow, len(info.Pages)) {
		info.Pages[i] = measure(inst, doc, i)
	}
	if title, err := inst.api.FPDF_GetMetaText(&requests.FPDF_GetMetaText{Document: doc, Tag: "Title"}); err == nil {
		info.Title = cleanLine(title.Value, 200)
	}
	info.Outline = readOutline(inst, doc, len(info.Pages), min(entries+1, maxOutline))
	if len(info.Outline) > entries {
		info.MoreOutline = true
		info.Outline = info.Outline[:entries:entries]
	}
	return info, nil
}

// ReadOutline resolves every bookmark on one exclusive PDFium instance.
// PDFium handles cannot cross instances, so a preview restarts at the root.
func (d *Document) ReadOutline(ctx context.Context) ([]OutlineItem, error) {
	if !d.info.MoreOutline {
		return d.info.Outline, nil
	}
	var result []OutlineItem
	err := d.with(ctx, func(inst *instance, od *openDoc) error {
		result = readOutline(inst, od.handle, len(d.info.Pages), maxOutline)
		return nil
	})
	return result, err
}

// Measure reads a small window of page boxes and printed labels. A broken
// page gets a finite footprint so the remaining pages are still reachable.
func (d *Document) Measure(ctx context.Context, start, end int) ([]Page, error) {
	if start < 0 || end > len(d.info.Pages) || end <= start || end-start > 64 {
		return nil, ErrDamaged
	}
	out := make([]Page, end-start)
	err := d.with(ctx, func(inst *instance, od *openDoc) error {
		for i := range out {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			out[i] = measure(inst, od.handle, start+i)
		}
		return nil
	})
	return out, err
}

func measure(inst *instance, doc references.FPDF_DOCUMENT, i int) Page {
	p := Page{W: 612, H: 792}
	if size, err := inst.api.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{Document: doc, Index: i}); err == nil {
		w, h := float64(size.Size.Width), float64(size.Size.Height)
		if w > 0 && h > 0 && w < 1e6 && h < 1e6 {
			p.W, p.H = w, h
		}
	}
	if label, err := inst.api.FPDF_GetPageLabel(&requests.FPDF_GetPageLabel{Document: doc, Page: i}); err == nil {
		p.Label = cleanLine(label.Label, 32)
	}
	return p
}

// FindLabel looks up a printed page label without measuring or rendering
// the intervening pages. Yield the engine between bounded batches.
func (d *Document) FindLabel(ctx context.Context, name string) (int, error) {
	n := len(d.info.Pages)
	for start := 0; start < n; start += 64 {
		found := -1
		err := d.with(ctx, func(inst *instance, od *openDoc) error {
			for i := start; i < min(start+64, n); i++ {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				label, err := inst.api.FPDF_GetPageLabel(&requests.FPDF_GetPageLabel{Document: od.handle, Page: i})
				if err == nil && strings.EqualFold(name, cleanLine(label.Label, 32)) {
					found = i
					break
				}
			}
			return nil
		})
		if err != nil || found >= 0 {
			return found, err
		}
	}
	return -1, nil
}

// readOutline walks the bookmark tree depth first. It stops at limit
// entries, which also ends a tree that loops.
func readOutline(inst *instance, doc references.FPDF_DOCUMENT, pages, limit int) []OutlineItem {
	var out []OutlineItem
	var walk func(parent *references.FPDF_BOOKMARK, depth int)
	walk = func(parent *references.FPDF_BOOKMARK, depth int) {
		if depth > maxOutlineDepth || len(out) >= limit {
			return
		}
		child, err := inst.api.FPDFBookmark_GetFirstChild(&requests.FPDFBookmark_GetFirstChild{Document: doc, Bookmark: parent})
		if err != nil || child.Bookmark == nil {
			return
		}
		current := *child.Bookmark
		for len(out) < limit {
			item := OutlineItem{Depth: depth, Page: -1, Y: -1}
			if title, err := inst.api.FPDFBookmark_GetTitle(&requests.FPDFBookmark_GetTitle{Bookmark: current}); err == nil {
				item.Title = cleanLine(title.Title, 300)
			}
			if dest := bookmarkDest(inst, doc, current); dest != nil {
				item.Page, item.Y = destPlace(inst, doc, *dest, pages)
			}
			out = append(out, item)
			walk(&current, depth+1)
			if len(out) >= limit {
				return
			}
			next, err := inst.api.FPDFBookmark_GetNextSibling(&requests.FPDFBookmark_GetNextSibling{Document: doc, Bookmark: current})
			if err != nil || next.Bookmark == nil {
				return
			}
			current = *next.Bookmark
		}
	}
	walk(nil, 0)
	return out
}

func bookmarkDest(inst *instance, doc references.FPDF_DOCUMENT, b references.FPDF_BOOKMARK) *references.FPDF_DEST {
	if dest, err := inst.api.FPDFBookmark_GetDest(&requests.FPDFBookmark_GetDest{Document: doc, Bookmark: b}); err == nil && dest.Dest != nil {
		return dest.Dest
	}
	action, err := inst.api.FPDFBookmark_GetAction(&requests.FPDFBookmark_GetAction{Bookmark: b})
	if err != nil || action.Action == nil {
		return nil
	}
	return actionDest(inst, doc, *action.Action)
}

func actionDest(inst *instance, doc references.FPDF_DOCUMENT, a references.FPDF_ACTION) *references.FPDF_DEST {
	kind, err := inst.api.FPDFAction_GetType(&requests.FPDFAction_GetType{Action: a})
	if err != nil || kind.Type != enums.FPDF_ACTION_ACTION_GOTO {
		return nil
	}
	dest, err := inst.api.FPDFAction_GetDest(&requests.FPDFAction_GetDest{Document: doc, Action: a})
	if err != nil {
		return nil
	}
	return dest.Dest
}

// destPlace returns the page of a destination and its place from the
// page's top in points, or -1 for the top.
func destPlace(inst *instance, doc references.FPDF_DOCUMENT, dest references.FPDF_DEST, pages int) (int, float64) {
	index, err := inst.api.FPDFDest_GetDestPageIndex(&requests.FPDFDest_GetDestPageIndex{Document: doc, Dest: dest})
	if err != nil {
		return -1, -1
	}
	place0, err := inst.api.FPDFDest_GetLocationInPage(&requests.FPDFDest_GetLocationInPage{Dest: dest})
	if err != nil || place0.Y == nil {
		return place(inst, doc, index.Index, 0, 0, false, pages)
	}
	x := float32(0)
	if place0.X != nil {
		x = *place0.X
	}
	return place(inst, doc, index.Index, float64(x), float64(*place0.Y), true, pages)
}

// place turns a location in page coordinates into the page and the place
// from its top in points.
func place(inst *instance, doc references.FPDF_DOCUMENT, page int, x, y float64, hasY bool, pages int) (int, float64) {
	if page < 0 || page >= pages {
		return -1, -1
	}
	if !hasY {
		return page, -1
	}
	m, err := pageMatrix(inst, doc, page)
	if err != nil {
		return page, -1
	}
	_, top := m.apply(x, y)
	return page, max(0, top)
}

// cleanLine keeps a metadata or label string to one printable line.
func cleanLine(s string, limit int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0:
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > limit {
		s = string([]rune(s)[:limit-1]) + "…"
	}
	return s
}

// Render draws the part clip of a page at scale pixels per point into dst
// at point at. clip is in the page's pixels at that scale, from its top
// left. Pixels of dst outside the page stay as they were.
func (d *Document) Render(ctx context.Context, page int, scale float64, clip image.Rectangle, dst *image.RGBA, at image.Point) error {
	if page < 0 || page >= len(d.info.Pages) || clip.Empty() || !(scale > 0) || dst == nil || math.IsInf(scale, 0) || clip.Dy() <= 0 || clip.Dx() <= 0 || clip.Dx() > MaxBitmapPixels/clip.Dy() {
		return errors.New("bad render request")
	}
	return d.with(ctx, func(inst *instance, od *openDoc) error {
		return renderInto(inst, pageRef(od, page), scale, clip, dst, at)
	})
}

func renderInto(inst *instance, page requests.Page, scale float64, clip image.Rectangle, dst *image.RGBA, at image.Point) error {
	w, h := clip.Dx(), clip.Dy()
	bm, err := inst.api.FPDFBitmap_CreateEx(&requests.FPDFBitmap_CreateEx{Width: w, Height: h, Format: enums.FPDF_BITMAP_FORMAT_BGRX, Pointer: uint64(0)})
	if err != nil {
		return err
	}
	defer func() { _, _ = inst.api.FPDFBitmap_Destroy(&requests.FPDFBitmap_Destroy{Bitmap: bm.Bitmap}) }()
	if _, err := inst.api.FPDFBitmap_FillRect(&requests.FPDFBitmap_FillRect{Bitmap: bm.Bitmap, Width: w, Height: h, Color: 0xFFFFFFFF}); err != nil {
		return err
	}
	s := float32(scale)
	_, err = inst.api.FPDF_RenderPageBitmapWithMatrix(&requests.FPDF_RenderPageBitmapWithMatrix{
		Bitmap: bm.Bitmap, Page: page,
		Matrix:   structs.FPDF_FS_MATRIX{A: s, D: s, E: float32(-clip.Min.X), F: float32(-clip.Min.Y)},
		Clipping: structs.FPDF_FS_RECTF{Right: float32(w), Bottom: float32(h)},
		// Reverse byte order writes red first, as image.RGBA wants.
		Flags: enums.FPDF_RENDER_FLAG_ANNOT | enums.FPDF_RENDER_FLAG_REVERSE_BYTE_ORDER,
	})
	if err != nil {
		return err
	}
	stride, err := inst.api.FPDFBitmap_GetStride(&requests.FPDFBitmap_GetStride{Bitmap: bm.Bitmap})
	if err != nil {
		return err
	}
	buf, err := inst.api.FPDFBitmap_GetBuffer(&requests.FPDFBitmap_GetBuffer{Bitmap: bm.Bitmap})
	if err != nil {
		return err
	}
	if stride.Stride < w*4 || len(buf.Buffer) < stride.Stride*(h-1)+w*4 {
		return errors.New("short bitmap")
	}
	target := image.Rectangle{Min: at, Max: at.Add(image.Pt(w, h))}.Intersect(dst.Rect)
	for y := target.Min.Y; y < target.Max.Y; y++ {
		src := buf.Buffer[(y-at.Y)*stride.Stride+(target.Min.X-at.X)*4:]
		row := dst.Pix[dst.PixOffset(target.Min.X, y):]
		n := copy(row[:target.Dx()*4], src[:target.Dx()*4])
		for i := 3; i < n; i += 4 {
			row[i] = 0xff
		}
	}
	return nil
}
