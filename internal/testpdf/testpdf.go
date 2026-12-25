// Package testpdf writes small PDF files for tests and benchmarks: pages of
// text in a standard font, links, an outline and page labels.
package testpdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"strings"
)

// Text is a line of text with its baseline at X, Y in points from the
// page's bottom left.
type Text struct {
	X, Y float64
	Size float64
	Line string
}

// Scan returns an image-only PDF with an escaped name, encoded pixels and a
// lost cross-reference table. The reader must recover the page from objects.
func Scan() []byte {
	const pixels = "FF00000000FF>"
	const draw = "q 200 0 0 240 0 0 cm /Scan Do Q"
	return fmt.Appendf(nil, `%%PDF-1.6
1 0 obj <</Type/Catalog/Pages 2 0 R>> endobj
2 0 obj <</Type/Pages/Count 1/Kids[3 0 R]>> endobj
3 0 obj <</Type/Page/Parent 2 0 R/MediaBox[0 0 200 240]/Resources<</XObject<</Sc#61n 4 0 R>>>>/Contents 5 0 R>> endobj
4 0 obj <</Type/XObject/Subtype/Image/Width 2/Height 1/ColorSpace/DeviceRGB/BitsPerComponent 8/Filter/ASCIIHexDecode/Length %d>>
stream
%s
endstream
endobj
5 0 obj <</Length %d>>
stream
%s
endstream
endobj
trailer
<</Root 1 0 R/Size 6>>
startxref
0
%%%%EOF
`, len(pixels), pixels, len(draw), draw)
}

// Pictures writes a PDF of w by h points whose pages are only pictures, like
// scanned paper. It has no text to search or select.
func Pictures(w, h float64, pages ...*image.Gray) []byte {
	var out writer
	out.object(1, func(b *bytes.Buffer) { b.WriteString("<< /Type /Catalog /Pages 2 0 R >>") })
	out.object(2, func(b *bytes.Buffer) {
		b.WriteString("<< /Type /Pages /Kids [")
		for i := range pages {
			fmt.Fprintf(b, "%d 0 R ", 3+3*i)
		}
		fmt.Fprintf(b, "] /Count %d >>", len(pages))
	})
	for i, page := range pages {
		size := page.Bounds().Size()
		var packed bytes.Buffer
		z := zlib.NewWriter(&packed)
		for y := range size.Y {
			start := page.PixOffset(page.Rect.Min.X, page.Rect.Min.Y+y)
			_, _ = z.Write(page.Pix[start : start+size.X])
		}
		_ = z.Close()
		num := 3 + 3*i
		out.object(num, func(b *bytes.Buffer) {
			fmt.Fprintf(b, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %g %g] /Resources << /XObject << /Scan %d 0 R >> >> /Contents %d 0 R >>", w, h, num+2, num+1)
		})
		content := fmt.Sprintf("q %g 0 0 %g 0 0 cm /Scan Do Q", w, h)
		out.object(num+1, func(b *bytes.Buffer) {
			fmt.Fprintf(b, "<< /Length %d >>\nstream\n%s\nendstream", len(content), content)
		})
		out.object(num+2, func(b *bytes.Buffer) {
			fmt.Fprintf(b, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream",
				size.X, size.Y, packed.Len(), packed.Bytes())
		})
	}
	return out.finish(0)
}

// Link is a clickable rectangle in points from the page's bottom left. It
// goes to page Page at height Y, or to URL when URL is set.
type Link struct {
	X0, Y0, X1, Y1 float64
	Page           int
	Y              float64
	URL            string
}

// Page is one page of a document.
type Page struct {
	W, H   float64
	Rotate int
	Texts  []Text
	Links  []Link
	// Fill draws a filled rectangle in red, green and blue from 0 to 1.
	Fill *[7]float64 // x, y, w, h, r, g, b
}

// Entry is one entry of the outline.
type Entry struct {
	Title string
	Page  int
}

// Document is the content of a PDF file.
type Document struct {
	Title   string
	Pages   []Page
	Outline []Entry
	// Labels starts roman page numbers at page 0 and decimal ones at
	// Labels, when Labels is above zero.
	Labels int
}

// Lines returns a page of the given size with text lines from the top.
func Lines(w, h float64, lines ...string) Page {
	p := Page{W: w, H: h}
	for i, line := range lines {
		p.Texts = append(p.Texts, Text{X: 40, Y: h - 50 - float64(i)*16, Size: 12, Line: line})
	}
	return p
}

// Book returns n Letter pages, each with a heading and lines of words,
// and an outline entry for every tenth page.
func Book(n int) Document {
	d := Document{Title: "Test book"}
	for i := range n {
		lines := []string{fmt.Sprintf("Chapter %d", i+1)}
		for l := range 40 {
			lines = append(lines, fmt.Sprintf("Line %d of page %d: the quick brown fox jumps over the lazy dog.", l+1, i+1))
		}
		d.Pages = append(d.Pages, Lines(612, 792, lines...))
		if i%10 == 0 {
			d.Outline = append(d.Outline, Entry{Title: fmt.Sprintf("Chapter %d", i+1), Page: i})
		}
	}
	return d
}

// Bytes writes the document as a PDF file.
func (d Document) Bytes() []byte {
	var w writer
	n := len(d.Pages)
	// Object numbers: 1 catalog, 2 pages, 3 font, 4 outline root, then for
	// each page its page object and content stream, then annotations and
	// outline entries.
	pageObj := func(i int) int { return 5 + 2*i }
	next := 5 + 2*n
	annots := make([][]int, n)
	type annot struct {
		num  int
		body string
	}
	var annotObjs []annot
	for i, p := range d.Pages {
		for _, l := range p.Links {
			body := fmt.Sprintf("<< /Type /Annot /Subtype /Link /Rect [%g %g %g %g] /Border [0 0 0] ", l.X0, l.Y0, l.X1, l.Y1)
			if l.URL != "" {
				body += "/A << /S /URI /URI " + literal(l.URL) + " >> >>"
			} else {
				body += fmt.Sprintf("/Dest [%d 0 R /XYZ 0 %g 0] >>", pageObj(l.Page), l.Y)
			}
			annots[i] = append(annots[i], next)
			annotObjs = append(annotObjs, annot{next, body})
			next++
		}
	}
	outlineFirst := next
	w.object(1, func(b *bytes.Buffer) {
		b.WriteString("<< /Type /Catalog /Pages 2 0 R")
		if len(d.Outline) > 0 {
			b.WriteString(" /Outlines 4 0 R /PageMode /UseOutlines")
		}
		if d.Labels > 0 {
			fmt.Fprintf(b, " /PageLabels << /Nums [0 << /S /r >> %d << /S /D >>] >>", d.Labels)
		}
		b.WriteString(" >>")
	})
	w.object(2, func(b *bytes.Buffer) {
		b.WriteString("<< /Type /Pages /Kids [")
		for i := range n {
			fmt.Fprintf(b, "%d 0 R ", pageObj(i))
		}
		fmt.Fprintf(b, "] /Count %d >>", n)
	})
	w.object(3, func(b *bytes.Buffer) {
		b.WriteString("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	})
	w.object(4, func(b *bytes.Buffer) {
		if len(d.Outline) == 0 {
			b.WriteString("<< /Type /Outlines /Count 0 >>")
			return
		}
		fmt.Fprintf(b, "<< /Type /Outlines /First %d 0 R /Last %d 0 R /Count %d >>", outlineFirst, outlineFirst+len(d.Outline)-1, len(d.Outline))
	})
	for i, p := range d.Pages {
		var content bytes.Buffer
		if p.Fill != nil {
			f := p.Fill
			fmt.Fprintf(&content, "%g %g %g rg %g %g %g %g re f\n", f[4], f[5], f[6], f[0], f[1], f[2], f[3])
		}
		content.WriteString("0 g\n")
		for _, t := range p.Texts {
			size := t.Size
			if size <= 0 {
				size = 12
			}
			fmt.Fprintf(&content, "BT /F1 %g Tf %g %g Td %s Tj ET\n", size, t.X, t.Y, literal(t.Line))
		}
		w.object(pageObj(i), func(b *bytes.Buffer) {
			fmt.Fprintf(b, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %g %g] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R",
				p.W, p.H, pageObj(i)+1)
			if p.Rotate != 0 {
				fmt.Fprintf(b, " /Rotate %d", p.Rotate)
			}
			if len(annots[i]) > 0 {
				b.WriteString(" /Annots [")
				for _, a := range annots[i] {
					fmt.Fprintf(b, "%d 0 R ", a)
				}
				b.WriteString("]")
			}
			b.WriteString(" >>")
		})
		w.object(pageObj(i)+1, func(b *bytes.Buffer) {
			fmt.Fprintf(b, "<< /Length %d >>\nstream\n%s\nendstream", content.Len(), content.Bytes())
		})
	}
	for _, a := range annotObjs {
		w.object(a.num, func(b *bytes.Buffer) { b.WriteString(a.body) })
	}
	for i, e := range d.Outline {
		num := outlineFirst + i
		w.object(num, func(b *bytes.Buffer) {
			fmt.Fprintf(b, "<< /Title %s /Parent 4 0 R /Dest [%d 0 R /Fit]", literal(e.Title), pageObj(e.Page))
			if i > 0 {
				fmt.Fprintf(b, " /Prev %d 0 R", num-1)
			}
			if i < len(d.Outline)-1 {
				fmt.Fprintf(b, " /Next %d 0 R", num+1)
			}
			b.WriteString(" >>")
		})
	}
	info := 0
	if d.Title != "" {
		info = outlineFirst + len(d.Outline)
		w.object(info, func(b *bytes.Buffer) { fmt.Fprintf(b, "<< /Title %s >>", literal(d.Title)) })
	}
	return w.finish(info)
}

// literal writes s as a PDF string.
func literal(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`, "\r", `\r`, "\n", `\n`)
	return "(" + r.Replace(s) + ")"
}

type writer struct {
	buf     bytes.Buffer
	offsets map[int]int
	max     int
}

func (w *writer) object(num int, body func(*bytes.Buffer)) {
	if w.buf.Len() == 0 {
		w.buf.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
		w.offsets = make(map[int]int)
	}
	w.offsets[num] = w.buf.Len()
	w.max = max(w.max, num)
	fmt.Fprintf(&w.buf, "%d 0 obj\n", num)
	body(&w.buf)
	w.buf.WriteString("\nendobj\n")
}

func (w *writer) finish(info int) []byte {
	xref := w.buf.Len()
	fmt.Fprintf(&w.buf, "xref\n0 %d\n0000000000 65535 f \n", w.max+1)
	for i := 1; i <= w.max; i++ {
		if off, ok := w.offsets[i]; ok {
			fmt.Fprintf(&w.buf, "%010d 00000 n \n", off)
		} else {
			w.buf.WriteString("0000000000 65535 f \n")
		}
	}
	fmt.Fprintf(&w.buf, "trailer\n<< /Size %d /Root 1 0 R", w.max+1)
	if info > 0 {
		fmt.Fprintf(&w.buf, " /Info %d 0 R", info)
	}
	fmt.Fprintf(&w.buf, " >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return w.buf.Bytes()
}
