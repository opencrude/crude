package tea

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"image"
	"io"

	"github.com/charmbracelet/x/ansi/sixel"
)

const maxTerminalImageBytes = 64 << 20

// ImageProtocol selects the negotiated output protocol. ImageKitty is the
// default for placement descriptors; screens without support use ImageNone.
type ImageProtocol uint8

const (
	ImageKitty ImageProtocol = iota
	ImageSixel
	ImageNone
)

// TerminalImage is an immutable image resource. Construct it off the Update goroutine
// and retain it across frames. The renderer prepares protocol output only when
// needed and its single writer owns publication.
// Its zero value is not a valid resource.
type TerminalImage struct {
	id       uint32
	source   uint32 // immutable pixel identity, shared by placement copies
	preview  uint32 // earlier resolution of exactly the same drawing
	png      string
	pixels   image.Image
	tile     *sixel.Quantized // opaque, native-size pixels prepared before publication
	variants []sixelVariant   // small transparent tiles, flattened over exact backgrounds
}

// Refines retains an earlier resolution's identity, not its backing pixels.
// The writer may hold that drawing until the full raster is ready.
func (i *TerminalImage) Refines(preview *TerminalImage) *TerminalImage {
	if i == nil || preview == nil || preview == i {
		return i
	}
	next := *i
	next.preview = preview.sourceID()
	return &next
}

// NewTerminalImage assigns an immutable image ID and copies any supplied PNG.
// Kitty needs a bounded PNG; Sixel needs only the decoded pixels. At least one
// must be present. Supplied pixels are retained, not copied, and must be immutable.
func NewTerminalImage(pngData []byte, pixels image.Image) *TerminalImage {
	if len(pngData) == 0 && pixels == nil || len(pngData) > maxTerminalImageBytes {
		return nil
	}
	return (&TerminalImage{png: string(pngData), pixels: pixels}).NewPlacementResource()
}

// NewSixelTile prepares a document tile on its drawing worker, including
// prefetched tiles. Transparency, scaling and oversized grids still require
// the renderer's background-aware, clipped preparation.
func NewSixelTile(ctx context.Context, pixels *image.RGBA) (*TerminalImage, error) {
	if pixels == nil {
		return nil, nil
	}
	img := NewTerminalImage(nil, pixels)
	if img == nil || pixels.Rect.Min != (image.Point{}) ||
		!SixelSizeSupported(pixels.Rect.Dx(), pixels.Rect.Dy(), 1, 1) || !pixels.Opaque() {
		return img, nil
	}
	q, err := (&sixel.Encoder{Dither: true}).Quantize(ctx, pixels)
	if err != nil {
		return nil, err
	}
	img.tile = q
	return img, nil
}

// WritePNG copies the already encoded image to w, when available. It lets
// a document cache store exactly the bytes the terminal receives.
func (i *TerminalImage) WritePNG(w io.Writer) bool {
	if i == nil || i.png == "" {
		return false
	}
	_, err := io.WriteString(w, i.png)
	return err == nil
}

// NewPlacementResource shares immutable bytes but assigns an independent
// terminal identity so simultaneous views can have different crops and zoom.
func (i *TerminalImage) NewPlacementResource() *TerminalImage {
	if i == nil {
		return nil
	}
	var b [4]byte
	var id uint32
	for id == 0 {
		if _, err := rand.Read(b[:]); err != nil {
			return nil
		}
		id = binary.BigEndian.Uint32(b[:])
	}
	source := i.sourceID()
	if source == 0 {
		source = id
	}
	return &TerminalImage{id: id, source: source, png: i.png, pixels: i.pixels, tile: i.tile, variants: i.variants}
}

func (i *TerminalImage) sourceID() uint32 {
	if i != nil && i.source != 0 {
		return i.source
	}
	return i.ID()
}

// ID returns the immutable terminal image ID, or zero for a nil resource.
func (i *TerminalImage) ID() uint32 {
	if i == nil {
		return 0
	}
	return i.id
}

// ImagePlacement describes an image grid carried by Unicode-placeholder cells.
// Nonpositive geometry and nil/zero-value resources are ignored. Include each
// resource at most once per view; the first valid descriptor wins.
type ImagePlacement struct {
	// KeepUpload lets the writer reuse a document picture after its placeholder cells disappear.
	KeepUpload    bool
	Image         *TerminalImage
	Columns, Rows int
	Protocol      ImageProtocol
	// Sixel needs measured cell pixels. Kitty scales at the terminal instead.
	CellWidth, CellHeight int

	// SourceX, SourceY, SourceWidth and SourceHeight select a rectangle in
	// original image pixels, relative to the PNG's top-left corner. All zero
	// selects the entire image, preserving the default placement behavior.
	// Otherwise the origin must be nonnegative and both sizes positive. Values
	// must fit the protocol's unsigned 32-bit fields. The terminal intersects
	// the rectangle with the image bounds. Kitty selects it without reupload;
	// Sixel prepares only the visible crop.
	SourceX, SourceY, SourceWidth, SourceHeight int

	// VirtualColumns and VirtualRows fit the image into a larger virtual grid
	// of cells, and OffsetColumn and OffsetRow place this placement's
	// Columns × Rows window inside it. All zero means the window is the whole
	// grid. Sixel only: a zoomed image larger than the 297-cell marker range
	// then paints any window at the exact scale and pan position. Kitty
	// selects source rectangles instead and rejects these fields.
	VirtualColumns, VirtualRows int
	OffsetColumn, OffsetRow     int
}

// Supports reports whether this immutable resource can be painted by protocol.
func (i *TerminalImage) Supports(protocol ImageProtocol) bool {
	return i != nil && i.id != 0 && (protocol == ImageKitty && i.png != "" || protocol == ImageSixel && i.pixels != nil)
}

func (p ImagePlacement) valid() bool {
	if !p.Image.Supports(p.Protocol) || p.Columns <= 0 || p.Rows <= 0 {
		return false
	}
	if p.Protocol == ImageSixel && (p.CellWidth <= 0 || p.CellWidth > 1024 || p.CellHeight <= 0 || p.CellHeight > 1024) {
		return false
	}
	if p.hasVirtualGrid() && (p.Protocol != ImageSixel || p.OffsetColumn < 0 || p.OffsetRow < 0 ||
		p.OffsetColumn > p.VirtualColumns-p.Columns || p.OffsetRow > p.VirtualRows-p.Rows) {
		return false
	}
	if !p.hasSourceRect() {
		return true
	}
	return p.SourceX >= 0 && p.SourceY >= 0 && p.SourceWidth > 0 && p.SourceHeight > 0 &&
		uint64(p.SourceX) <= 1<<32-1 && uint64(p.SourceY) <= 1<<32-1 &&
		uint64(p.SourceWidth) <= 1<<32-1 && uint64(p.SourceHeight) <= 1<<32-1
}

func (p ImagePlacement) hasVirtualGrid() bool {
	return p.VirtualColumns != 0 || p.VirtualRows != 0 || p.OffsetColumn != 0 || p.OffsetRow != 0
}

// virtualGrid returns the grid the image is fitted to and this placement's
// origin in it.
func (p ImagePlacement) virtualGrid() (size, origin image.Point) {
	if !p.hasVirtualGrid() {
		return image.Pt(p.Columns, p.Rows), image.Point{}
	}
	return image.Pt(p.VirtualColumns, p.VirtualRows), image.Pt(p.OffsetColumn, p.OffsetRow)
}

func (p ImagePlacement) hasSourceRect() bool {
	return p.SourceX != 0 || p.SourceY != 0 || p.SourceWidth != 0 || p.SourceHeight != 0
}

func imagePlacementsEqual(a, b []ImagePlacement) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
