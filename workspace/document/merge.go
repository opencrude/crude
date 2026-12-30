package document

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"crude/text/textdiff"
	"crude/text/textencoding"
)

// TextEdits returns exact line edits only after reconstructing the entire result.
// Diff failure is a conflict, never permission to omit a hunk.
func TextEdits(before, after []byte) ([]Edit, error) {
	if !utf8.Valid(before) || !utf8.Valid(after) || bytes.IndexByte(before, 0) >= 0 || bytes.IndexByte(after, 0) >= 0 {
		return nil, errors.New("non-text merge")
	}
	if bytes.Equal(before, after) {
		return nil, nil
	}
	lines := textdiff.Lines(string(before))
	edits := []Edit{}
	for _, h := range textdiff.Hunks(string(before), string(after)) {
		if h.OldStart > len(lines) || h.OldStart+len(h.OldLines) > len(lines) {
			return nil, errors.New("invalid diff")
		}
		start := len(strings.Join(lines[:h.OldStart], ""))
		end := start + len(strings.Join(h.OldLines, ""))
		if string(before[start:end]) != strings.Join(h.OldLines, "") {
			return nil, errors.New("inexact diff")
		}
		replacement := []byte(strings.Join(h.NewLines, ""))
		// Retain equal context (especially line terminators) outside the edit's
		// ownership span so adjacent line changes do not falsely overlap.
		old := before[start:end]
		prefix := 0
		for prefix < len(old) && prefix < len(replacement) && old[prefix] == replacement[prefix] {
			prefix++
		}
		for prefix > 0 && prefix < len(old) && !utf8.RuneStart(old[prefix]) {
			prefix--
		}
		suffix := 0
		for suffix < len(old)-prefix && suffix < len(replacement)-prefix && old[len(old)-suffix-1] == replacement[len(replacement)-suffix-1] {
			suffix++
		}
		for suffix > 0 && !utf8.RuneStart(old[len(old)-suffix]) {
			suffix--
		}
		edits = append(edits, Edit{Start: start + prefix, End: end - suffix, Text: string(replacement[prefix : len(replacement)-suffix])})
	}
	actual, _, err := Apply(before, edits)
	if err != nil || !bytes.Equal(actual, after) {
		return nil, errors.New("incomplete diff")
	}
	return edits, nil
}

// MergeText rebases text edits while retaining the independently selected
// disk encoding. Two conflicting encoding changes are a real merge conflict;
// a one-sided conversion does not prevent merging unrelated text edits.
func MergeText(base, proposed, current []byte) ([]byte, error) {
	b, be, err := textencoding.DecodeText(base)
	if err != nil {
		return nil, err
	}
	p, pe, err := textencoding.DecodeText(proposed)
	if err != nil {
		return nil, err
	}
	c, ce, err := textencoding.DecodeText(current)
	if err != nil {
		return nil, err
	}
	encoding := ce
	if ce == be {
		encoding = pe
	} else if pe != be && pe != ce {
		return nil, errors.New("both versions changed the file encoding")
	}
	wanted, err := TextEdits(b, p)
	if err != nil {
		return nil, err
	}
	newer, err := TextEdits(b, c)
	if err != nil {
		return nil, err
	}
	rebased, err := Rebase(wanted, newer)
	if err != nil {
		return nil, err
	}
	if len(rebased) != 0 {
		c, _, err = Apply(c, rebased)
		if err != nil {
			return nil, err
		}
	}
	return textencoding.EncodeText(c, encoding)
}
