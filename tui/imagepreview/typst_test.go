package imagepreview

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestFitTypstInlineMathFitsOneRow(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // Rendering must work without host commands.
	got, err := FitTypst(context.Background(), `$x^2 + y_i$`, TypstOptions{}, FitOptions{MaxCols: 40, MaxRows: 4, CellWidth: 9, CellHeight: 18, Protocol: tea.ImageNone, Ink: color.White})
	if err != nil {
		t.Fatal(err)
	}
	if got.Rows != 1 || got.Baseline != 0 || got.Cols < 3 || got.Cols > 9 {
		t.Fatalf("$x^2 + y_i$ takes %d×%d cells, baseline %d; want one row of 3 to 9 columns", got.Cols, got.Rows, got.Baseline)
	}
	if !inked(got) {
		t.Fatal("the part drew no pixels")
	}
}

func TestFitTypstFractionKeepsTheLineBaseline(t *testing.T) {
	got, err := FitTypst(context.Background(), `$display((a+b)/sqrt(c))$`, TypstOptions{}, FitOptions{MaxCols: 40, MaxRows: 4, CellWidth: 9, CellHeight: 18, Protocol: tea.ImageKitty})
	if err != nil {
		t.Fatal(err)
	}
	// The numerator is above the line and the denominator below it, so the
	// baseline is a middle row, not the numerator's.
	if got.Rows < 2 || got.Baseline < 1 || got.Baseline >= got.Rows || got.Resource == nil {
		t.Fatalf("fraction: %d rows, baseline %d, resource %v", got.Rows, got.Baseline, got.Resource != nil)
	}
}

func TestFitTypstDrawsABlockWithThePreamble(t *testing.T) {
	part := TypstOptions{Display: true, Preamble: "#let total = $sum_(i=1)^n i$\n#set page(paper: \"a4\")"}
	got, err := FitTypst(context.Background(), "#figure(table(columns: 2, [a], [b], [c], total))", part, FitOptions{MaxCols: 60, MaxRows: 12, CellWidth: 9, CellHeight: 18, Ink: color.Black})
	if err != nil {
		t.Fatal(err)
	}
	// The preamble's A4 page must not make the picture a page: the table is
	// a few rows high.
	if got.Rows < 2 || got.Rows > 8 || !inked(got) {
		t.Fatalf("figure takes %d×%d cells, inked %v", got.Cols, got.Rows, inked(got))
	}
	if path := os.Getenv("CRUDE_TYPST_PNG"); path != "" {
		f, _ := os.Create(path)
		_ = png.Encode(f, got.Pixels)
		_ = f.Close()
	}
}

func TestFitTypstReportsCompileErrors(t *testing.T) {
	_, err := FitTypst(context.Background(), `#notavariable`, TypstOptions{}, FitOptions{MaxCols: 40, MaxRows: 2})
	var typstErr *TypstError
	if !errors.As(err, &typstErr) || typstErr.Message == "" {
		t.Fatalf("FitTypst = %v, want a TypstError with the compiler's message", err)
	}
}

func TestFitTypstKeepsDescenders(t *testing.T) {
	svg, ascent, err := (*Sources)(nil).typstSVG(context.Background(), typstDocument("gyp", TypstOptions{}, nil, 0), nil)
	if err != nil {
		t.Fatal(err)
	}
	if ascent <= 0.5 || ascent >= 0.95 || len(svg) == 0 {
		t.Fatalf("gyp has its baseline at %.2f of its height; want room for the descenders below it", ascent)
	}
}

func TestFitTypstReadsNoFiles(t *testing.T) {
	_, err := FitTypst(context.Background(), `#image("/etc/passwd")`, TypstOptions{}, FitOptions{MaxCols: 40, MaxRows: 2})
	if _, ok := errors.AsType[*TypstError](err); !ok {
		t.Fatalf("FitTypst = %v, want a TypstError for a file read", err)
	}
}

func TestFitTypstDrawsWithoutABrokenPreamble(t *testing.T) {
	fitted, err := FitTypst(context.Background(), "$x$", TypstOptions{Preamble: "#set nothing(at: all)"}, FitOptions{MaxCols: 20, MaxRows: 2, CellWidth: 9, CellHeight: 18, Protocol: tea.ImageKitty})
	if err != nil || fitted.Cols == 0 {
		t.Fatalf("FitTypst: %v %+v", err, fitted)
	}
}

func TestTypstChargedIEEEOffline(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for patch := range 5 {
		src := fmt.Sprintf(`#import "@preview/charged-ieee:0.1.%d": ieee
#show: ieee.with(title: [Preview], authors: ((name: "Ada"),))
= Results
The result is $x^2$.`, patch)
		got, err := FitTypst(t.Context(), src, TypstOptions{Display: true}, FitOptions{MaxCols: 100, MaxRows: 50, CellWidth: 10, CellHeight: 20, Ink: color.Black})
		if err != nil || !inked(got) {
			t.Fatalf("charged-ieee 0.1.%d: %v", patch, err)
		}
		if got.Rows > 20 || got.Cols < 75 {
			t.Fatalf("charged-ieee 0.1.%d: title and two lines take %d×%d cells; empty paper shrank the preview", patch, got.Cols, got.Rows)
		}
	}
}

// Exercise the imports promised by the package pins, not just the archives
// that happen to be present in the binary. No registry or project callbacks
// can fill in missing dependencies.
func TestTypstOfflinePackagePins(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles each pinned Typst package")
	}
	pins, err := os.ReadFile("../../tools/typstcodec/packages.sha256")
	if err != nil {
		t.Fatal(err)
	}
	archives, err := bundledTypstPackages.ReadDir("typstpackages")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(pins)), "\n")
	if len(lines) != len(archives) {
		t.Fatalf("%d pinned packages, %d embedded archives", len(lines), len(archives))
	}
	cache := NewSources()
	defer cache.Close()
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != archives[i].Name() {
			t.Fatalf("pin %q does not match embedded archive %q", line, archives[i].Name())
		}
		name := strings.TrimSuffix(fields[1], ".tar.gz")
		sep := strings.LastIndexByte(name, '-')
		if sep < 1 {
			t.Fatalf("missing package version in %q", name)
		}
		spec := "@preview/" + name[:sep] + ":" + name[sep+1:]
		t.Run(spec, func(t *testing.T) {
			doc := fmt.Sprintf("#import %q as pkg\nOffline", spec)
			if svg, _, err := cache.typstSVG(t.Context(), doc, nil); err != nil || len(svg) == 0 {
				t.Fatalf("offline import: %v", err)
			}
		})
	}
}

const offlinePlot = `#import "@preview/lilaq:0.6.0" as lq
#lq.diagram(lq.plot((0,1,2), (1,3,2)))`

func TestTypstLineArtOnDarkBackground(t *testing.T) {
	cache := NewSources()
	defer cache.Close()
	for _, tc := range []struct {
		src             string
		dark, lightLine bool
	}{
		{`#line(length: 40pt, stroke: 2pt + black)`, true, true},
		{`#line(length: 40pt, stroke: 2pt + black)`, false, false},
		{"#set page(fill: white)\n#line(length: 40pt, stroke: 2pt + black)", true, false},
		{`#line(length: 40pt, stroke: 2pt + red)`, true, false},
	} {
		got, err := FitTypst(t.Context(), tc.src, TypstOptions{Display: true},
			FitOptions{MaxCols: 45, MaxRows: 10, Ink: color.White, Dark: tc.dark, Protocol: tea.ImageNone, Sources: cache})
		if err != nil || got.Pixels == nil {
			t.Fatalf("line: %v", err)
		}
		var light, other int
		pixels := got.Pixels.Pix
		for i := 0; i < len(pixels); i += 4 {
			if pixels[i+3] < 128 {
				continue
			}
			if min(pixels[i], pixels[i+1], pixels[i+2]) > 200 {
				light++
			} else {
				other++
			}
		}
		if tc.lightLine && (light == 0 || other != 0) || !tc.lightLine && other == 0 {
			t.Errorf("%s dark=%v: %d light, %d other", tc.src, tc.dark, light, other)
		}
	}
}

// Each edit requires a new compiler instance. Warm the engine and archive
// cache, but deliberately bypass the final vector and pixel caches.
func BenchmarkTypstOfflinePlot(b *testing.B) {
	cache := NewSources()
	defer cache.Close()
	src := typstDocument(offlinePlot, TypstOptions{Display: true}, color.Black, 512)
	draw := func() {
		if svg, _, err := cache.typstSVG(b.Context(), src, nil); err != nil || len(svg) == 0 {
			b.Fatal(err)
		}
	}
	draw()
	for b.Loop() {
		draw()
	}
}

func TestTypstOfflineExamples(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	cache := NewSources()
	defer cache.Close()
	cache.asOf = time.Date(2026, 12, 31, 23, 45, 0, 0, time.FixedZone("west", -5*3600))
	for _, src := range []string{
		`#import "@preview/fletcher:0.6.0": diagram, node, edge
#diagram(node((0,0),[Start]),edge("->"),node((1,0),[End]))`,
		`#import "@preview/cetz:0.3.4"
#cetz.canvas({import cetz.draw: *; circle((0,0),radius:1,fill:blue)})`,
		offlinePlot,
		`#import "@preview/touying:0.8.1": *
#import themes.simple: *
#show: simple-theme.with(aspect-ratio: "16-9")
= Results
The first slide.`,
		`#import "@preview/physica:0.9.8": *
$ pdv(f,x) $`,
		`#import "@preview/mitex:0.2.8": mi
#mi("x^2")`,
		`#import "@preview/showybox:2.0.4": showybox
#showybox[Hello]`,
		`#import "@preview/codly:2.0.0" as codly
#show raw.where(block: true): codly.new
#raw("print(42)", lang: "py", block: true)`,
		`#assert.eq(datetime.today().display(), "2026-12-31")
#assert.eq(datetime.today(offset: 0).display(), "2027-01-01")
Today`,
	} {
		label, _, _ := strings.Cut(src, "\n")
		t.Run(label, func(t *testing.T) {
			// No file or network capabilities. A missing transitive package
			// must fail here, not succeed via a standalone preamble retry.
			got, err := FitTypst(t.Context(), src, TypstOptions{Display: true},
				FitOptions{MaxCols: 90, MaxRows: 42, Ink: color.Black, Sources: cache, Protocol: tea.ImageNone})
			if err != nil || got.Pixels == nil || !inked(got) {
				t.Fatalf("no offline drawing: %v", err)
			}
		})
	}
}

func typstFixture(t *testing.T, name, source string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	w := tar.NewWriter(z)
	for filename, data := range map[string]string{
		"typst.toml":   fmt.Sprintf("[package]\nname = %q\nversion = \"1.0.0\"\nentrypoint = \"src/lib.typ\"\n", name),
		"src/lib.typ":  source,
		"src/text.typ": `#let title = [Package title]`,
	} {
		if err := w.WriteHeader(&tar.Header{Name: filename, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTypstNestedPackagesAndIsolatedReuse(t *testing.T) {
	archives := map[string][]byte{
		"@preview/outer:1.0.0": typstFixture(t, "outer", `#import "@preview/inner:1.0.0": heading
#let badge = box(fill: blue, inset: 3pt, heading)`),
		"@preview/inner:1.0.0": typstFixture(t, "inner", `#import "text.typ": title
#let heading = strong(title)`),
	}
	loads := 0
	imports := &TypstImports{Scope: "one", Package: func(_ context.Context, spec string) ([]byte, error) { loads++; return archives[spec], nil }}
	cache := NewSources()
	defer cache.Close()
	opts := FitOptions{MaxCols: 40, MaxRows: 10, CellWidth: 9, CellHeight: 18, Ink: color.Black, Sources: cache}
	const preamble = `#import "@preview/outer:1.0.0": badge`
	for _, expr := range []string{"#badge", "#align(center, badge)"} {
		pic, err := FitTypst(t.Context(), expr, TypstOptions{Display: true, Preamble: preamble, Imports: imports}, opts)
		if err != nil || !inked(pic) {
			t.Fatalf("missing nested import: %v", err)
		}
	}
	if loads != 2 {
		t.Fatalf("fetched %d archives, want 2", loads)
	}
	if _, err := FitTypst(t.Context(), "#badge", TypstOptions{Display: true, Preamble: preamble}, opts); err == nil || !strings.Contains(err.Error(), "@preview/outer:1.0.0") {
		t.Fatalf("isolated preview reused trusted output or lost the package error: %v", err)
	}
	if _, err := FitTypst(t.Context(), `#import ("@preview/" + "dynamic:1.0.0"): *`, TypstOptions{Imports: imports}, opts); err == nil || loads != 2 {
		t.Fatal("computed name caused a download")
	}
}

func TestTypstLocalModulesAreScoped(t *testing.T) {
	cache := NewSources()
	defer cache.Close()
	opts := FitOptions{MaxCols: 40, MaxRows: 10, CellWidth: 9, CellHeight: 18, Ink: color.Black, Sources: cache}
	last := 0
	for _, text := range []string{"A", "Longer text"} {
		imports := &TypstImports{Scope: text, File: func(_ context.Context, name string) ([]byte, error) {
			if name != "sub/part.typ" {
				t.Fatal(name)
			}
			return []byte("#let title = [" + text + "]"), nil
		}}
		pic, err := FitTypst(t.Context(), `#title`, TypstOptions{Preamble: `#import "sub/part.typ": title`, Imports: imports}, opts)
		if err != nil || pic.Cols <= last {
			t.Fatalf("changed module: %d columns after %d, %v", pic.Cols, last, err)
		}
		last = pic.Cols
	}
}
