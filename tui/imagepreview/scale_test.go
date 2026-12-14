package imagepreview

import (
	"image"
	"math/rand/v2"
	"testing"

	xdraw "golang.org/x/image/draw"
)

func TestPhotoMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(8, 15))
	for _, ratio := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422} {
		src := image.NewYCbCr(image.Rect(0, 0, 323, 179), ratio)
		for _, plane := range [][]byte{src.Y, src.Cb, src.Cr} {
			for i := range plane {
				plane[i] = byte(rng.Uint32())
			}
		}
		for _, size := range []image.Point{{X: 1, Y: 1}, {X: 39, Y: 21}, {X: 214, Y: 107}} {
			rect := image.Rectangle{Max: size}.Add(image.Pt(2, 3))
			a := image.NewNRGBA(rect.Inset(-2))
			b := image.NewNRGBA(a.Rect)
			xdraw.CatmullRom.Scale(a, rect, src, src.Rect, xdraw.Over, nil)
			scaleRaster(t.Context(), b, rect, src)
			for i, x := range a.Pix {
				if diff := int(x) - int(b.Pix[i]); diff > 1 || diff < -1 {
					t.Fatalf("%v at %v byte %d: got %d, want %d", ratio, size, i, b.Pix[i], x)
				}
			}
		}
	}
}
