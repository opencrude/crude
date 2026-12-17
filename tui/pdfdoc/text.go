package pdfdoc

import (
	"context"
	"errors"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
)

// Limits for one page's text and links.
const (
	maxPageChars = 1 << 20
	maxPageLinks = 4000
)

// Box is a rectangle on a page in points, from the page's top left as the
// page shows. A zero Box marks a character without a place, such as a line
// break that PDFium adds between lines.
type Box struct{ X0, Y0, X1, Y1 float64 }

// Empty reports a box without area.
func (b Box) Empty() bool { return b.X1 <= b.X0 || b.Y1 <= b.Y0 }

// Union returns the smallest box around b and o.
func (b Box) Union(o Box) Box {
	if b.Empty() {
		return o
	}
	if o.Empty() {
		return b
	}
	return Box{min(b.X0, o.X0), min(b.Y0, o.Y0), max(b.X1, o.X1), max(b.Y1, o.Y1)}
}

// Contains reports whether the point is in b.
func (b Box) Contains(x, y float64) bool { return x >= b.X0 && x < b.X1 && y >= b.Y0 && y < b.Y1 }

// Link is a part of a page that goes somewhere: a place in the document
// (Page is its index and Y its height from the page's top in points, or -1)
// or a web address (Page is -1 and URL is set).
type Link struct {
	Boxes []Box
	Page  int
	Y     float64
	URL   string
}

// PageText is a page's text in reading order with the box of each rune.
// PDFium puts a line break ("\r\n") between lines. Text and Boxes have the
// same length and never change.
type PageText struct {
	Text  []rune
	Boxes []Box
	Links []Link
}

// matrix maps page coordinates to points from the page's top left.
type matrix struct{ a, b, c, d, e, f float64 }

func (m matrix) apply(x, y float64) (float64, float64) {
	return m.a*x + m.c*y + m.e, m.b*x + m.d*y + m.f
}

// box maps a rectangle in page coordinates.
func (m matrix) box(left, top, right, bottom float64) Box {
	x0, y0 := m.apply(left, top)
	x1, y1 := m.apply(right, bottom)
	return Box{min(x0, x1), min(y0, y1), max(x0, x1), max(y0, y1)}
}

// pageMatrix measures how PDFium places the page's coordinates, which
// accounts for its rotation and crop box. Device units are hundredths of a
// point so integer results stay precise.
func pageMatrix(inst *instance, doc references.FPDF_DOCUMENT, index int) (matrix, error) {
	size, err := inst.api.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{Document: doc, Index: index})
	if err != nil {
		return matrix{}, err
	}
	const k = 100
	page := requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: index}}
	at := func(x, y float64) (float64, float64, error) {
		r, err := inst.api.FPDF_PageToDevice(&requests.FPDF_PageToDevice{Page: page,
			SizeX: int(float64(size.Size.Width) * k), SizeY: int(float64(size.Size.Height) * k),
			Rotate: enums.FPDF_PAGE_ROTATION_NONE, PageX: x, PageY: y})
		if err != nil {
			return 0, 0, err
		}
		return float64(r.DeviceX) / k, float64(r.DeviceY) / k, nil
	}
	const span = 1000
	x0, y0, err := at(0, 0)
	if err != nil {
		return matrix{}, err
	}
	x1, y1, err := at(span, 0)
	if err != nil {
		return matrix{}, err
	}
	x2, y2, err := at(0, span)
	if err != nil {
		return matrix{}, err
	}
	return matrix{a: (x1 - x0) / span, b: (y1 - y0) / span, c: (x2 - x0) / span, d: (y2 - y0) / span, e: x0, f: y0}, nil
}

// Text reads a page's text, the box of each character and the page's links.
func (d *Document) Text(ctx context.Context, page int) (*PageText, error) {
	if page < 0 || page >= len(d.info.Pages) {
		return nil, errors.New("no such page")
	}
	var out *PageText
	err := d.with(ctx, func(inst *instance, od *openDoc) error {
		ref := pageRef(od, page)
		m, err := pageMatrix(inst, od.handle, page)
		if err != nil {
			return err
		}
		tp, err := inst.api.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: ref})
		if err != nil {
			return err
		}
		defer func() { _, _ = inst.api.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage}) }()
		runes, index, err := pageRunes(inst, tp.TextPage)
		if err != nil {
			return err
		}
		d.keepPlain(page, string(runes))
		out = &PageText{Text: runes, Boxes: make([]Box, len(runes))}
		for i, r := range runes {
			if i%256 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			if r == '\r' || r == '\n' {
				continue
			}
			box, err := inst.api.FPDFText_GetLooseCharBox(&requests.FPDFText_GetLooseCharBox{TextPage: tp.TextPage, Index: index[i]})
			if err != nil {
				continue
			}
			rect := box.Rect
			out.Boxes[i] = m.box(float64(rect.Left), float64(rect.Top), float64(rect.Right), float64(rect.Bottom))
		}
		out.Links = pageLinks(inst, od.handle, ref, tp.TextPage, m, len(d.info.Pages))
		return nil
	})
	return out, err
}

// Plain returns a page's text without boxes, as Text has it. It is fast and
// kept, so a search reads each page once.
func (d *Document) Plain(ctx context.Context, page int) (string, error) {
	if page < 0 || page >= len(d.info.Pages) {
		return "", errors.New("no such page")
	}
	d.mu.Lock()
	text, ok := d.plain[page]
	d.mu.Unlock()
	if ok {
		return text, nil
	}
	err := d.with(ctx, func(inst *instance, od *openDoc) error {
		tp, err := inst.api.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: pageRef(od, page)})
		if err != nil {
			return err
		}
		defer func() { _, _ = inst.api.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage}) }()
		runes, _, err := pageRunes(inst, tp.TextPage)
		if err != nil {
			return err
		}
		text = string(runes)
		return nil
	})
	if err != nil {
		return "", err
	}
	d.keepPlain(page, text)
	return text, nil
}

func (d *Document) keepPlain(page int, text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.plain[page]; ok || d.size+len(text) > maxPlainBytes {
		return
	}
	d.plain[page] = text
	d.size += len(text)
}

// pageRunes reads the text page's characters and, for each rune, the index
// of the PDFium character that it came from. PDFium counts UTF-16 units, so
// a rune outside the Basic Multilingual Plane spans two characters.
func pageRunes(inst *instance, tp references.FPDF_TEXTPAGE) ([]rune, []int, error) {
	count, err := inst.api.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: tp})
	if err != nil {
		return nil, nil, err
	}
	n := min(count.Count, maxPageChars)
	if n <= 0 {
		return nil, nil, nil
	}
	text, err := inst.api.FPDFText_GetText(&requests.FPDFText_GetText{TextPage: tp, Count: n})
	if err != nil {
		return nil, nil, err
	}
	runes := []rune(text.Text)
	units := 0
	for _, r := range runes {
		units += utf16.RuneLen(r)
	}
	index := make([]int, len(runes))
	if units == n {
		at := 0
		for i, r := range runes {
			index[i] = at
			at += utf16.RuneLen(r)
		}
		return clean(runes), index, nil
	}
	// The text and the characters disagree; read each character instead.
	runes = runes[:0]
	index = index[:0]
	for i := range n {
		u, err := inst.api.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: tp, Index: i})
		if err != nil {
			return nil, nil, err
		}
		r := rune(u.Unicode)
		if r == 0 || !utf8.ValidRune(r) {
			r = utf8.RuneError
		}
		runes = append(runes, r)
		index = append(index, i)
	}
	return clean(runes), index, nil
}

// clean replaces control characters other than line breaks with spaces, so
// copied text and search never see them.
func clean(runes []rune) []rune {
	for i, r := range runes {
		if r < 0x20 && r != '\r' && r != '\n' || r >= 0x7f && r < 0xa0 || r == 0xfffe || r == 0xffff {
			runes[i] = ' '
		}
	}
	return runes
}

// pageLinks reads the link annotations of a page and the web addresses that
// PDFium finds in its text.
func pageLinks(inst *instance, doc references.FPDF_DOCUMENT, page requests.Page, tp references.FPDF_TEXTPAGE, m matrix, pages int) []Link {
	var out []Link
	start := 0
	for range maxPageLinks {
		res, err := inst.api.FPDFLink_Enumerate(&requests.FPDFLink_Enumerate{Page: page, StartPos: start})
		if err != nil || res.Link == nil || res.NextStartPos == nil || *res.NextStartPos <= start {
			break
		}
		start = *res.NextStartPos
		rect, err := inst.api.FPDFLink_GetAnnotRect(&requests.FPDFLink_GetAnnotRect{Link: *res.Link})
		if err != nil || rect.Rect == nil {
			continue
		}
		box := m.box(float64(rect.Rect.Left), float64(rect.Rect.Top), float64(rect.Rect.Right), float64(rect.Rect.Bottom))
		if box.Empty() {
			continue
		}
		link := Link{Boxes: []Box{box}, Page: -1, Y: -1}
		if dest, err := inst.api.FPDFLink_GetDest(&requests.FPDFLink_GetDest{Document: doc, Link: *res.Link}); err == nil && dest.Dest != nil {
			link.Page, link.Y = destPlace(inst, doc, *dest.Dest, pages)
		} else if action, err := inst.api.FPDFLink_GetAction(&requests.FPDFLink_GetAction{Link: *res.Link}); err == nil && action.Action != nil {
			if kind, err := inst.api.FPDFAction_GetType(&requests.FPDFAction_GetType{Action: *action.Action}); err == nil {
				switch kind.Type {
				case enums.FPDF_ACTION_ACTION_GOTO:
					if dest := actionDest(inst, doc, *action.Action); dest != nil {
						link.Page, link.Y = destPlace(inst, doc, *dest, pages)
					}
				case enums.FPDF_ACTION_ACTION_URI:
					if uri, err := inst.api.FPDFAction_GetURIPath(&requests.FPDFAction_GetURIPath{Document: doc, Action: *action.Action}); err == nil && uri.URIPath != nil {
						link.URL = *uri.URIPath
					}
				}
			}
		}
		if link.Page >= 0 || link.URL != "" {
			out = append(out, link)
		}
	}
	web, err := inst.api.FPDFLink_LoadWebLinks(&requests.FPDFLink_LoadWebLinks{TextPage: tp})
	if err != nil {
		return out
	}
	defer func() {
		_, _ = inst.api.FPDFLink_CloseWebLinks(&requests.FPDFLink_CloseWebLinks{PageLink: web.PageLink})
	}()
	count, err := inst.api.FPDFLink_CountWebLinks(&requests.FPDFLink_CountWebLinks{PageLink: web.PageLink})
	if err != nil {
		return out
	}
	for i := 0; i < min(maxPageLinks, count.Count) && len(out) < maxPageLinks; i++ {
		url, err := inst.api.FPDFLink_GetURL(&requests.FPDFLink_GetURL{PageLink: web.PageLink, Index: i})
		if err != nil || url.URL == "" {
			continue
		}
		rects, err := inst.api.FPDFLink_CountRects(&requests.FPDFLink_CountRects{PageLink: web.PageLink, Index: i})
		if err != nil {
			continue
		}
		link := Link{Page: -1, Y: -1, URL: url.URL}
		for j := 0; j < min(rects.Count, 64); j++ {
			r, err := inst.api.FPDFLink_GetRect(&requests.FPDFLink_GetRect{PageLink: web.PageLink, Index: i, RectIndex: j})
			if err != nil {
				continue
			}
			if box := m.box(r.Left, r.Top, r.Right, r.Bottom); !box.Empty() {
				link.Boxes = append(link.Boxes, box)
			}
		}
		if len(link.Boxes) > 0 {
			out = append(out, link)
		}
	}
	return out
}
