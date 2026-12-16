package imagepreview

import (
	"context"
	"errors"
	"image/color"
	"image/png"
	"os"
	"testing"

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
	svg, ascent, err := typstSVG(context.Background(), typstDocument("gyp", TypstOptions{}, nil, 0))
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
