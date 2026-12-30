package fileicons

import (
	"encoding/base64"
	"sync"
	"unicode/utf8"
)

// The icons of Nerd Fonts 3 are in two private areas of Unicode.
const (
	firstArea, firstAreaEnd   = 0xe000, 0xf900
	secondArea, secondAreaEnd = 0xf0000, 0xf1b00

	// IconCount is the number of code points in both areas.
	IconCount = firstAreaEnd - firstArea + secondAreaEnd - secondArea
)

// IconAt is the code point of icon i, from 0 up to IconCount.
func IconAt(i int) rune {
	if i < firstAreaEnd-firstArea {
		return rune(firstArea + i)
	}
	return rune(secondArea + i - (firstAreaEnd - firstArea))
}

var wideIconBits = sync.OnceValue(func() []byte {
	bits, err := base64.StdEncoding.DecodeString(wideIcons)
	if err != nil {
		return nil
	}
	return bits
})

// IsWide reports whether the font of Crude draws icon so far beyond its cell
// that one space does not separate it from a word.
func IsWide(icon string) bool {
	r, size := utf8.DecodeRuneInString(icon)
	if size == 0 || size != len(icon) {
		return false
	}
	i := 0
	switch {
	case r >= firstArea && r < firstAreaEnd:
		i = int(r) - firstArea
	case r >= secondArea && r < secondAreaEnd:
		i = int(r) - secondArea + firstAreaEnd - firstArea
	default:
		return false
	}
	bits := wideIconBits()
	return i/8 < len(bits) && bits[i/8]&(1<<(i%8)) != 0
}
