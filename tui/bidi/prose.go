package bidi

import (
	"strings"
	"unicode"

	gt "github.com/go-text/typesetting/bidi"
)

// ProseDirection estimates a paragraph base for rendered prose, not for code
// or UI labels. Each space-delimited word gets at most one vote, regardless
// of its length. A lone word or a tie inherits a known enclosing block.
// Without one, the first word breaks a tie.
// A leading directional mark is an explicit choice. The second result tells
// containers whether they saw no evidence, a lone word, or a phrase.
func ProseDirection(text string, enclosing Direction) (Direction, int) {
	var left, right, depth int
	first := Auto
	for word := range strings.FieldsSeq(text) {
		// An address identifies a target; its spelling is not prose. Still read
		// isolate controls in it, since an isolate can span several words.
		address := strings.HasPrefix(word, "https://") || strings.HasPrefix(word, "http://") || strings.HasPrefix(word, "mailto:")
		voted := false
		for _, r := range word {
			switch r {
			case '\u2066', '\u2067', '\u2068':
				depth++
				continue
			case '\u2069':
				if depth > 0 {
					depth--
				}
				continue
			}
			if depth != 0 || address || voted {
				continue
			}
			if first == Auto {
				switch r {
				case '\u200e':
					return LeftToRight, 2
				case '\u200f', '\u061c':
					return RightToLeft, 2
				}
			}
			if !unicode.IsLetter(r) {
				continue
			}
			dir := LeftToRight
			switch gt.LookupClass(r) {
			case gt.L:
				left++
			case gt.R, gt.AL:
				right++
				dir = RightToLeft
			default:
				continue
			}
			if first == Auto {
				first = dir
			}
			voted = true
		}
	}
	switch {
	case enclosing != Auto && left+right == 1:
		return enclosing, 1
	case right > left:
		return RightToLeft, left + right
	case left > right:
		return LeftToRight, left + right
	case enclosing != Auto:
		return enclosing, left + right
	default:
		return first, left + right
	}
}
