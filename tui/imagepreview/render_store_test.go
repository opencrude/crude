package imagepreview

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Measure distinct, uncached formulas with the real persistent cache enabled.
// The clock ends when the worker can return the drawing, not at program exit.
func BenchmarkInlineMathWithDiskCache(b *testing.B) {
	src := NewSources()
	src.dir = b.TempDir()
	write := src.RenderWriter()
	done := make(chan struct{})
	go func() { defer close(done); write() }()
	defer func() { src.Close(); <-done }()
	o := FitOptions{Sources: src, MaxCols: 100, MaxRows: 1, CellWidth: 10, CellHeight: 20, Ink: color.White}
	if err := WarmSVG(b.Context(), ""); err != nil {
		b.Fatal(err)
	}
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		i++
		if got, err := FitMath(b.Context(), fmt.Sprintf("x^2 + %d", i), MathOptions{}, o); err != nil || got.Pixels == nil {
			b.Fatal(err)
		}
	}
}

func TestInlineTypstPassesBusyVectorWorkers(t *testing.T) {
	if err := WarmTypst(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := WarmSVG(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	src := NewSources()
	defer src.Close()
	src.dir = ""
	started := make(chan struct{}, cacheWorkers)
	for i := range cacheWorkers {
		src.vectors.Start(fmt.Sprint(i), func(ctx context.Context) (vector, error) {
			started <- struct{}{}
			<-ctx.Done()
			return vector{}, ctx.Err()
		}, nil)
		<-started
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, err := FitTypst(ctx, "$a^2$", TypstOptions{}, FitOptions{Sources: src, MaxCols: 20, MaxRows: 2, Protocol: tea.ImageSixel})
	if err != nil || !inked(got) {
		t.Fatal("inline Typst waited for a block compiler", err)
	}
}

func TestRenderWriterPublishesOrCancelsWithWorkspace(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		src := NewSources()
		src.dir = t.TempDir()
		write := src.RenderWriter()
		o := FitOptions{Sources: src, MaxCols: 80, MaxRows: 4, CellWidth: 10, CellHeight: 20, Protocol: tea.ImageSixel}
		const tex = `\frac{a}{b}`
		key := o.slot("math-inline", []byte(tex), "")
		got, err := FitMath(t.Context(), tex, MathOptions{}, o)
		if err != nil || !inked(got) {
			t.Fatal("formula did not draw", err)
		}
		if _, ok := key.read(o); ok {
			t.Fatal("the renderer waited for storage instead of returning the picture")
		}
		if cancel {
			src.Close()
			write()
			if _, ok := key.read(o); ok {
				t.Fatal("published a queued drawing after workspace close")
			}
			continue
		}
		done := make(chan struct{})
		go func() { defer close(done); write() }()
		deadline := time.Now().Add(3 * time.Second)
		saved, ok := key.read(o)
		for !ok && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
			saved, ok = key.read(o)
		}
		src.Close()
		<-done
		if !ok || saved.Baseline != got.Baseline || !bytes.Equal(saved.Pixels.Pix, got.Pixels.Pix) {
			t.Fatal("writer lost the drawing or its baseline")
		}
	}
}

func TestRenderCacheSurvivesFreshSources(t *testing.T) {
	// The second render uses a new workspace cache. The entry must survive,
	// reproduce the exact pixels and not get rewritten by running the compiler.
	for _, kind := range []string{"math", "mermaid", "typst", "svg"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			render := func() FittedMath {
				src := NewSources()
				defer src.Close()
				src.dir = dir
				o := FitOptions{Sources: src, MaxCols: 40, MaxRows: 12, Ink: color.White, CellWidth: 9, CellHeight: 18}
				var r FittedMath
				var err error
				switch kind {
				case "math":
					r, err = FitMath(t.Context(), `\frac{1}{2}`, MathOptions{}, o)
				case "mermaid":
					r.Fitted, err = FitMermaid(t.Context(), "flowchart TD\n A --> B", MermaidTheme{}, o)
				case "typst":
					r, err = FitTypst(t.Context(), `$sum_(i=1)^n i$`, TypstOptions{}, o)
				case "svg":
					r.Fitted, err = Fit(t.Context(), []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="30" height="30"><circle cx="15" cy="15" r="10"/></svg>`), o)
				}
				if err != nil || r.Pixels == nil {
					t.Fatalf("draw %s: %v", kind, err)
				}
				return r
			}
			start := time.Now()
			first := render()
			cold := time.Since(start)
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 1 {
				t.Fatalf("no durable picture: %v, %v", files, err)
			}
			path := filepath.Join(dir, files[0].Name())
			t0 := time.Unix(1600000000, 0)
			if err = os.Chtimes(path, t0, t0); err != nil {
				t.Fatal(err)
			}
			start = time.Now()
			warm := render()
			t.Logf("first %s, fresh cache %s", cold, time.Since(start))
			info, err := os.Stat(path)
			if err != nil || !info.ModTime().Equal(t0) || first.Baseline != warm.Baseline || first.Cols != warm.Cols || !bytes.Equal(first.Pixels.Pix, warm.Pixels.Pix) {
				t.Fatal("cache hit redrew or changed the picture")
			}
			if err = os.WriteFile(path, []byte("incomplete"), 0600); err != nil {
				t.Fatal(err)
			}
			if restored := render(); !bytes.Equal(first.Pixels.Pix, restored.Pixels.Pix) {
				t.Fatal("could not recover from incomplete cache entry")
			}
		})
	}
}

func TestRenderCacheDoesNotPublishExternalInputs(t *testing.T) {
	src := NewSources()
	defer src.Close()
	src.dir = t.TempDir()
	o := FitOptions{Sources: src, MaxCols: 40, MaxRows: 12, CellWidth: 9, CellHeight: 18}
	part := TypstOptions{Imports: &TypstImports{Scope: "trusted", File: func(context.Context, string) ([]byte, error) { return []byte("#let title = [Project data]"), nil }}}
	if _, err := FitTypst(t.Context(), "#import \"part.typ\": title\n#title", part, o); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(src.dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("published a render with an external input: %v", files)
	}
}

func TestTypstClockCacheUsesEveryObservedDay(t *testing.T) {
	// The explicit offset crosses midnight ten minutes before UTC midnight.
	// Validating the local date alone would show yesterday's value.
	const part = `#datetime.today().display() / #datetime.today(offset: duration(minutes: 10)).display()`
	base := time.Date(2026, 1, 1, 23, 48, 0, 0, time.UTC)
	dir := t.TempDir()
	options := func(when time.Time) FitOptions {
		s := NewSources()
		t.Cleanup(s.Close)
		s.asOf = when
		s.dir = dir
		return FitOptions{Sources: s, MaxCols: 80, MaxRows: 12, CellWidth: 9, CellHeight: 18, Ink: color.White}
	}
	o := options(base)
	a, err := FitTypst(t.Context(), part, TypstOptions{}, o)
	if err != nil || a.Pixels == nil {
		t.Fatal(err)
	}
	slot := o.slot("typst", []byte(part), "false:")
	if _, ok := slot.read(options(base.Add(time.Minute))); !ok {
		t.Fatal("same dates missed the cache")
	}
	expired := options(base.Add(2 * time.Minute))
	if _, ok := slot.read(expired); ok {
		t.Fatal("reused a picture after the explicit offset crossed midnight")
	}
	if _, ok := slot.read(options(base.In(time.FixedZone("other", -3600)))); ok {
		t.Fatal("reused a picture under another local offset")
	}
	b, err := FitTypst(t.Context(), part, TypstOptions{}, expired)
	if err != nil || b.Pixels == nil || bytes.Equal(a.Pixels.Pix, b.Pixels.Pix) {
		t.Fatal("date did not change", err)
	}
}

func TestTypstCachesCompletedEmptyOutput(t *testing.T) {
	const part = "#v(1em)"
	src := NewSources()
	src.dir = t.TempDir()
	o := FitOptions{Sources: src, MaxCols: 40, MaxRows: 12, CellWidth: 9, CellHeight: 18}
	cfg := TypstOptions{Display: true, Preamble: `#import "@preview/fletcher:0.6.0": diagram`}
	r, err := FitTypst(t.Context(), part, cfg, o)
	src.Close()
	if err != nil || r.Pixels != nil {
		t.Fatalf("spacing: %v, %v", r, err)
	}
	fresh := NewSources()
	fresh.dir = src.dir
	o.Sources = fresh
	fresh.Close() // a cache miss can no longer invoke the compiler
	if r, err = FitTypst(t.Context(), part, cfg, o); err != nil || r.Pixels != nil {
		t.Fatalf("fresh cache recompiled spacing: %v", err)
	}
	cfg.Preamble = `#let v(x) = [visible]`
	if _, err = FitTypst(t.Context(), part, cfg, o); err == nil {
		t.Fatal("old spacing result leaked into a different preamble")
	}
}

func TestRenderCacheKeysAndCollisions(t *testing.T) {
	src := NewSources()
	defer src.Close()
	src.dir = t.TempDir()
	opts := FitOptions{Sources: src, MaxCols: 40, MaxRows: 12, Ink: color.White, CellWidth: 9, CellHeight: 18}
	const diagram = "x^2"
	key := opts.slot("math-inline", []byte(diagram), "")
	changed := opts
	changed.CellWidth++
	for _, other := range []rasterSlot{opts.slot("math-display", []byte(diagram), ""), opts.slot("math-inline", []byte("x^3"), ""), changed.slot("math-inline", []byte(diagram), "")} {
		if other.key == key.key {
			t.Fatal("cache entry ignored a rendering input")
		}
	}
	p, err := FitMath(t.Context(), diagram, MathOptions{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := key.read(opts); !ok || !bytes.Equal(got.Pixels.Pix, p.Pixels.Pix) {
		t.Fatal("could not restore the fitted formula")
	}
	collision := key
	collision.key[len(collision.key)-1] ^= 1
	if collision.path(0) != key.path(0) {
		t.Fatal("test did not reach the same slot")
	}
	if _, ok := collision.read(opts); ok {
		t.Fatal("slot collision returned a different drawing")
	}
}
