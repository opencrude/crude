package imagepreview

import (
	"bytes"
	"context"
	"image"

	tea "charm.land/bubbletea/v2"

	"crude/internal/webhelper"
)

// A shell in a browser has one thread for everything. The browser decodes and
// encodes pictures much faster than Go does there, and in a helper worker.

const (
	// browserPixels is the size from which the helper pays for its messages.
	browserPixels = 128 << 10
	// maxBrowserFile is the largest file that a page takes as one image.
	maxBrowserFile = 32 << 20
)

var browserPictures webhelper.Helper

func browserReads(format string) bool {
	switch format {
	case "jpeg", "png", "gif", "webp", "bmp":
		return true
	}
	return false
}

// browserPicture gives the page the file itself: it draws every size of it. The
// pixels stay there, so the picture here only has a size. It is false for a
// file that the browser cannot read.
func browserPicture(ctx context.Context, data []byte, protocol tea.ImageProtocol) (Decoded, bool) {
	if protocol == tea.ImageSixel || len(data) > maxBrowserFile || extraFormat(data) != "" {
		return Decoded{}, false
	}
	config, format, err := imageFormat(ctx, data)
	if err != nil || !browserReads(format) {
		return Decoded{}, false
	}
	size, err := browserPictures.Call(ctx, "pictureSize", webhelper.Bytes(data))
	if err != nil || size.Index(0).Int() != config.Width || size.Index(1).Int() != config.Height {
		return Decoded{}, false
	}
	pixels := image.Rect(0, 0, config.Width, config.Height)
	resource := tea.NewTerminalImage(data, pixels)
	if resource == nil {
		return Decoded{}, false
	}
	return Decoded{Pixels: pixels, Resource: resource, Bytes: int64(len(data))}, true
}

// browserDecode returns the pixels of a file, or nil.
func browserDecode(ctx context.Context, data []byte, format string, config image.Config) image.Image {
	if !browserReads(format) || config.Width*config.Height < browserPixels {
		return nil
	}
	pixels, err := browserPictures.Call(ctx, "picturePixels", webhelper.Bytes(data))
	if err != nil {
		return nil
	}
	img := &image.NRGBA{Pix: webhelper.Copy(pixels), Stride: 4 * config.Width, Rect: image.Rect(0, 0, config.Width, config.Height)}
	if len(img.Pix) != img.Stride*config.Height {
		return nil
	}
	return img
}

// browserEncode writes a picture as PNG, or reports false.
func browserEncode(dst *bytes.Buffer, canvas image.Image) bool {
	var pix []byte
	size := canvas.Bounds().Size()
	switch p := canvas.(type) {
	case *image.NRGBA:
		if p.Stride == 4*size.X {
			pix = p.Pix
		}
	case *image.RGBA:
		if p.Stride == 4*size.X && size.X*size.Y >= browserPixels && p.Opaque() {
			pix = p.Pix
		}
	}
	if size.X*size.Y < browserPixels || len(pix) < 4*size.X*size.Y {
		return false
	}
	file, err := browserPictures.Call(context.Background(), "picturePNG", webhelper.Bytes(pix[:4*size.X*size.Y]), size.X, size.Y)
	if err != nil {
		return false
	}
	dst.Write(webhelper.Copy(file))
	return true
}
