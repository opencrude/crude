package pdfview

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"crude/tui/imagepreview"
	"crude/tui/pdfdoc"
)

// Library shares immutable PDF work, not viewports, terminal IDs, passwords
// or access rights. A workspace change drops this library.
type Library struct {
	books     map[string]*notebook
	documents *imagepreview.Cache[*parsed]
	pages     *imagepreview.Cache[*pdfdoc.PageText]
	sheets    *imagepreview.Cache[*image.RGBA]
	tiles     *imagepreview.Cache[*raster]
	// photos keeps each page's photographs, which a dark page keeps.
	photos *imagepreview.Cache[[]photo]
	// art keeps drawn annotations at the zooms in use.
	art *imagepreview.Cache[*image.NRGBA]
}

type parsed struct {
	data     []byte
	snapshot *pdfdoc.Snapshot
	cost     int64
}

func (t *tile) cost() int {
	n := t.tilePixels.cost()
	for i := range t.patches {
		n += t.patches[i].cost()
	}
	return n
}

func (t *tilePixels) cost() int {
	if t.pixels == nil {
		return 0
	}
	n := cap(t.pixels.Pix)
	if t.image.Supports(tea.ImageKitty) {
		n *= 2
	} else if t.image.Supports(tea.ImageSixel) {
		n += n/4 + 1024 // palette index per pixel and up to 256 RGBA entries
	}
	return n + cap(t.markers)*32
}

// Keep the viewport, pending search target and selected pages stable.
// The workspace LRU can restore other pages without another extraction.
func (s *Screen) trimText(page int) {
	first, last := s.layout.visiblePages(s.scrollY, s.scrollY+float64(s.layout.viewH))
	from, to := orderPos(s.selFrom, s.selTo)
	for i := range s.texts {
		selected := s.hasSel && i >= from.page && i <= to.page
		if i != page && (i < first-2 || i > last+2) && !selected {
			delete(s.texts, i)
		}
	}
}

// NewLibrary creates a bounded working set for one workspace.
func NewLibrary() *Library {
	return &Library{
		documents: imagepreview.NewCache(32<<20, func(p *parsed) int64 { return p.cost }),
		pages:     imagepreview.NewCache(16<<20, pageCost),
		sheets:    imagepreview.NewCache(24<<20, func(p *image.RGBA) int64 { return int64(cap(p.Pix)) }),
		tiles: imagepreview.NewCache(64<<20, func(r *raster) int64 {
			// Pixels, a lazily encoded PNG and the Sixel palette indices.
			n := cap(r.pixels.Pix)
			return int64(2*n + n/4 + 4096)
		}),
		photos: imagepreview.NewCache(1<<20, func(b []photo) int64 { return int64(cap(b)*64 + 64) }),
		art:    imagepreview.NewCache(32<<20, func(p *image.NRGBA) int64 { return int64(cap(p.Pix)) }),
	}
}

func pageCost(p *pdfdoc.PageText) int64 {
	n := cap(p.Text)*4 + cap(p.Boxes)*32 + cap(p.Links)*64
	for _, l := range p.Links {
		n += len(l.URL) + cap(l.Boxes)*32
	}
	return int64(n + 128)
}

// Close cancels work and drops retained snapshots and pixels.
func (l *Library) Close() {
	l.documents.Close()
	l.pages.Close()
	l.sheets.Close()
	l.tiles.Close()
	l.photos.Close()
	l.art.Close()
}

var privateID atomic.Uint64

func (l *Library) open(ctx context.Context, src pdfdoc.Source, password string) (*pdfdoc.Document, string, error) {
	// Do not download a huge document just to identify it. A range version,
	// path, length or first-block hash is NOT proof of equal contents.
	if src == nil || src.Size() <= 0 || src.Size() > 8<<20 || password != "" {
		doc, err := pdfdoc.OpenPreview(ctx, src, password)
		return doc, "private:" + strconv.FormatUint(privateID.Add(1), 10), err
	}
	data := make([]byte, src.Size())
	if _, err := io.ReadFull(io.NewSectionReader(src, 0, src.Size()), data); err != nil {
		return nil, "", err
	}
	key := "snapshot:" + imagepreview.ContentKey(data)
	p, err := l.documents.Load(ctx, key, func(ctx context.Context) (*parsed, error) {
		doc, err := pdfdoc.OpenPreview(ctx, bytes.NewReader(data), "")
		if err != nil {
			return nil, err
		}
		defer doc.Close()
		info := doc.Info()
		cost := len(data) + cap(info.Pages)*32 + cap(info.Outline)*48
		for _, entry := range info.Outline {
			cost += len(entry.Title)
		}
		return &parsed{data, doc.Snapshot, int64(cost)}, nil
	})
	if err != nil {
		return nil, "", err
	}
	if !bytes.Equal(p.data, data) {
		doc, err := pdfdoc.OpenPreview(ctx, bytes.NewReader(data), "")
		return doc, "private:" + strconv.FormatUint(privateID.Add(1), 10), err
	}
	return p.snapshot.View(), key, nil
}

// A clean raster depends on the exact parts of pages intersecting it, not
// the layout counter, zoom history, mouse selection or terminal protocol.
func (j *tileJob) rasterKey(content string) string {
	var b strings.Builder
	b.WriteString(content)
	fmt.Fprintf(&b, "/%x/%v/%v/%v/%s", j.scale, j.rect, j.colors.bg, j.colors.edge, j.colors.page.Key())
	for _, p := range j.pages {
		fmt.Fprintf(&b, "/%d:%v", p.page, p.box)
	}
	return b.String()
}

type raster struct {
	pixels  *image.RGBA
	once    sync.Once
	kitty   *tea.TerminalImage
	sixelMu sync.Mutex
	sixel   *tea.TerminalImage
}

func (r *raster) resource(ctx context.Context, protocol tea.ImageProtocol) (*tea.TerminalImage, error) {
	switch protocol {
	case tea.ImageKitty:
		r.once.Do(func() { r.kitty, _ = imagepreview.TerminalResource(r.pixels, tea.ImageKitty) })
		return r.kitty.NewPlacementResource(), nil
	case tea.ImageSixel:
		// Workers can share this raster across panes. A cancelled
		// preparation must not leave the next caller with an empty tile.
		r.sixelMu.Lock()
		defer r.sixelMu.Unlock()
		if r.sixel == nil {
			img, err := tea.NewSixelTile(ctx, r.pixels)
			if err != nil {
				return nil, err
			}
			r.sixel = img
		}
		return r.sixel.NewPlacementResource(), nil
	}
	return nil, nil
}
