package scene3d

import (
	"errors"
	"fmt"
	"math"
	"testing"
)

func FuzzPlotlySurfaceShape(f *testing.F) {
	f.Add(2, 2)
	f.Add(4, math.MaxInt/2+2)
	f.Add(math.MaxInt/2+2, 4)
	f.Add(-1, 2)
	f.Fuzz(func(t *testing.T, rows, cols int) {
		fig := fmt.Sprintf(`{"data":[{"type":"surface","z":{"dtype":"u1","bdata":"AQIDBA==","shape":[%d,%d]}}]}`, rows, cols)
		s, err := FromPlotly([]byte(fig))
		switch {
		case rows == 2 && cols == 2:
			if err != nil || s.TriangleCount() != 2 {
				t.Fatalf("valid grid: %v, %v", s, err)
			}
		case rows == 1 && cols == 4 || rows == 4 && cols == 1:
			if !errors.Is(err, ErrEmpty) {
				t.Fatalf("one-sided grid: %v", err)
			}
		default:
			if !errors.Is(err, ErrFormat) {
				t.Fatalf("invalid shape %d x %d: %v", rows, cols, err)
			}
		}
	})
}

func FuzzFrameSizeBudget(f *testing.F) {
	f.Add(1, 10000, 100)
	f.Add(math.MaxInt, 1, 0)
	f.Add(1920, 1080, 640000)
	f.Fuzz(func(t *testing.T, width, height, budget int) {
		w, h := FrameSize(Options{Width: width, Height: height, MaxPixels: budget})
		limit := MaxFramePixels
		if budget > 0 {
			limit = min(limit, budget)
		}
		if w < 1 || h < 1 || w > limit/h {
			t.Fatalf("%dx%d (budget %d) became %dx%d", width, height, limit, w, h)
		}
	})
}
