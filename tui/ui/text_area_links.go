package ui

import (
	"strings"
	"unicode/utf8"

	"crude/tui/cell"
	"crude/tui/rendering"
)

// A read-only text that shows prose links its web addresses and file
// references as every other surface does (see link.go): they look like
// links, and a click without a drag runs LinkAction. Links are found line by
// line when a line is painted or clicked, so long text costs only the lines
// in view.

// textAreaLinks is the link state of one text area.
type textAreaLinks struct {
	on       bool
	revision uint64
	lines    map[int][]textAreaLink // per logical line, for revision
	press    *cell.Link             // the link under a plain left press
}

// textAreaLink is one link of a logical line: runes [start, end).
type textAreaLink struct {
	start, end int
	link       *cell.Link
}

// SetLinks makes the read-only text link its web addresses and file
// references. Prose readers turn it on (TextReader does); code, diff and path
// views keep it off. Editable text never shows links.
func (t *TextArea) SetLinks(on bool) {
	t.links.on = on
	t.links.lines, t.links.press = nil, nil
}

// SetLinkedValue lays out a bounded read-only message using display labels.
// Seed the normal link cache with the original destinations, not reparsed
// shortened names. A replacement value invalidates it by content revision.
func (t *TextArea) SetLinkedValue(text string, paths *rendering.ProjectPaths) {
	if !t.linksShown() || paths == nil {
		t.SetValue(text)
		return
	}
	labels := FileLabels{Paths: paths, Tokens: t.tokens}
	var visible strings.Builder
	var lines map[int][]textAreaLink
	index := 0
	for line := range strings.SplitSeq(text, "\n") {
		if index > 0 {
			visible.WriteByte('\n')
		}
		label, links := labels.TextLinks(line)
		visible.WriteString(label)
		if len(links) > 0 {
			if lines == nil {
				lines = make(map[int][]textAreaLink)
			}
			lines[index] = textAreaTargets(label, links)
		}
		index++
	}
	t.SetValue(visible.String())
	t.links.revision, t.links.lines, t.links.press = t.edit.contentRevision, lines, nil
}

func (t *TextArea) linksShown() bool { return t.links.on && !t.TextEditable() }

// hoveredLink is the link under the pointer while the text is hovered.
func (t *TextArea) hoveredLink() *cell.Link {
	if !t.hovered {
		return nil
	}
	return t.linkAt(t.hoverFlat)
}

// lineLinks returns the links of logical line li, found once per content
// revision.
func (t *TextArea) lineLinks(li int) []textAreaLink {
	if !t.linksShown() || li < 0 || li >= len(t.edit.buf) {
		return nil
	}
	if t.links.lines == nil || t.links.revision != t.edit.contentRevision {
		t.links.lines, t.links.revision = make(map[int][]textAreaLink), t.edit.contentRevision
	}
	if found, ok := t.links.lines[li]; ok {
		return found
	}
	line := string(t.edit.buf[li])
	found := textAreaTargets(line, rendering.TextLinks(line))
	t.links.lines[li] = found
	return found
}

func textAreaTargets(line string, links []rendering.TextLink) []textAreaLink {
	var found []textAreaLink
	runes, at := 0, 0
	for _, l := range links {
		runes += utf8.RuneCountInString(line[at:l.Start])
		start := runes
		runes += utf8.RuneCountInString(line[l.Start:l.End])
		at = l.End
		found = append(found, textAreaLink{start: start, end: runes, link: l.Link})
	}
	return found
}

// linkAt returns the link that holds the grapheme at flat rune offset pos.
func (t *TextArea) linkAt(pos int) *cell.Link {
	if !t.linksShown() || pos < 0 {
		return nil
	}
	li, col := t.edit.flatToLineCol(pos)
	return linkAtColumn(t.lineLinks(li), col)
}

func linkAtColumn(links []textAreaLink, col int) *cell.Link {
	for _, l := range links {
		if l.start <= col && col < l.end {
			return l.link
		}
	}
	return nil
}
