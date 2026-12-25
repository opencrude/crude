package browsersession

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"io"
	"strconv"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

// This file decodes the part of the Kitty graphics protocol that a browser
// can show: images sent directly in the stream (PNG, RGB or RGBA, optionally
// zlib-compressed) and virtual placements that Unicode placeholder cells
// show. Crude's own renderer uses exactly this part. The page draws the
// placeholder cells over the terminal; see crude.js.

// ChangeKind says which part of a GraphicsChange is set.
type ChangeKind uint8

// The kinds of change the page's image layer receives.
const (
	ChangeImage  ChangeKind = iota + 1 // an image's pixels arrived
	ChangePlace                        // a virtual placement was set
	ChangeDelete                       // placements, or images, were removed
)

// GraphicsChange is one update for the page's image layer.
type GraphicsChange struct {
	Kind ChangeKind
	ID   uint32
	// changeImage. format is "file" (data is a PNG file, or another one that a
	// browser reads) or "rgba" (data is width*height*4 bytes).
	Format        string
	Width, Height int
	Data          []byte
	// changePlace: the box in cells and the source rectangle in pixels;
	// zero means the default.
	Placement                 uint32
	Cols, Rows                int
	SourceX, SourceY          int
	SourceWidth, SourceHeight int
	// changeDelete: all images (id zero) or one; keepImage removes only the
	// placements.
	KeepImage bool
}

const (
	maxImageBytes  = 32 << 20 // decoded, per image
	maxImageSide   = 10000
	maxImages      = 1024
	maxUploadBytes = 48 << 20 // base64 of one image across its chunks
)

type upload struct {
	id, number uint32
	quiet      int
	format     int
	width      int
	height     int
	compressed bool
	query      bool
	place      bool
	keys       graphicsKeys
	data       []byte // base64 text of the chunks so far
	failed     string // first error, reported at the last chunk
}

type imageDecoder struct {
	images  map[uint32]uint32 // stored id to its image number, or zero
	numbers map[uint32]uint32 // image number to the id this terminal chose
	nextID  uint32
	pending *upload
}

func newImageDecoder() imageDecoder {
	return imageDecoder{images: map[uint32]uint32{}, numbers: map[uint32]uint32{}, nextID: 1 << 31}
}

// graphicsKeys holds a command's control data, as key=value pairs.
type graphicsKeys map[byte]string

func parseGraphicsKeys(control []byte) (graphicsKeys, bool) {
	keys := graphicsKeys{}
	if len(control) == 0 {
		return keys, true
	}
	for field := range bytes.SplitSeq(control, []byte(",")) {
		if len(field) < 3 || field[1] != '=' {
			return nil, false
		}
		keys[field[0]] = string(field[2:])
	}
	return keys, true
}

func (k graphicsKeys) number(key byte) (int, bool) {
	v, ok := k[key]
	if !ok {
		return 0, true
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > 1<<32-1 {
		return 0, false
	}
	return int(n), true
}

// run handles one command (the bytes between ESC _ G and ESC \). It returns
// the page's updates and the terminal's response, if any.
func (d *imageDecoder) run(command []byte) ([]GraphicsChange, []byte) {
	control, payload, _ := bytes.Cut(command, []byte(";"))
	keys, ok := parseGraphicsKeys(control)
	if !ok {
		return nil, nil // no id to answer to
	}
	action := keys['a']
	if action == "" {
		action = "t"
	}
	if d.pending != nil && keys['a'] == "" && keys['i'] == "" && keys['I'] == "" {
		return d.chunk(keys, payload)
	}
	d.pending = nil
	switch action {
	case "t", "T", "q":
		return d.transmit(action, keys, payload)
	case "p":
		return d.put(keys)
	case "d":
		return d.remove(keys), nil
	default:
		id, _ := keys.number('i')
		number, _ := keys.number('I')
		quiet, _ := keys.number('q')
		return nil, response(uint32(id), uint32(number), keys['p'], quiet, "EINVAL:unsupported action")
	}
}

func (d *imageDecoder) transmit(action string, keys graphicsKeys, payload []byte) ([]GraphicsChange, []byte) {
	u := &upload{keys: keys, query: action == "q", place: action == "T"}
	id, ok1 := keys.number('i')
	number, ok2 := keys.number('I')
	quiet, ok3 := keys.number('q')
	format, ok4 := keys.number('f')
	width, ok5 := keys.number('s')
	height, ok6 := keys.number('v')
	u.id, u.number, u.quiet, u.format, u.width, u.height = uint32(id), uint32(number), quiet, format, width, height
	if u.format == 0 {
		u.format = 32
	}
	switch {
	case !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6:
		u.failed = "EINVAL:bad number"
	case id != 0 && number != 0:
		u.failed = "EINVAL:both id and number"
	case keys['t'] != "" && keys['t'] != "d":
		u.failed = "EINVAL:only direct transmission is supported"
	case keys['o'] != "" && keys['o'] != "z":
		u.failed = "EINVAL:unknown compression"
	case u.format != 24 && u.format != 32 && u.format != 100:
		u.failed = "EINVAL:unknown format"
	}
	u.compressed = keys['o'] == "z"
	d.pending = u
	return d.chunk(keys, payload)
}

func (d *imageDecoder) chunk(keys graphicsKeys, payload []byte) ([]GraphicsChange, []byte) {
	u := d.pending
	if q, ok := keys.number('q'); ok && q > u.quiet {
		u.quiet = q
	}
	if u.failed == "" {
		if len(u.data)+len(payload) > maxUploadBytes {
			u.failed, u.data = "EFBIG:image is too large", nil
		} else {
			u.data = append(u.data, payload...)
		}
	}
	if keys['m'] == "1" {
		return nil, nil
	}
	d.pending = nil
	return d.finish(u)
}

func (d *imageDecoder) finish(u *upload) ([]GraphicsChange, []byte) {
	if u.failed == "" && u.id == 0 && !u.query {
		u.id = d.newID()
	}
	var image GraphicsChange
	if u.failed == "" {
		var err error
		image, err = decodeImage(u)
		if err != nil {
			u.failed = err.Error()
		}
	}
	if u.failed != "" || u.query {
		return nil, response(u.id, u.number, u.keys['p'], u.quiet, u.failed)
	}
	if _, known := d.images[u.id]; !known {
		if len(d.images) >= maxImages {
			return nil, response(u.id, u.number, u.keys['p'], u.quiet, "ENOSPC:too many images")
		}
		// Publish a number only once its image is stored. Replacing
		// pixels by explicit id keeps the image's existing number.
		d.images[u.id] = u.number
		if u.number != 0 {
			d.numbers[u.number] = u.id
		}
	}
	changes := []GraphicsChange{image}
	if u.place {
		place, failed := d.placement(u.id, u.keys)
		if failed != "" {
			return changes, response(u.id, u.number, u.keys['p'], u.quiet, failed)
		}
		changes = append(changes, place)
	}
	return changes, response(u.id, u.number, u.keys['p'], u.quiet, "")
}

func (d *imageDecoder) newID() uint32 {
	for {
		d.nextID++
		if d.nextID == 0 {
			d.nextID = 1 << 31
		}
		if _, used := d.images[d.nextID]; !used {
			return d.nextID
		}
	}
}

func (d *imageDecoder) put(keys graphicsKeys) ([]GraphicsChange, []byte) {
	id, ok1 := keys.number('i')
	number, ok2 := keys.number('I')
	quiet, _ := keys.number('q')
	if !ok1 || !ok2 {
		return nil, nil
	}
	target := uint32(id)
	if target == 0 && number != 0 {
		target = d.numbers[uint32(number)]
	}
	if _, ok := d.images[target]; !ok || target == 0 {
		return nil, response(uint32(id), uint32(number), keys['p'], quiet, "ENOENT:no such image")
	}
	place, failed := d.placement(target, keys)
	if failed != "" {
		return nil, response(uint32(id), uint32(number), keys['p'], quiet, failed)
	}
	return []GraphicsChange{place}, response(uint32(id), uint32(number), keys['p'], quiet, "")
}

func (d *imageDecoder) placement(id uint32, keys graphicsKeys) (GraphicsChange, string) {
	if keys['U'] != "1" {
		return GraphicsChange{}, "ENOTSUPPORTED:this terminal shows images only in Unicode placeholder cells"
	}
	values := map[byte]int{}
	for _, key := range []byte("pcrxywh") {
		n, ok := keys.number(key)
		if !ok || n < 0 || n > maxImageSide {
			return GraphicsChange{}, "EINVAL:bad placement"
		}
		values[key] = n
	}
	return GraphicsChange{
		Kind: ChangePlace, ID: id, Placement: uint32(values['p']),
		Cols: values['c'], Rows: values['r'],
		SourceX: values['x'], SourceY: values['y'], SourceWidth: values['w'], SourceHeight: values['h'],
	}, ""
}

func (d *imageDecoder) remove(keys graphicsKeys) []GraphicsChange {
	what := keys['d']
	if what == "" {
		what = "a"
	}
	keep := what[0] >= 'a' && what[0] <= 'z'
	switch what {
	case "a", "A":
		if !keep {
			clear(d.images)
			clear(d.numbers)
		}
		return []GraphicsChange{{Kind: ChangeDelete, KeepImage: keep}}
	case "i", "I", "n", "N":
		var id uint32
		if what == "i" || what == "I" {
			n, ok := keys.number('i')
			if !ok {
				return nil
			}
			id = uint32(n)
		} else {
			n, ok := keys.number('I')
			if !ok {
				return nil
			}
			id = d.numbers[uint32(n)]
		}
		if id == 0 {
			return nil
		}
		if !keep {
			if number := d.images[id]; number != 0 && d.numbers[number] == id {
				delete(d.numbers, number)
			}
			delete(d.images, id)
		}
		return []GraphicsChange{{Kind: ChangeDelete, ID: id, KeepImage: keep}}
	}
	// Deletes by cell position or z-index name placements that sit in
	// cells; virtual placements are not there.
	return nil
}

// response formats the terminal's answer. A command with neither id nor
// number gets none; quiet 1 drops OK answers and quiet 2 drops all.
func response(id, number uint32, placement string, quiet int, failure string) []byte {
	if id == 0 && number == 0 || quiet >= 2 || failure == "" && quiet >= 1 {
		return nil
	}
	b := []byte("\x1b_G")
	if id != 0 {
		b = append(b, "i="...)
		b = strconv.AppendUint(b, uint64(id), 10)
	}
	if number != 0 {
		if id != 0 {
			b = append(b, ',')
		}
		b = append(b, "I="...)
		b = strconv.AppendUint(b, uint64(number), 10)
	}
	if n, err := strconv.ParseUint(placement, 10, 32); err == nil && n != 0 {
		b = append(b, ",p="...)
		b = strconv.AppendUint(b, n, 10)
	}
	b = append(b, ';')
	if failure == "" {
		failure = "OK"
	}
	b = append(b, failure...)
	return append(b, "\x1b\\"...)
}

var errImageData = errors.New("ENODATA:image data does not match its format")

func decodeImage(u *upload) (GraphicsChange, error) {
	raw := make([]byte, base64.StdEncoding.DecodedLen(len(u.data)))
	n, err := base64.StdEncoding.Decode(raw, u.data)
	if err != nil {
		// Some programs leave out the padding of the last chunk.
		trimmed := bytes.TrimRight(u.data, "=")
		raw = make([]byte, base64.RawStdEncoding.DecodedLen(len(trimmed)))
		n, err = base64.RawStdEncoding.Decode(raw, trimmed)
		if err != nil {
			return GraphicsChange{}, errors.New("EINVAL:bad base64")
		}
	}
	raw = raw[:n]
	if u.compressed {
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return GraphicsChange{}, errors.New("EINVAL:bad zlib data")
		}
		raw, err = io.ReadAll(io.LimitReader(zr, maxImageBytes+1))
		if err != nil {
			return GraphicsChange{}, errors.New("EINVAL:bad zlib data")
		}
	}
	if len(raw) > maxImageBytes {
		return GraphicsChange{}, errors.New("EFBIG:image is too large")
	}
	change := GraphicsChange{Kind: ChangeImage, ID: u.id}
	switch u.format {
	case 100:
		width, height, ok := pictureSize(raw)
		if !ok {
			return GraphicsChange{}, errImageData
		}
		change.Format, change.Width, change.Height, change.Data = "file", width, height, raw
	case 24, 32:
		if u.width <= 0 || u.height <= 0 || u.width > maxImageSide || u.height > maxImageSide {
			return GraphicsChange{}, errors.New("EINVAL:bad image size")
		}
		depth := u.format / 8
		if len(raw) != u.width*u.height*depth {
			return GraphicsChange{}, errImageData
		}
		rgba := raw
		if depth == 3 {
			rgba = make([]byte, 0, u.width*u.height*4)
			for i := 0; i < len(raw); i += 3 {
				rgba = append(rgba, raw[i], raw[i+1], raw[i+2], 0xff)
			}
		}
		change.Format, change.Width, change.Height, change.Data = "rgba", u.width, u.height, rgba
	}
	return change, nil
}

// pictureSize reads the size of an image file. The protocol names only PNG. The
// shell of a browser sends the files of its image viewer as they are.
func pictureSize(data []byte) (width, height int, ok bool) {
	if width, height, ok = pngSize(data); ok {
		return width, height, true
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format == "png" || config.Width <= 0 || config.Height <= 0 || config.Width > maxImageSide || config.Height > maxImageSide {
		return 0, 0, false
	}
	return config.Width, config.Height, true
}

// pngSize reads the size from a PNG header.
func pngSize(data []byte) (width, height int, ok bool) {
	const signature = "\x89PNG\r\n\x1a\n"
	if len(data) < 24 || string(data[:8]) != signature || string(data[12:16]) != "IHDR" {
		return 0, 0, false
	}
	w, h := binary.BigEndian.Uint32(data[16:20]), binary.BigEndian.Uint32(data[20:24])
	if w == 0 || h == 0 || w > maxImageSide || h > maxImageSide {
		return 0, 0, false
	}
	return int(w), int(h), true
}
