package fileindex

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"unicode"
	"unicode/utf8"
)

// FoldInto writes text with each rune in lower case to dst. A rune whose
// lower case has another UTF-8 length stays as it is, so each byte offset in
// dst is the offset of the same byte in text.
func FoldInto(dst, text []byte) []byte {
	dst = slices.Grow(dst[:0], len(text))
	for i := 0; i < len(text); {
		c := text[i]
		if c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			dst = append(dst, c)
			i++
			continue
		}
		r, n := utf8.DecodeRune(text[i:])
		if l := unicode.ToLower(r); l != r && utf8.RuneLen(l) == n {
			dst = utf8.AppendRune(dst, l)
		} else {
			dst = append(dst, text[i:i+n]...)
		}
		i += n
	}
	return dst
}

// Search describes one bounded literal scan, forward or backward. Without
// MatchCase, capital and small letters are equal.
type Search struct {
	Query     string
	End       int64
	Backward  bool
	MatchCase bool
}

// SearchBytes bounds the main span. Reads overlap by one less than the
// query length so a match can straddle either an I/O or a batch boundary.
const SearchBytes = 16 * PageSize

// Find returns an absolute byte position or -1. No source bytes leave the host.
func Find(ctx context.Context, r io.ReaderAt, start, size int64, s Search) (int64, error) {
	q := []byte(s.Query)
	if start < 0 || s.End < start || s.End > size || s.End-start > SearchBytes+int64(len(q)) || len(q) == 0 || len(q) > 64<<10 {
		return -1, errors.New("invalid file search range")
	}
	if !s.MatchCase {
		q = FoldInto(nil, q)
	}
	width := int64(PageSize + len(q) - 1)
	buf := make([]byte, min(width, s.End-start))
	var folded []byte
	for lo, hi := start, s.End; hi-lo >= int64(len(q)); {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		at := lo
		if s.Backward {
			at = max(lo, hi-width)
		}
		chunk := buf[:min(width, hi-lo)]
		if _, err := r.ReadAt(chunk, at); err != nil {
			return -1, err
		}
		if !s.MatchCase {
			folded = FoldInto(folded, chunk)
			chunk = folded
		}
		var i int
		if s.Backward {
			i = bytes.LastIndex(chunk, q)
			hi -= PageSize
		} else {
			i = bytes.Index(chunk, q)
			lo += PageSize
		}
		if i >= 0 {
			return at + int64(i), nil
		}
	}
	return -1, nil
}
