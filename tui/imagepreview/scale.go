package imagepreview

import (
	"context"
	"image"
	"math"

	xdraw "golang.org/x/image/draw"
)

// A shrinking filter visits every source pixel. Cache the contribution of
// each contiguous range, with the same sample centers as x/image/draw.
type taps struct {
	start   int
	weights []float32
}

func downsampleTaps(source, target int) []taps {
	kernel := xdraw.CatmullRom
	step := float64(source) / float64(target)
	radius := kernel.Support * step
	ranges := make([]taps, target)
	storage := make([]float32, 0, 4*source+target)
	for i := range ranges {
		center := (float64(i)+0.5)*step - 0.5
		first := max(0, int(math.Ceil(center-radius)))
		last := min(source, int(math.Floor(center+radius))+1)
		start := len(storage)
		total := 0.0
		for x := first; x < last; x++ {
			d := math.Abs(float64(x)-center) / step
			weight := 0.0
			if d < kernel.Support {
				weight = kernel.At(d)
			}
			storage = append(storage, float32(weight))
			total += weight
		}
		weights := storage[start:]
		for j := range weights {
			weights[j] /= float32(total)
		}
		ranges[i] = taps{first, weights}
	}
	return ranges
}

type rgb struct{ r, g, b float32 }

// scaleRaster keeps only the scanlines touched by the current filter window.
// A JPEG sample is converted to RGB once, rather than at every filter tap.
// Alpha, enlargement and other source models use the general purpose scaler.
func scaleRaster(ctx context.Context, dst *image.NRGBA, rect image.Rectangle, src image.Image) {
	w, h := rect.Dx(), rect.Dy()
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	photo, ok := src.(*image.YCbCr)
	if !ok || sw <= w || sh <= h || sw > 65536 || sh > 65536 || rect.Empty() {
		xdraw.CatmullRom.Scale(dst, rect, src, src.Bounds(), xdraw.Src, nil)
		return
	}
	xs, ys := downsampleTaps(sw, w), downsampleTaps(sh, h)
	window := 0
	for _, row := range ys {
		window = max(window, len(row.weights))
	}
	cache := make([]rgb, w*window)
	scan := make([]rgb, sw)
	sum := make([]rgb, w)
	next := 0
	for y, vertical := range ys {
		clear(sum)
		for j, weight := range vertical.weights {
			sy := vertical.start + j
			row := cache[sy%window*w:][:w]
			if sy >= next {
				if ctx.Err() != nil {
					return
				}
				for x := range scan {
					r, g, b, _ := photo.YCbCrAt(x+photo.Rect.Min.X, sy+photo.Rect.Min.Y).RGBA()
					scan[x] = rgb{float32(r), float32(g), float32(b)}
				}
				for x, col := range xs {
					var v rgb
					values := scan[col.start:][:len(col.weights)]
					for k, f := range col.weights {
						p := values[k]
						v.r += p.r * f
						v.g += p.g * f
						v.b += p.b * f
					}
					row[x] = v
				}
				next = sy + 1
			}
			for x, p := range row {
				sum[x].r += weight * p.r
				sum[x].g += weight * p.g
				sum[x].b += weight * p.b
			}
		}
		dest := dst.Pix[dst.PixOffset(rect.Min.X, rect.Min.Y+y):][:4*w]
		for x, p := range sum {
			at := 4 * x
			dest[at], dest[at+1], dest[at+2], dest[at+3] = channel(p.r), channel(p.g), channel(p.b), 255
		}
	}
}

func channel(v float32) byte { return byte(min(65535, max(0, int(v+0.5))) >> 8) }
