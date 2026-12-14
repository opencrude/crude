package imagepreview

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func BenchmarkFitPhotograph(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(i>>5), byte(i/7680), byte(i>>8), 255
	}
	var input bytes.Buffer
	if err := jpeg.Encode(&input, img, nil); err != nil {
		b.Fatal(err)
	}
	for name, protocol := range map[string]tea.ImageProtocol{"sixel": tea.ImageSixel, "kitty": tea.ImageKitty} {
		b.Run(name, func(b *testing.B) {
			options := FitOptions{MaxCols: 90, MaxRows: 24, CellWidth: 9, CellHeight: 18, Protocol: protocol}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Fit(b.Context(), input.Bytes(), options); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
