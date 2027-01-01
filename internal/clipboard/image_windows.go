//go:build windows

package clipboard

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"syscall"
	"unsafe"

	"golang.org/x/image/bmp"
)

const cFmtDIB = uintptr(8)

var (
	registerClipboardFormat    = user32.MustFindProc("RegisterClipboardFormatW")
	isClipboardFormatAvailable = user32.MustFindProc("IsClipboardFormatAvailable")
	gSize                      = kernel32.MustFindProc("GlobalSize")
)

// readImage returns the picture on the clipboard as PNG. It asks Windows
// itself: a helper program such as PowerShell takes from half a second to
// several seconds to start, and every paste asks for a picture first, also a
// paste of plain text.
//
// Browsers, Office and the Snipping Tool offer the original PNG under the name
// "PNG". Windows makes CF_DIB from every other kind of picture.
func readImage() ([]byte, error) {
	if name, err := syscall.UTF16PtrFromString("PNG"); err == nil {
		if format, _, _ := registerClipboardFormat.Call(uintptr(unsafe.Pointer(name))); format != 0 {
			if data, err := readFormat(format); err == nil && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
				return data, nil
			}
		}
	}
	data, err := readFormat(cFmtDIB)
	if err != nil {
		return nil, err
	}
	return dibToPNG(data)
}

// readFormat copies one format and lets go of the clipboard at once, so other
// programs never wait for the work that follows.
func readFormat(format uintptr) ([]byte, error) {
	if available, _, _ := isClipboardFormatAvailable.Call(format); available == 0 {
		return nil, errUnavailable
	}
	if err := openClipboardWithRetry(0); err != nil {
		return nil, err
	}
	defer func() { _, _, _ = closeClipboard.Call() }()
	hMem, _, _ := getClipboardData.Call(format)
	if hMem == 0 {
		return nil, errUnavailable
	}
	size, _, _ := gSize.Call(hMem)
	p, _, _ := gLock.Call(hMem)
	if p == 0 || size == 0 {
		return nil, errUnavailable
	}
	defer func() { _, _, _ = gUnlock.Call(hMem) }()
	var ptr *byte
	*(*uintptr)(unsafe.Pointer(&ptr)) = p
	return bytes.Clone(unsafe.Slice(ptr, size)), nil
}

// dibToPNG encodes a device-independent bitmap. That is a .bmp file without
// its first 14 bytes, so the BMP decoder reads it once they are there.
func dibToPNG(dib []byte) ([]byte, error) {
	const (
		fileHeader = 14
		infoHeader = 40
		bitfields  = 3
	)
	le := binary.LittleEndian
	if len(dib) < infoHeader || le.Uint32(dib) != infoHeader {
		return nil, errUnsupported
	}
	info, rest := bytes.Clone(dib[:infoHeader]), dib[infoHeader:]
	depth, colors := le.Uint16(info[14:]), le.Uint32(info[32:])
	if le.Uint32(info[16:]) == bitfields {
		// The usual masks, red to blue, mean the same as no masks at all.
		if len(rest) < 12 || le.Uint32(rest) != 0xff0000 || le.Uint32(rest[4:]) != 0xff00 || le.Uint32(rest[8:]) != 0xff {
			return nil, errUnsupported
		}
		le.PutUint32(info[16:], 0)
		rest = rest[12:]
	}
	offset := uint32(fileHeader + infoHeader)
	if depth <= 8 {
		if colors == 0 {
			colors = 1 << depth
		}
		offset += 4 * min(colors, 256)
	}
	file := make([]byte, fileHeader, fileHeader+infoHeader+len(rest))
	copy(file, "BM")
	le.PutUint32(file[2:], uint32(cap(file)))
	le.PutUint32(file[10:], offset)
	picture, err := bmp.Decode(bytes.NewReader(append(append(file, info...), rest...)))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	// A person waits for this. The fast level is several times quicker for a
	// screenshot, and lossless as every level is.
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	err = encoder.Encode(&out, picture)
	return out.Bytes(), err
}
