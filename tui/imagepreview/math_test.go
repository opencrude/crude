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

func TestFitMathInlineFitsOneRow(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // Rendering must work without host commands.
	got, err := FitMath(context.Background(), `x^2 + y_i`, MathOptions{}, FitOptions{MaxCols: 40, MaxRows: 4, CellWidth: 9, CellHeight: 18, Protocol: tea.ImageNone, Ink: color.White})
	if err != nil {
		t.Fatal(err)
	}
	if got.Rows != 1 || got.Baseline != 0 || got.Cols < 3 || got.Cols > 8 {
		t.Fatalf("x^2 + y_i takes %d×%d cells, baseline %d; want one row of 3 to 8 columns", got.Cols, got.Rows, got.Baseline)
	}
	if !inked(got) {
		t.Fatal("the formula drew no pixels")
	}
}

func TestFitMathFractionGrowsAndKeepsBaseline(t *testing.T) {
	got, err := FitMath(context.Background(), `\frac{a+b}{\sqrt{c}}`, MathOptions{}, FitOptions{MaxCols: 40, MaxRows: 4, CellWidth: 9, CellHeight: 18, Protocol: tea.ImageKitty})
	if err != nil {
		t.Fatal(err)
	}
	if got.Rows < 2 || got.Baseline < 0 || got.Baseline >= got.Rows || got.Resource == nil {
		t.Fatalf("fraction: %d rows, baseline %d, resource %v", got.Rows, got.Baseline, got.Resource != nil)
	}
	if path := os.Getenv("CRUDE_MATH_PNG"); path != "" {
		display, err := FitMath(context.Background(), `\int_0^\infty e^{-x^2}\,dx = \frac{\sqrt\pi}{2} \tag{1}`, MathOptions{Display: true}, FitOptions{MaxCols: 60, MaxRows: 6, CellWidth: 9, CellHeight: 18, Ink: color.Black})
		if err != nil {
			t.Fatal(err)
		}
		f, _ := os.Create(path)
		_ = png.Encode(f, display.Pixels)
		_ = f.Close()
	}
}

func TestFitMathReportsTeXErrors(t *testing.T) {
	_, err := FitMath(context.Background(), `\notacommand{x}`, MathOptions{}, FitOptions{MaxCols: 40, MaxRows: 2})
	var mathErr *MathError
	if !errors.As(err, &mathErr) || mathErr.Message == "" {
		t.Fatalf("FitMath = %v, want a MathError with KaTeX's message", err)
	}
}

func inked(f FittedMath) bool {
	for i := 3; i < len(f.Pixels.Pix); i += 4 {
		if f.Pixels.Pix[i] != 0 {
			return true
		}
	}
	return false
}
