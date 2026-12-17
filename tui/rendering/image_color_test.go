package rendering

import (
	"image"
	"image/color"
	"testing"

	"crude/tui/cell"
)

func TestImagePixelToCellRetainsContentColorAndAlpha(t *testing.T) {
	background := cell.NewTrueColor(20, 40, 60)
	for _, tc := range []struct {
		name  string
		pixel color.Color
		want  cell.Color
	}{
		{"missing", nil, background},
		{"transparent", color.NRGBA{R: 255}, background},
		{"opaque", color.NRGBA{R: 255, G: 100, B: 50, A: 255}, cell.NewTrueColor(255, 100, 50)},
		{"straight alpha", color.NRGBA{R: 255, A: 128}, cell.NewTrueColor(137, 19, 29)},
		{"premultiplied alpha", color.RGBA{R: 128, A: 128}, cell.NewTrueColor(137, 19, 29)},
		{"gray", color.Gray{Y: 123}, cell.NewTrueColor(123, 123, 123)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ImagePixelToCell(tc.pixel, background); got != tc.want {
				t.Fatalf("source pixel %v became %v, want %v", tc.pixel, got, tc.want)
			}
		})
	}
}

func TestAverageRGBACellMatchesTheGeneralAverage(t *testing.T) {
	background := cell.NewTrueColor(20, 40, 60)
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 37)
	}
	for y := range 4 {
		for x := range 4 {
			// Keep the samples valid premultiplied colors.
			o := img.PixOffset(x, y)
			alpha := img.Pix[o+3]
			for c := range 3 {
				img.Pix[o+c] = min(img.Pix[o+c], alpha)
			}
		}
	}
	for _, region := range []image.Rectangle{
		image.Rect(0, 0, 4, 4), image.Rect(1, 1, 3, 2), image.Rect(2, 0, 3, 4),
	} {
		got, want := AverageRGBACell(img, region, background), AverageImageCell(img, region, background)
		if diff := colorDistance(got, want); diff > 3 {
			t.Errorf("region %v: fast average %v, general average %v", region, got, want)
		}
	}
	if got := AverageRGBACell(img, image.Rect(8, 8, 9, 9), background); got != background {
		t.Fatalf("a region outside the image painted %v", got)
	}
	if allocs := testing.AllocsPerRun(10, func() { AverageRGBACell(img, img.Rect, background) }); allocs != 0 {
		t.Fatalf("the fast average allocated %v times", allocs)
	}
}

func colorDistance(a, b cell.Color) int {
	pa, pb := CellPixelColor(a), CellPixelColor(b)
	d := func(x, y uint8) int { return max(int(x)-int(y), int(y)-int(x)) }
	return max(d(pa.R, pb.R), d(pa.G, pb.G), d(pa.B, pb.B))
}
