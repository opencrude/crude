package pdfdoc

import (
	"bytes"
	"context"
	"errors"
	"image"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/internal/testpdf"
)

type memSource struct{ *bytes.Reader }

func (m memSource) Size() int64 { return m.Reader.Size() }

func source(b []byte) Source { return memSource{bytes.NewReader(b)} }

func open(t testing.TB, d testpdf.Document) *Document {
	t.Helper()
	doc, err := Open(context.Background(), source(d.Bytes()), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(doc.Close)
	return doc
}

func sample() testpdf.Document {
	d := testpdf.Document{Title: "Sample (one)", Labels: 2}
	first := testpdf.Lines(612, 792, "Hello PDF world", "second line here")
	first.Links = []testpdf.Link{
		{X0: 40, Y0: 700, X1: 200, Y1: 760, Page: 2, Y: 500},
		{X0: 300, Y0: 100, X1: 500, Y1: 140, URL: "https://example.com/doc"},
	}
	first.Fill = &[7]float64{0, 0, 100, 100, 1, 0, 0}
	wide := testpdf.Lines(842, 595, "Landscape page")
	rotated := testpdf.Lines(612, 792, "Rotated page")
	rotated.Rotate = 90
	d.Pages = []testpdf.Page{first, wide, rotated}
	d.Outline = []testpdf.Entry{{Title: "Start", Page: 0}, {Title: "Turned", Page: 2}}
	return d
}

func TestOpenReadsPagesOutlineAndLabels(t *testing.T) {
	doc := open(t, sample())
	info := doc.Info()
	if info.Title != "Sample (one)" {
		t.Errorf("title = %q", info.Title)
	}
	want := []Page{{612, 792, "i"}, {842, 595, "ii"}, {792, 612, "1"}}
	if len(info.Pages) != len(want) {
		t.Fatalf("pages = %d", len(info.Pages))
	}
	for i, p := range info.Pages {
		if p != want[i] {
			t.Errorf("page %d = %+v, want %+v", i, p, want[i])
		}
	}
	if len(info.Outline) != 2 || info.Outline[0].Title != "Start" || info.Outline[1].Page != 2 || info.Outline[1].Depth != 0 {
		t.Errorf("outline = %+v", info.Outline)
	}
}

func TestRenderDrawsPageContent(t *testing.T) {
	doc := open(t, sample())
	// Page 0 at scale 1: the red square sits at the bottom left, 100 points.
	dst := image.NewRGBA(image.Rect(0, 0, 612, 792))
	if err := doc.Render(context.Background(), 0, 1, dst.Bounds(), dst, image.Point{}); err != nil {
		t.Fatal(err)
	}
	if c := dst.RGBAAt(50, 742); c.R < 200 || c.G > 50 || c.B > 50 || c.A != 255 {
		t.Errorf("square pixel = %+v", c)
	}
	if c := dst.RGBAAt(300, 400); c.R != 255 || c.G != 255 || c.B != 255 {
		t.Errorf("paper pixel = %+v", c)
	}
	// A clip renders only that part, at an offset in dst.
	part := image.NewRGBA(image.Rect(0, 0, 60, 60))
	if err := doc.Render(context.Background(), 0, 2, image.Rect(20, 1400, 80, 1460), part, image.Point{}); err != nil {
		t.Fatal(err)
	}
	if c := part.RGBAAt(30, 30); c.R < 200 || c.G > 50 {
		t.Errorf("clipped square pixel = %+v", c)
	}
}

func TestTextHasBoxesAndLinks(t *testing.T) {
	doc := open(t, sample())
	text, err := doc.Text(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(text.Text) != len(text.Boxes) {
		t.Fatalf("text %d runes, %d boxes", len(text.Text), len(text.Boxes))
	}
	s := string(text.Text)
	at := strings.Index(s, "PDF")
	if at < 0 {
		t.Fatalf("text = %q", s)
	}
	at = len([]rune(s[:at]))
	box := text.Boxes[at]
	// The first line's baseline is 50 points below the top, size 12.
	if box.Empty() || box.Y1 < 38 || box.Y0 > 52 || box.X0 < 40 {
		t.Errorf("box of P = %+v", box)
	}
	if len(text.Links) != 2 {
		t.Fatalf("links = %+v", text.Links)
	}
	var page, web *Link
	for i := range text.Links {
		if text.Links[i].URL != "" {
			web = &text.Links[i]
		} else {
			page = &text.Links[i]
		}
	}
	if page == nil || page.Page != 2 || len(page.Boxes) == 0 || !page.Boxes[0].Contains(100, 60) {
		t.Errorf("page link = %+v", page)
	}
	if web == nil || web.URL != "https://example.com/doc" || web.Page != -1 || !web.Boxes[0].Contains(400, 670) {
		t.Errorf("web link = %+v", web)
	}
}

func TestRotatedPageTextBoxes(t *testing.T) {
	doc := open(t, sample())
	text, err := doc.Text(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text.Text), "Rotated page") {
		t.Fatalf("text = %q", string(text.Text))
	}
	// Turned clockwise, the line now runs down the page's right side.
	b := text.Boxes[0]
	if b.X0 < 792-60 || b.Y0 < 30 || b.Y1 > 120 {
		t.Errorf("box of R on the turned page = %+v", b)
	}
}

func TestPlainIsCached(t *testing.T) {
	doc := open(t, testpdf.Book(3))
	a, err := doc.Plain(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a, "Line 40 of page 2") {
		t.Fatalf("plain = %q", a)
	}
	b, err := doc.Plain(context.Background(), 1)
	if err != nil || a != b {
		t.Fatalf("second read = %q %v", b, err)
	}
}

func TestPasswordProtected(t *testing.T) {
	data, err := os.ReadFile("testdata/locked.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), source(data), ""); !errors.Is(err, ErrPassword) {
		t.Fatalf("no password: %v", err)
	}
	if _, err := Open(context.Background(), source(data), "wrong"); !errors.Is(err, ErrPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	doc, err := Open(context.Background(), source(data), "crude")
	if err != nil {
		t.Fatalf("right password: %v", err)
	}
	defer doc.Close()
	text, err := doc.Plain(context.Background(), 0)
	if err != nil || !strings.Contains(text, "Locked page") {
		t.Fatalf("text = %q %v", text, err)
	}
}

func TestDamagedFile(t *testing.T) {
	_, err := Open(context.Background(), source([]byte("not a pdf at all")), "")
	if !errors.Is(err, ErrDamaged) {
		t.Fatalf("err = %v", err)
	}
	data := sample().Bytes()
	_, err = Open(context.Background(), source(data[:len(data)/3]), "")
	if err != nil && !errors.Is(err, ErrDamaged) {
		t.Fatalf("cut file err = %v", err)
	}
}

func TestClosedDocument(t *testing.T) {
	doc, err := Open(context.Background(), source(sample().Bytes()), "")
	if err != nil {
		t.Fatal(err)
	}
	doc.Close()
	if _, err := doc.Text(context.Background(), 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
}

func TestConcurrentUse(t *testing.T) {
	var docs []*Document
	for range 8 {
		docs = append(docs, open(t, testpdf.Book(4)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i, doc := range docs {
		for page := range 4 {
			wg.Go(func() {
				dst := image.NewRGBA(image.Rect(0, 0, 100, 100))
				if err := doc.Render(ctx, page, 0.5, dst.Bounds(), dst, image.Point{}); err != nil {
					errs <- err
				}
				if _, err := doc.Plain(ctx, page); err != nil {
					errs <- err
				}
				_ = i
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestCancelledContext(t *testing.T) {
	doc := open(t, sample())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dst := image.NewRGBA(image.Rect(0, 0, 10, 10))
	if err := doc.Render(ctx, 0, 1, dst.Bounds(), dst, image.Point{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func BenchmarkRenderTile(b *testing.B) {
	doc := open(b, testpdf.Book(50))
	dst := image.NewRGBA(image.Rect(0, 0, 1200, 400))
	ctx := context.Background()
	b.ResetTimer()
	for i := range b.N {
		if err := doc.Render(ctx, i%50, 1.5, image.Rect(0, 400, 1200, 800), dst, image.Point{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOpenLargeDocument(b *testing.B) {
	data := testpdf.Book(2000).Bytes()
	ctx := context.Background()
	// b.Loop does not run a separate calibration pass. Keep one-time
	// PDFium startup out of the per-document measurement.
	warm, err := Open(ctx, source(data), "")
	if err != nil {
		b.Fatal(err)
	}
	warm.Close()
	for b.Loop() {
		doc, err := Open(ctx, source(data), "")
		if err != nil {
			b.Fatal(err)
		}
		doc.Close()
	}
}

// Measure an actual sequential open and first paint, with compiled code
// already available. A new snapshot on every iteration rules out a tile hit.
func BenchmarkOpenFirstTile(b *testing.B) {
	data := testpdf.Book(2000).Bytes()
	dst := image.NewRGBA(image.Rect(0, 0, 600, 300))
	render := func() {
		doc, err := OpenPreview(b.Context(), source(data), "")
		if err != nil {
			b.Fatal(err)
		}
		defer doc.Close()
		if err := doc.Render(b.Context(), 0, 1, dst.Bounds(), dst, image.Point{}); err != nil {
			b.Fatal(err)
		}
	}
	render()
	b.ReportAllocs()
	for b.Loop() {
		render()
	}
}

func BenchmarkPageText(b *testing.B) {
	doc := open(b, testpdf.Book(50))
	ctx := context.Background()
	b.ResetTimer()
	for i := range b.N {
		if _, err := doc.Text(ctx, i%50); err != nil {
			b.Fatal(err)
		}
	}
}
