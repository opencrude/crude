// Package imagepreview is Crude's one image pipeline. It decodes images by
// their content, never by their name: built-in rasters, SVG and optional FFmpeg codecs.
// Prepare keeps an image for the zoomable viewer; Fit draws one into a grid of
// terminal cells for text that shows it. Call both on an owned worker, never
// on the UI Update goroutine.
package imagepreview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"math"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	// MaxInputBytes is the maximum compressed input size, in bytes.
	MaxInputBytes = 64 << 20
	// MaxPixels is the maximum decoded area, independent of color depth.
	MaxPixels = 32 * 1024 * 1024
	// svgViewerMin and svgViewerMax bound the long side of an SVG drawn for
	// the viewer, in pixels.
	svgViewerMin, svgViewerMax = 1024, 4096
)

var errPNGTooLarge = errors.New("prepared PNG exceeds the native preview limit")

// RasterPath reports whether path names a raster image file, which opens in
// the image viewer. It does not read the path.
func RasterPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".jfif", ".jpe", ".tif", ".tiff",
		".avif", ".heif", ".heic", ".ico", ".jxl", ".jp2", ".j2k", ".qoi", ".psd", ".dds", ".hdr", ".exr",
		".ppm", ".pgm", ".pbm", ".pnm", ".pam", ".pfm":
		return true
	default:
		return false
	}
}

// Decoded contains one immutable source for both native and cell previews. In a
// browser the page has the pixels, and Pixels can be an image.Rectangle that
// only tells their size.
// Bytes charges its pixel backing and any copied native PNG, not transient
// decoder scratch or the original compressed input.
type Decoded struct {
	Pixels   image.Image
	Resource *tea.TerminalImage
	Bytes    int64
}

// CheckHeader checks the input and dimensions without allocating the decoded
// raster. The pixel payload is checked by Prepare when it is needed.
func CheckHeader(ctx context.Context, data []byte) error {
	if len(data) > MaxInputBytes {
		return errors.New("image exceeds the 64 MiB preview limit; open a smaller image")
	}
	return CheckFileHeader(ctx, data)
}

// CheckFileHeader validates a private file snapshot without decoding pixels.
func CheckFileHeader(ctx context.Context, data []byte) error {
	if isSVG(data) {
		if len(data) > maxSVGBytes {
			return errors.New("the SVG image is larger than 4 MiB")
		}
		return ctx.Err()
	}
	_, _, err := imageFormat(ctx, data)
	return err
}

// Decode validates dimensions before decoding raster or SVG bytes.
// Animated GIFs intentionally use only their first frame. A successful decode
// returns pixels even when the optional terminal resource cannot be prepared.
//
// A confirmed Sixel terminal uses decoded pixels directly. Kitty (or a pending
// probe) retains original PNG bytes or normalizes other formats once here.
// The caller must not change data until Decode returns.
//
// Cancellation is checked between codec steps and on memory reads/writes.
// Codec CPU work between those checks cannot be forcibly interrupted. A
// cancelled call returns no pixels or resource; callers must still fence stale
// results with their own owner and generation.
func Decode(ctx context.Context, data []byte, protocol tea.ImageProtocol) (image.Image, *tea.TerminalImage, error) {
	decoded, err := Prepare(ctx, data, protocol)
	return decoded.Pixels, decoded.Resource, err
}

// Prepare decodes the same raster as Decode and accounts for its retained
// bytes. An SVG is drawn at its own size, enlarged so its long side has at
// least 1024 pixels and at most 4096, so zooming in stays sharp.
func Prepare(ctx context.Context, data []byte, protocol tea.ImageProtocol) (Decoded, error) {
	if len(data) > MaxInputBytes {
		return Decoded{}, errors.New("image exceeds the 64 MiB preview limit; open a smaller image")
	}
	return PrepareFile(ctx, data, protocol)
}

// PrepareFile decodes a private file snapshot. Inputs above MaxInputBytes
// are mapped for this call only and must not escape in a terminal resource.
func PrepareFile(ctx context.Context, data []byte, protocol tea.ImageProtocol) (Decoded, error) {
	if isSVG(data) {
		return prepareSVG(ctx, data, protocol)
	}
	if decoded, ok := browserPicture(ctx, data, protocol); ok {
		return decoded, ctx.Err()
	}
	img, format, err := decodeRaster(ctx, data, MaxPixels)
	if err != nil {
		return Decoded{}, err
	}
	decoded := Decoded{Pixels: img, Bytes: pixelBytes(img)}
	var pngData []byte
	if protocol != tea.ImageSixel {
		pngData, err = preparePNG(ctx, img, format, data)
		if ctx.Err() != nil {
			return Decoded{}, ctx.Err()
		}
		if err != nil {
			// If PNG preparation fails, keep the cell preview.
			return decoded, nil
		}
	}
	resource := tea.NewTerminalImage(pngData, img)
	if err := ctx.Err(); err != nil {
		return Decoded{}, err
	}
	decoded.Resource = resource
	if resource.Supports(tea.ImageKitty) {
		decoded.Bytes += int64(len(pngData))
	}
	return decoded, nil
}

func prepareSVG(ctx context.Context, data []byte, protocol tea.ImageProtocol) (Decoded, error) {
	if err := ctx.Err(); err != nil {
		return Decoded{}, err
	}
	doc, err := readSVG(ctx, data, false, nil, false, fileSVGLimits)
	if err != nil {
		return Decoded{}, err
	}
	defer doc.close()
	long := math.Max(doc.width, doc.height)
	scale := math.Max(svgViewerMin, math.Min(long, svgViewerMax)) / long
	w, h := max(1, int(math.Round(doc.width*scale))), max(1, int(math.Round(doc.height*scale)))
	if w > MaxPixels/h {
		return Decoded{}, errors.New("image dimensions exceed the preview limit; open a smaller image")
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	if err := doc.draw(canvas, w, h); err != nil {
		return Decoded{}, err
	}
	if err := ctx.Err(); err != nil {
		return Decoded{}, err
	}
	decoded := Decoded{Pixels: canvas, Bytes: pixelBytes(canvas)}
	// As for rasters, a pending probe may still confirm Kitty: unless the
	// terminal draws Sixel, keep the PNG ready.
	if protocol != tea.ImageSixel {
		protocol = tea.ImageKitty
	}
	resource, encoded := TerminalResource(canvas, protocol)
	decoded.Resource, decoded.Bytes = resource, decoded.Bytes+int64(encoded)
	return decoded, ctx.Err()
}

func imageFormat(ctx context.Context, data []byte) (image.Config, string, error) {
	if err := ctx.Err(); err != nil {
		return image.Config{}, "", err
	}
	var config image.Config
	var err error
	format := extraFormat(data)
	if format != "" {
		config, err = extraHeader(ctx, data, format)
	} else {
		config, format, err = image.DecodeConfig(contextReader{ctx, bytes.NewReader(data)})
		if err == nil {
			switch format {
			case "jpeg", "png", "bmp", "gif", "webp", "tiff":
			default:
				err = fmt.Errorf("unsupported image format %q", format)
			}
		}
	}
	if ctx.Err() != nil {
		return image.Config{}, "", ctx.Err()
	}
	if err != nil {
		return image.Config{}, "", fmt.Errorf("cannot read image header: %w", err)
	}
	// Divide before comparing to avoid overflow, including on 32-bit systems.
	if config.Width <= 0 || config.Height <= 0 || config.Width > MaxPixels/config.Height {
		return image.Config{}, "", fmt.Errorf("image dimensions exceed the preview limit; open a smaller image")
	}
	return config, format, nil
}

func pixelBytes(img image.Image) int64 {
	// Charge capacity, not visible bounds: JPEG can retain padded rows and
	// 16-bit PNGs can use twice the backing of 8-bit colour.
	switch img := img.(type) {
	case *image.RGBA:
		return int64(cap(img.Pix))
	case *image.RGBA64:
		return int64(cap(img.Pix))
	case *image.NRGBA:
		return int64(cap(img.Pix))
	case *image.NRGBA64:
		return int64(cap(img.Pix))
	case *image.Gray:
		return int64(cap(img.Pix))
	case *image.Gray16:
		return int64(cap(img.Pix))
	case *image.Paletted:
		// At most 256 palette entries. Include interface and colour backing.
		return int64(cap(img.Pix)) + int64(cap(img.Palette))*24
	case *image.YCbCr:
		return int64(cap(img.Y) + cap(img.Cb) + cap(img.Cr))
	case *image.NYCbCrA:
		return pixelBytes(&img.YCbCr) + int64(cap(img.A))
	case *image.CMYK:
		return int64(cap(img.Pix))
	default:
		// Do not claim that an unknown backing fits the warm cache.
		return 1 << 60
	}
}

func preparePNG(ctx context.Context, img image.Image, format string, data []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if format == "png" && len(data) <= MaxInputBytes {
		return data, nil
	}
	writer := pngBuffer{ctx: ctx, remaining: MaxInputBytes}
	if err := fastPNG.Encode(&writer, img); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return writer.Bytes(), nil
}

type contextReader struct {
	ctx context.Context
	*bytes.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (r contextReader) ReadByte() (byte, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.ReadByte()
}

// Bound the encoded resource as well as the source; a compact input may expand
// past Kitty's 64 MiB limit after conversion to PNG.
type pngBuffer struct {
	bytes.Buffer
	ctx       context.Context
	remaining int
}

func (w *pngBuffer) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > w.remaining {
		return 0, errPNGTooLarge
	}
	n, err := w.Buffer.Write(p)
	w.remaining -= n
	return n, err
}
