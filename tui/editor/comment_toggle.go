package editor

import (
	"errors"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"

	"crude/insight/catalog"
	"crude/insight/syntax"
	"crude/types/insight"
	"crude/types/syntaxdata"
	"crude/workspace/document"
)

// Toggle comment uses the marks of the place, not of the file: "//" is code in
// a JSX file and text between two of its tags. The syntax worker finds the
// places (insight/syntax/places.go), so a key press never parses.
//
// The second toggle gives back the exact source. Line marks go in at the
// indentation that all lines share. A language without line marks gets one pair
// around the lines, and comment marks inside the pair are kept apart with a
// backslash that the second toggle removes.

// errNoCommentMarks is the answer for a place without comments, such as JSON.
var errNoCommentMarks = errors.New("this language has no comments")

// codePlaces belongs to one source buffer and one language. Its offsets follow
// each edit until the worker reads the new text.
type codePlaces struct {
	key    languageKey
	known  bool
	places []syntaxdata.Place
	styles []syntaxdata.PlaceStyle
}

func (p *codePlaces) remap(edits []document.Edit) {
	if len(p.places) == 0 {
		return
	}
	// A linked view can still read the places of the text before.
	next := make([]syntaxdata.Place, 0, len(p.places))
	for _, place := range p.places {
		place.Start = uint32(remapLinkedOffset(int(place.Start), edits))
		place.End = uint32(remapLinkedOffset(int(place.End), edits))
		if place.Start < place.End {
			next = append(next, place)
		}
	}
	p.places = next
}

// at is the style of the place at a byte, or false in the document itself.
func (p *codePlaces) at(offset int) (syntaxdata.PlaceStyle, bool) {
	i := sort.Search(len(p.places), func(i int) bool { return int(p.places[i].End) > offset })
	if i == len(p.places) || int(p.places[i].Start) > offset || int(p.places[i].Style) >= len(p.styles) {
		return syntaxdata.PlaceStyle{}, false
	}
	return p.styles[p.places[i].Style], true
}

// installPlaces takes the places of the current source.
func (e *Editor) installPlaces(places []syntaxdata.Place, styles []syntaxdata.PlaceStyle) {
	e.buf.places = codePlaces{key: e.languageKey(), known: true, places: places, styles: styles}
}

// installCanonicalPlaces takes the places that the core published for exactly
// this source.
func (e *Editor) installCanonicalPlaces() {
	if view, ok := e.canonicalViewCurrent(); ok && e.canonicalSyntaxSource() {
		e.installPlaces(view.Syntax.Places, view.Syntax.PlaceStyles)
	}
}

// sourcePlaces are the places of the source in its language now.
func (e *Editor) sourcePlaces() codePlaces {
	places := e.buf.places
	if places.key != e.languageKey() {
		return codePlaces{}
	}
	return places
}

// commentPair is one kind of block comment.
type commentPair struct{ open, close string }

// inner are the marks that would end the comment too early. "{/*" is a "/*"
// comment in braces, so the bare "*/" ends it.
func (p commentPair) inner() commentPair {
	if strings.Contains(p.open, "/*") && strings.Contains(p.close, "*/") {
		return commentPair{"/*", "*/"}
	}
	return p
}

// commentStyle has line marks, the first one preferred, or only a pair.
type commentStyle struct {
	line []string
	pair commentPair
}

func languageComments(language catalog.Language, ok bool) commentStyle {
	style := commentStyle{}
	if !ok {
		return style
	}
	style.line = language.CommentTokens
	if b := language.BlockComment; b != nil {
		style.pair = commentPair{b.Start, b.End}
	}
	return style
}

// commentStyleAt is the style of the place at a byte.
func (e *Editor) commentStyleAt(offset int) commentStyle {
	places := e.sourcePlaces()
	place, ok := places.at(offset)
	switch {
	case !ok:
		return languageComments(e.catalogLanguage())
	case place.Open != "":
		return commentStyle{pair: commentPair{place.Open, place.Close}}
	}
	return languageComments(catalog.Current().Language(place.Language))
}

// CommentsHere names the language at the caret and reports whether it has
// comments. It is true while Crude reads the source for the first time.
func (e *Editor) CommentsHere() (language string, ok bool) {
	offset := e.buf.positionToOffset(e.buf.snapPosition(e.cursor))
	language = e.LanguageName()
	places := e.sourcePlaces()
	if place, inside := places.at(offset); inside && place.Language != "" {
		if own, known := catalog.Current().Language(place.Language); known {
			language = own.Name
		}
	}
	style := e.commentStyleAt(offset)
	return language, e.placesPending() || len(style.line) > 0 || style.pair.open != ""
}

// placesPending reports whether the first read of a document with places has
// not ended. Its marks are not known before that.
func (e *Editor) placesPending() bool {
	if e.sourcePlaces().known || e.syntaxFailed || e.syntaxStopped {
		return false
	}
	if e.canonicalSyntaxSource() {
		if state, _ := e.InsightStatus(); state != insight.Pending && state != insight.Current {
			return false // the core cannot read this source
		}
	}
	language, ok := e.catalogLanguage()
	return ok && syntax.HasPlaces(language)
}

// toggleComment runs now, or when the first read of the source ends.
func (e *Editor) toggleComment(groups []selectedLines, selections []selectionSpan) error {
	e.finishSyntax()
	e.installCanonicalPlaces()
	if e.placesPending() {
		e.pendingComment, e.pendingCommentRevision = !e.pendingComment || e.pendingCommentRevision != e.Revision(), e.Revision()
		return nil
	}
	e.pendingComment = false
	return e.applyCommentLines(groups, selections)
}

// runPendingComment runs a toggle that waited. A later edit cancels it.
func (e *Editor) runPendingComment() {
	if !e.pendingComment || !e.open {
		return
	}
	if e.pendingCommentRevision != e.Revision() {
		e.pendingComment = false
		return
	}
	if !e.placesPending() {
		_ = e.applyNativeLineAction("edit.toggleComment")
	}
}

// commentLine is one line with text: its indentation and the text without
// spaces around it.
type commentLine struct{ start, head, tail int }

// commentGroup is one run of selected lines with the marks of its first text.
type commentGroup struct {
	lines []commentLine
	style commentStyle
	blank bool // no line has text: comment the empty lines
}

func (e *Editor) commentGroupOf(g selectedLines) commentGroup {
	var group commentGroup
	var blanks []commentLine
	for line := g.first; line <= g.last; line++ {
		raw := e.LineText(line)
		start := e.buf.positionToOffset(Position{Line: line})
		head, tail := len(leadingWhitespace(raw)), len(strings.TrimRight(raw, " \t"))
		if tail > head {
			group.lines = append(group.lines, commentLine{start, start + head, start + tail})
		} else {
			blanks = append(blanks, commentLine{start, start + head, start + head})
		}
	}
	if len(group.lines) == 0 {
		group.lines, group.blank = blanks, true
	}
	group.style = e.commentStyleAt(group.lines[0].head)
	if group.blank && len(group.style.line) == 0 {
		group.lines = group.lines[:1]
	}
	return group
}

func (e *Editor) applyCommentLines(groups []selectedLines, selections []selectionSpan) error {
	source := string(e.buf.cachedBytes)
	work := make([]commentGroup, len(groups))
	remove := make([][]document.Edit, len(groups))
	all := true
	for i, g := range groups {
		work[i] = e.commentGroupOf(g)
		if len(work[i].style.line) == 0 && work[i].style.pair.open == "" {
			return errNoCommentMarks
		}
		remove[i] = e.uncomment(source, work[i])
		all = all && remove[i] != nil
	}
	var edits []document.Edit
	heads := map[int]int{} // a caret at the start of the text stays with it
	for i, group := range work {
		switch {
		case all:
			edits = append(edits, remove[i]...)
		case len(group.style.line) > 0:
			mark := group.style.line[0] + " "
			indent := sharedIndent(source, group.lines)
			for _, line := range group.lines {
				at := line.start + indent
				if indent < 0 {
					at = line.head
				}
				edits = append(edits, document.Edit{Start: at, End: at, Text: mark})
				heads[at] = len(mark)
			}
		case remove[i] == nil:
			if added := wrapComment(source, group); added != nil {
				edits = append(edits, added...)
				heads[added[0].Start] = len(group.style.pair.open) + 1
			}
		}
	}
	slices.SortStableFunc(edits, func(a, b document.Edit) int { return a.Start - b.Start })
	edits = slices.CompactFunc(edits, func(a, b document.Edit) bool { return a == b }) // two carets in one comment
	return e.applyMappedCaretEdits(edits, selections, func(s selectionSpan) SourceSelection {
		shift := func(off int) int { return remapLinkedOffset(off, edits) + heads[off] }
		return SourceSelection{shift(s.Anchor), shift(s.Cursor)}
	})
}

// sharedIndent is the length of the smallest indentation when every line starts
// with it, or -1 when tabs and spaces differ and each line keeps its own.
func sharedIndent(source string, lines []commentLine) int {
	shared := source[lines[0].start:lines[0].head]
	for _, line := range lines[1:] {
		if own := source[line.start:line.head]; len(own) < len(shared) {
			shared = own
		}
	}
	for _, line := range lines {
		if !strings.HasPrefix(source[line.start:line.head], shared) {
			return -1
		}
	}
	return len(shared)
}

// wrapComment puts one pair around the lines of a group. A mark of one
// character cannot be kept apart, so text that has one stays as it is.
func wrapComment(source string, group commentGroup) []document.Edit {
	pair := group.style.pair
	start, end := group.lines[0].head, group.lines[len(group.lines)-1].tail
	if start == end {
		// One insertion keeps both marks in order on an empty line.
		return []document.Edit{{Start: start, End: start, Text: pair.open + "  " + pair.close}}
	}
	marks := innerMarks(source[start:end], pair, false)
	if len(marks) > 0 && min(len(pair.open), len(pair.close)) == 1 {
		return nil
	}
	edits := []document.Edit{{Start: start, End: start, Text: pair.open + " "}}
	for _, at := range marks {
		edits = append(edits, document.Edit{Start: start + at, End: start + at, Text: `\`})
	}
	return append(edits, document.Edit{Start: end, End: end, Text: " " + pair.close})
}

// innerMarks says where a text gets a backslash, or loses one with escaped, so
// that its own comment marks cannot end the comment around it. "*/" becomes
// "*\/" and "*\/" becomes "*\\/": text with a backslash also comes back
// exactly. A mark can overlap the other one, as in "/*/", so each has a pass
// over the result of the pass before, and escaped goes back in reverse.
func innerMarks(text string, pair commentPair, escaped bool) []int {
	inner := pair.inner()
	marks := []string{inner.close, inner.open}
	if escaped {
		slices.Reverse(marks)
	}
	marks = slices.Compact(marks)
	var found []int // offsets in text, in order
	for _, mark := range marks {
		_, size := utf8.DecodeLastRuneInString(mark)
		pattern := regexp.QuoteMeta(mark[:len(mark)-size]) + `(\\*)` + regexp.QuoteMeta(mark[len(mark)-size:])
		if escaped {
			pattern = strings.Replace(pattern, `(\\*)`, `(\\+)`, 1)
		}
		var edits []document.Edit
		for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatchIndex(text, -1) {
			if at := match[3]; escaped {
				edits = append(edits, document.Edit{Start: at - 1, End: at})
			} else {
				edits = append(edits, document.Edit{Start: at, End: at, Text: `\`})
			}
		}
		text, found = applyMarks(text, found, edits)
	}
	return found
}

// applyMarks applies one pass of innerMarks. It adds the edits to found in the
// offsets of the first text.
func applyMarks(text string, found []int, edits []document.Edit) (string, []int) {
	var out strings.Builder
	from, before := 0, slices.Clone(found)
	for _, edit := range edits {
		out.WriteString(text[from:edit.Start])
		out.WriteString(edit.Text)
		from = edit.End
		// Passes before this one moved the text by one byte per edit.
		at := edit.Start
		for _, earlier := range before {
			if edit.Text != "" && earlier < at {
				at--
			} else if edit.Text == "" && earlier <= at {
				at++
			}
		}
		found = append(found, at)
	}
	out.WriteString(text[from:])
	slices.Sort(found)
	return out.String(), found
}

// uncomment returns the edits that remove the comment of a group, or nil when
// some of its text is not in a comment.
func (e *Editor) uncomment(source string, group commentGroup) []document.Edit {
	if group.blank {
		return nil
	}
	start, end := group.lines[0].head, group.lines[len(group.lines)-1].tail
	if marks := group.style.line; len(marks) > 0 {
		var edits []document.Edit
		for _, line := range group.lines {
			n := lineMark(source[line.head:line.tail], marks)
			if n == 0 {
				edits = nil
				break
			}
			if at := line.head + n; at < len(source) && source[at] == ' ' {
				n++ // also when nothing follows the mark
			}
			edits = append(edits, document.Edit{Start: line.head, End: line.head + n})
		}
		if edits != nil {
			return edits
		}
	}
	for _, pair := range e.commentPairs(group.style) {
		if edits := unwrapRun(source, start, end, pair); edits != nil {
			return edits
		}
		// The lines can be the middle of a longer comment.
		if from, to, ok := e.enclosingComment(source, start, end, pair); ok {
			return unwrap(source, from, to, pair)
		}
	}
	return nil
}

// commentPairs are the pairs that a group can stand in. Inside "{/* */}" the
// place is code again, so the pairs of the other places count too.
func (e *Editor) commentPairs(style commentStyle) []commentPair {
	var pairs []commentPair
	if style.pair.open != "" && len(style.line) == 0 {
		pairs = append(pairs, style.pair)
	}
	for _, place := range e.sourcePlaces().styles {
		if pair := (commentPair{place.Open, place.Close}); pair.open != "" && !slices.Contains(pairs, pair) {
			pairs = append(pairs, pair)
		}
	}
	return pairs
}

// lineMark is the length of the line mark at the start of text, the longest one
// that fits, or 0. A mark of letters, such as REM, ends at the end of a word.
func lineMark(text string, marks []string) int {
	best := 0
	for _, mark := range marks {
		if len(mark) <= best || len(mark) > len(text) || !strings.EqualFold(text[:len(mark)], mark) {
			continue
		}
		last, _ := utf8.DecodeLastRuneInString(mark)
		next, _ := utf8.DecodeRuneInString(text[len(mark):])
		if len(text) > len(mark) && unicode.IsLetter(last) && (unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_') {
			continue
		}
		best = len(mark)
	}
	return best
}

// unwrapRun removes every comment of source[start:end] when nothing but space
// stands between them.
func unwrapRun(source string, start, end int, pair commentPair) []document.Edit {
	var edits []document.Edit
	for at := start; at < end; {
		if strings.TrimSpace(source[at:at+1]) == "" {
			at++
			continue
		}
		if !strings.HasPrefix(source[at:end], pair.open) {
			return nil
		}
		body := at + len(pair.open)
		n := strings.Index(source[body:end], pair.close)
		if n < 0 {
			return nil
		}
		to := body + n + len(pair.close)
		edits = append(edits, unwrap(source, at, to, pair)...)
		at = to
	}
	return edits
}

// unwrap removes the marks of the comment source[start:end].
func unwrap(source string, start, end int, pair commentPair) []document.Edit {
	from, to := start+len(pair.open), end-len(pair.close)
	body := source[from:to]
	head, tail := from, to
	if strings.HasPrefix(body, " ") {
		head++
	}
	if len(body) > 1 && strings.HasSuffix(body, " ") {
		tail--
	}
	edits := []document.Edit{{Start: start, End: head}}
	if tail > head {
		for _, at := range innerMarks(source[head:tail], pair, true) {
			edits = append(edits, document.Edit{Start: head + at, End: head + at + 1})
		}
	}
	return append(edits, document.Edit{Start: tail, End: end})
}

// enclosingComment finds the comment around source[start:end].
func (e *Editor) enclosingComment(source string, start, end int, pair commentPair) (from, to int, ok bool) {
	from = strings.LastIndex(source[:min(len(source), start+len(pair.open))], pair.open)
	if from < 0 {
		return 0, 0, false
	}
	body := from + len(pair.open)
	n := strings.Index(source[body:], pair.close)
	if n < 0 {
		return 0, 0, false
	}
	if to = body + n + len(pair.close); to < end {
		return 0, 0, false
	}
	// The same characters can stand in a string.
	if context := e.indentationContext(); context.native != nil || context.lexical != nil {
		mark := from + strings.Index(pair.open, pair.inner().open)
		if !context.kind(mark).InCategory(chroma.Comment) {
			return 0, 0, false
		}
	}
	return from, to, true
}
