//go:build windows

package clipboard

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/png"
	"testing"
)

// dib builds a bitmap as a program puts it on the clipboard.
func dib(width, height, depth int, compression uint32, parts ...[]byte) []byte {
	le := binary.LittleEndian
	out := make([]byte, 40)
	le.PutUint32(out, 40)
	le.PutUint32(out[4:], uint32(int32(width)))
	le.PutUint32(out[8:], uint32(int32(height)))
	le.PutUint16(out[12:], 1)
	le.PutUint16(out[14:], uint16(depth))
	le.PutUint32(out[16:], compression)
	return append(out, bytes.Join(parts, nil)...)
}

func words(values ...uint32) []byte {
	var out []byte
	for _, v := range values {
		out = binary.LittleEndian.AppendUint32(out, v)
	}
	return out
}

func TestClipboardBitmapBecomesPNG(t *testing.T) {
	red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	for name, data := range map[string][]byte{
		"screenshot with empty alpha": dib(1, 2, 32, 0, words(0x000000ff, 0x00ff0000)),
		"top row first":               dib(1, -2, 32, 0, words(0x00ff0000, 0x000000ff)),
		"masks after the header":      dib(1, 2, 32, 3, words(0xff0000, 0xff00, 0xff), words(0xff, 0xff0000)),
		"24 bits":                     dib(1, 2, 24, 0, []byte{255, 0, 0, 0, 0, 0, 255, 0}),
		"palette":                     dib(1, 2, 8, 0, words(0xff0000, 0xff), make([]byte, 4*254), words(1, 0)),
		"extra bytes at the end":      dib(1, 2, 32, 0, words(0xff, 0xff0000), make([]byte, 16)),
	} {
		encoded, err := dibToPNG(data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		picture, err := png.Decode(bytes.NewReader(encoded))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		top, bottom := color.RGBAModel.Convert(picture.At(0, 0)), color.RGBAModel.Convert(picture.At(0, 1))
		if top != red || bottom != blue {
			t.Errorf("%s: %v over %v", name, top, bottom)
		}
	}
	for name, data := range map[string][]byte{
		"empty": nil, "cut rows": dib(100, 100, 32, 0, make([]byte, 40)), "compressed": dib(1, 1, 8, 1, make([]byte, 2048)),
	} {
		if _, err := dibToPNG(data); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func BenchmarkClipboardScreenshot(b *testing.B) {
	rows := make([]byte, 1920*1080*4)
	for i := range rows {
		rows[i] = byte(i / 64 * 7)
	}
	data := dib(1920, 1080, 32, 0, rows)
	for b.Loop() {
		if _, err := dibToPNG(data); err != nil {
			b.Fatal(err)
		}
	}
}
