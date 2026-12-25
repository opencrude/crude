package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // Decoders for the picture formats the wires carry.
	"image/jpeg"
	"image/png"
	"math"
	"slices"
	"strings"

	"crude/internal/mediapipe"

	_ "golang.org/x/image/bmp" // Converted before they are sent.
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	_ "golang.org/x/image/tiff" // See above.
	_ "golang.org/x/image/webp" // See above.
	"golang.org/x/sync/semaphore"
)

// pictureLimits bound the pictures of one request. Zero means no known limit.
// Bytes counts the base64 text, as providers do.
type pictureLimits struct {
	Edge, Patches, Bytes, Count int
	// Modern admits HEIC, HEIF and AVIF as they are.
	Modern bool
}

const (
	picturePatch = 32
	// maxPicturePixels admits a 16K desktop. The pixel budget of all pictures
	// that are resized at the same time is the same number.
	maxPicturePixels = 150_000_000
	// MaxPictureSource bounds a picture file that Crude reads to make smaller.
	MaxPictureSource = 128 << 20

	// A long screenshot of a page is cut into sections instead of being
	// scaled until its text is unreadable. A section keeps the full width.
	sectionShape   = 3    // times longer than wide before a cut is worth it
	sectionLength  = 2500 // stays below the size that Claude scales itself
	sectionOverlap = 80   // so no line of text is lost at a cut
	maxSections    = 8
)

var (
	errPictureTooLarge = errors.New("the picture is too large to send")
	pictureWork        = semaphore.NewWeighted(maxPicturePixels)
)

// documentedPictureLimits holds the limits that each provider publishes.
//
//   - Claude: 8000 px per side, but 3000 px in a request with more than 20
//     pictures, counted over the whole conversation; 10 MB of base64 text.
//     https://platform.claude.com/docs/en/build-with-claude/vision
//   - OpenAI: 30,000 patches of 32 px per picture and 1500 pictures.
//     https://developers.openai.com/api/docs/guides/images-vision
//   - Gemini: 3600 pictures.
//     https://ai.google.dev/gemini-api/docs/image-understanding
//
// The strict Claude side applies from the first picture. The bytes of an
// earlier turn then never change when a conversation passes 20 pictures, so
// its prompt cache and its replay evidence stay valid. Claude itself reads at
// most 2576 px. A gateway with lower limits states them once; see
// adaptPictures.
func documentedPictureLimits(protocol, model string) pictureLimits {
	if protocol == "anthropic" || strings.Contains(strings.ToLower(model), "claude") {
		return pictureLimits{Edge: 3000, Bytes: 10_000_000, Count: 600}
	}
	switch protocol {
	case "openai", "openai-responses", "codex":
		return pictureLimits{Patches: 30_000, Count: 1500}
	case "gemini", "gemini-interactions":
		return pictureLimits{Count: 3600, Modern: true}
	}
	return pictureLimits{}
}

func (l pictureLimits) tightened(other pictureLimits) pictureLimits {
	lower := func(a, b int) int {
		if a == 0 || b > 0 && b < a {
			return b
		}
		return a
	}
	return pictureLimits{lower(l.Edge, other.Edge), lower(l.Patches, other.Patches), lower(l.Bytes, other.Bytes), lower(l.Count, other.Count), l.Modern}
}

func (l pictureLimits) fits(w, h int) bool {
	patches := func(n int) int { return (n + picturePatch - 1) / picturePatch }
	return (l.Edge == 0 || max(w, h) <= l.Edge) && (l.Patches == 0 || patches(w)*patches(h) <= l.Patches)
}

// size is the largest size within the limits that keeps the proportions.
func (l pictureLimits) size(w, h int) (int, int) {
	if l.fits(w, h) {
		return w, h
	}
	scale := 1.0
	if l.Edge > 0 {
		scale = min(scale, float64(l.Edge)/float64(max(w, h)))
	}
	if l.Patches > 0 {
		scale = min(scale, math.Sqrt(float64(l.Patches)*picturePatch*picturePatch/(float64(w)*float64(h))))
	}
	for ; ; scale *= 0.995 {
		// Patch coverage rounds up, so an exact area can still be over.
		if sw, sh := scaled(w, scale), scaled(h, scale); l.fits(sw, sh) || max(sw, sh) == 1 {
			return sw, sh
		}
	}
}

func scaled(n int, scale float64) int { return max(1, int(float64(n)*scale)) }

func encodedTooLong(size, limit int) bool {
	return limit > 0 && base64.StdEncoding.EncodedLen(size) > limit
}

// fittedPicture is one picture as it is sent.
type fittedPicture struct {
	data []byte
	mime string
}

// fitPicture returns nothing when the picture can be sent as it is. Otherwise
// it returns one converted or smaller picture, or the sections of a long one
// from its start to its end.
func fitPicture(ctx context.Context, data []byte, limits pictureLimits) ([]fittedPicture, error) {
	long := encodedTooLong(len(data), limits.Bytes)
	convert := false
	switch MediaMIME(data) {
	case "image/heic", "image/heif", "image/avif":
		if limits.Modern && !long {
			return nil, nil
		}
		converted, err := mediapipe.PNG(ctx, "mov", data, MaxPictureSource)
		if err != nil {
			return nil, err
		}
		data, convert = converted, true
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		if long {
			return nil, errPictureTooLarge
		}
		return nil, nil // No decoder here knows it. The provider decides.
	}
	convert = convert || !slices.Contains([]string{"png", "jpeg", "gif", "webp"}, format)
	if !convert && !long && limits.fits(config.Width, config.Height) {
		return nil, nil
	}
	pixels := int64(config.Width) * int64(config.Height)
	if pixels > maxPicturePixels {
		return nil, errPictureTooLarge
	}
	if err := pictureWork.Acquire(ctx, pixels); err != nil {
		return nil, err
	}
	defer pictureWork.Release(pixels)
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("read the picture: %w", err)
	}
	photo := format == "jpeg"
	if photo {
		// The new file has no EXIF data, so its pixels must be upright.
		source = upright(source, jpegOrientation(data))
	}
	var out []fittedPicture
	for _, area := range pictureSections(source.Bounds(), limits) {
		section, err := encodeWithin(ctx, source, area, limits, photo)
		if err != nil {
			return nil, err
		}
		out = append(out, section)
	}
	return out, nil
}

// pictureSections returns the areas of the source that are sent on their own.
func pictureSections(bounds image.Rectangle, limits pictureLimits) []image.Rectangle {
	short, long := min(bounds.Dx(), bounds.Dy()), max(bounds.Dx(), bounds.Dy())
	if limits.Edge == 0 || long <= limits.Edge || long < sectionShape*short {
		return []image.Rectangle{bounds}
	}
	length := max(short, min(limits.Edge, sectionLength))
	overlap := min(sectionOverlap, length/8)
	count := (long - overlap + length - overlap - 1) / (length - overlap)
	if count > maxSections {
		count = maxSections
		length = (long-overlap+count-1)/count + overlap
	}
	areas := make([]image.Rectangle, count)
	for i := range areas {
		start := i * (length - overlap)
		end := min(long, start+length)
		if bounds.Dy() >= bounds.Dx() {
			areas[i] = image.Rect(bounds.Min.X, bounds.Min.Y+start, bounds.Max.X, bounds.Min.Y+end)
		} else {
			areas[i] = image.Rect(bounds.Min.X+start, bounds.Min.Y, bounds.Min.X+end, bounds.Max.Y)
		}
	}
	return areas
}

func encodeWithin(ctx context.Context, source image.Image, area image.Rectangle, limits pictureLimits, photo bool) (fittedPicture, error) {
	width, height := limits.size(area.Dx(), area.Dy())
	for range 24 {
		if err := ctx.Err(); err != nil {
			return fittedPicture{}, err
		}
		picture := image.NewRGBA(image.Rect(0, 0, width, height))
		xdraw.CatmullRom.Scale(picture, picture.Bounds(), source, area, xdraw.Src, nil)
		if !photo {
			var out bytes.Buffer
			if err := png.Encode(&out, picture); err != nil {
				return fittedPicture{}, err
			}
			if !encodedTooLong(out.Len(), limits.Bytes) {
				return fittedPicture{out.Bytes(), "image/png"}, nil
			}
			// Text stays sharp in PNG. Only a picture that is too heavy at
			// this size, usually a photo, becomes a JPEG.
			photo = true
		}
		var out bytes.Buffer
		if err := jpeg.Encode(&out, onWhite(picture), &jpeg.Options{Quality: 90}); err != nil {
			return fittedPicture{}, err
		}
		if !encodedTooLong(out.Len(), limits.Bytes) {
			return fittedPicture{out.Bytes(), "image/jpeg"}, nil
		}
		width, height = scaled(width, 0.8), scaled(height, 0.8)
	}
	return fittedPicture{}, errPictureTooLarge
}

// PreparePicture makes a picture file that a conversation can keep: in a
// format the protocol carries and no larger than limit bytes. The outgoing
// request then applies the exact limits of its provider. A picture that is
// already usable returns unchanged.
func PreparePicture(ctx context.Context, protocol string, data []byte, limit int64) ([]byte, string, error) {
	mime := MediaMIME(data)
	carried := ProtocolSupportsMedia(protocol, ModalityImage, mime)
	if carried && int64(len(data)) <= limit {
		return data, mime, nil
	}
	fitted, err := fitPicture(ctx, data, pictureLimits{Bytes: base64.StdEncoding.EncodedLen(int(limit)), Modern: carried})
	if err != nil {
		return nil, "", err
	}
	if len(fitted) == 0 {
		return nil, "", fmt.Errorf("this %s picture cannot be converted", mime)
	}
	return fitted[0].data, fitted[0].mime, nil
}

// upright applies an EXIF orientation. Values 5 to 8 swap the axes.
func upright(source image.Image, turn int) image.Image {
	if turn <= 1 {
		return source
	}
	from := source.Bounds()
	width, height := from.Dx(), from.Dy()
	w, h := float64(width), float64(height)
	matrix := map[int]f64.Aff3{ // source to upright
		2: {-1, 0, w, 0, 1, 0},
		3: {-1, 0, w, 0, -1, h},
		4: {1, 0, 0, 0, -1, h},
		5: {0, 1, 0, 1, 0, 0},
		6: {0, -1, h, 1, 0, 0},
		7: {0, -1, h, -1, 0, w},
		8: {0, 1, 0, -1, 0, w},
	}[turn]
	if turn >= 5 {
		width, height = height, width
	}
	matrix[2] -= matrix[0]*float64(from.Min.X) + matrix[1]*float64(from.Min.Y)
	matrix[5] -= matrix[3]*float64(from.Min.X) + matrix[4]*float64(from.Min.Y)
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	xdraw.NearestNeighbor.Transform(out, matrix, source, from, xdraw.Src, nil)
	return out
}

func onWhite(picture *image.RGBA) image.Image {
	if picture.Opaque() {
		return picture
	}
	out := image.NewRGBA(picture.Bounds())
	xdraw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, xdraw.Src)
	xdraw.Draw(out, out.Bounds(), picture, picture.Bounds().Min, xdraw.Over)
	return out
}

// jpegOrientation reads the EXIF orientation (1 to 8) that a camera records
// instead of turning the pixels. It returns 1 when there is none.
func jpegOrientation(data []byte) int {
	for at := 2; at+4 <= len(data) && data[at] == 0xff; {
		marker, size := data[at+1], int(binary.BigEndian.Uint16(data[at+2:]))
		if marker == 0xda || size < 2 || at+2+size > len(data) {
			break
		}
		segment := data[at+4 : at+2+size]
		at += 2 + size
		if marker != 0xe1 || !bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			continue
		}
		tiff := segment[6:]
		if len(tiff) < 8 {
			break
		}
		var order binary.ByteOrder = binary.BigEndian
		if tiff[0] == 'I' {
			order = binary.LittleEndian
		}
		directory := int64(order.Uint32(tiff[4:]))
		if directory+2 > int64(len(tiff)) {
			break
		}
		entries := tiff[directory+2:]
		for range order.Uint16(tiff[directory:]) {
			if len(entries) < 12 {
				break
			}
			if order.Uint16(entries) == 0x0112 {
				if turn := int(order.Uint16(entries[8:])); turn >= 1 && turn <= 8 {
					return turn
				}
				break
			}
			entries = entries[12:]
		}
		break
	}
	return 1
}
