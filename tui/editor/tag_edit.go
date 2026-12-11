package editor

import (
	"context"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"crude/insight/syntax"
	"crude/lsp/lspedit"
	"crude/text/snippet"
	"crude/types/insight"
	"crude/types/syntaxdata"
)

// TagEditIntent pins a key and the source it describes for native analysis.
type TagEditIntent struct {
	source                       textSnapshot
	buffer                       *PieceTable
	revision                     uint64
	cursor                       Position
	selected                     bool
	selectionStart, selectionEnd Position
	language                     languageKey
	grammar                      syntaxdata.LanguageID
	start, end                   int
	key                          tea.KeyPressMsg
}

// PrepareTagEdit admits only potential tag keys. Candidate filtering does not
// classify tags: the native grammar must prove the original source context.
func (e *Editor) PrepareTagEdit(key tea.KeyPressMsg) (TagEditIntent, bool) {
	if e == nil || !e.open || e.readOnly || e.HasMultipleCarets() || e.SnippetActive() || e.HoldsDocumentInput() || key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) != 0 {
		return TagEditIntent{}, false
	}
	if _, _, ghost := e.GhostText(); ghost {
		return TagEditIntent{}, false
	}
	grammar, ok := e.nativeLanguage()
	if !ok || !syntax.SupportsTags(grammar) {
		return TagEditIntent{}, false
	}
	special := key.Text == ">" || key.Text == "/"
	deletion := key.Code == tea.KeyBackspace || key.Code == tea.KeyDelete
	if !special && !deletion && (key.Text == "" || strings.IndexFunc(key.Text, func(r rune) bool { return !tagNameCharacter(r) }) >= 0) {
		return TagEditIntent{}, false
	}
	i := TagEditIntent{buffer: e.buf, cursor: e.cursor, revision: e.Revision(), language: e.languageKey(), grammar: grammar, key: key, selected: e.HasSelection(), selectionStart: e.cursor, selectionEnd: e.cursor}
	if i.selected {
		if special {
			return TagEditIntent{}, false
		}
		a, b, c, d := e.SelectionRange()
		if a != c {
			return TagEditIntent{}, false
		}
		i.selectionStart, i.selectionEnd = Position{Line: a, Col: b}, Position{Line: c, Col: d}
	}
	line, err := e.buf.lineView(i.selectionStart.Line)
	if err != nil || len(line) > 16<<10 || len(e.buf.cachedBytes) > syntax.MaxDocumentBytes {
		return TagEditIntent{}, false
	}
	start, ok := e.buf.exactSourceOffset(i.selectionStart)
	if !ok {
		return TagEditIntent{}, false
	}
	end, ok := e.buf.exactSourceOffset(i.selectionEnd)
	if !ok {
		return TagEditIntent{}, false
	}
	pos := start - e.buf.lineOffsets[i.selectionStart.Line]
	before := string(line[:pos])
	opener := strings.LastIndexByte(before, '<')
	if opener < 0 || strings.ContainsRune(before[opener:], '>') {
		return TagEditIntent{}, false
	}
	switch {
	case key.Text == "/" && opener != len(before)-1:
		return TagEditIntent{}, false
	case !special:
		name := strings.TrimPrefix(before[opener+1:], "/")
		if strings.IndexFunc(name, func(r rune) bool { return !tagNameCharacter(r) }) >= 0 {
			return TagEditIntent{}, false
		}
		if deletion && !i.selected {
			if key.Code == tea.KeyBackspace {
				start = e.buf.positionToOffset(e.buf.previousPosition(i.cursor))
			} else {
				end = e.buf.positionToOffset(e.buf.nextPosition(i.cursor))
			}
		}
	}
	i.start, i.end, i.source = start, end, e.buf.snapshotText()
	return i, true
}

func tagNameCharacter(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_.:-$", r)
}

// StillCurrent rejects a plan prepared for a different source or selection.
func (i TagEditIntent) StillCurrent(e *Editor) bool {
	if e == nil || !e.open || e.readOnly || e.buf != i.buffer || e.cursor != i.cursor || e.Revision() != i.revision || e.languageKey() != i.language || e.HasSelection() != i.selected {
		return false
	}
	if !i.selected {
		return true
	}
	a, b, c, d := e.SelectionRange()
	return i.selectionStart == (Position{Line: a, Col: b}) && i.selectionEnd == (Position{Line: c, Col: d})
}

// Plan runs on the worker. A nil edit lets the original key follow its normal
// path. All proposed ranges refer to the unmodified source.
func (i TagEditIntent) Plan(ctx context.Context) (*insight.CompletionItem, error) {
	cursor := i.source.cursor(false)
	raw := make([]byte, 0, i.source.size)
	for span := cursor.span(); len(span) != 0; span = cursor.span() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw = append(raw, span...)
		cursor.offset += len(span)
	}
	source := string(raw)
	makeEdit := func(start, end int, text string) (insight.LSPTextEdit, error) {
		a, b, err := lspedit.Position(source, start)
		if err != nil {
			return insight.LSPTextEdit{}, err
		}
		c, d, err := lspedit.Position(source, end)
		if err != nil {
			return insight.LSPTextEdit{}, err
		}
		return insight.LSPTextEdit{Line: a, Col: b, EndLine: c, EndCol: d, NewText: text}, nil
	}
	switch i.key.Text {
	case ">":
		withKey := make([]byte, 0, len(raw)+1)
		withKey = append(withKey, raw[:i.start]...)
		withKey = append(withKey, '>')
		withKey = append(withKey, raw[i.end:]...)
		close, err := syntax.ClosingTag(ctx, i.grammar, withKey, i.start+1)
		if err != nil || close == "" {
			return nil, err
		}
		text, plan, err := snippet.Parse(">$0" + strings.NewReplacer(`\`, `\\`, `$`, `\$`, `}`, `\}`).Replace(close))
		if err != nil {
			return nil, err
		}
		edit, err := makeEdit(i.start, i.end, text)
		if err != nil {
			return nil, err
		}
		return &insight.CompletionItem{TextEdit: &edit, Snippet: plan}, nil
	case "/":
		suffix, err := syntax.CompleteTagSlash(ctx, i.grammar, raw, i.start)
		if err != nil || suffix == "" {
			return nil, err
		}
		edit, err := makeEdit(i.start, i.end, "/"+suffix)
		if err != nil {
			return nil, err
		}
		return &insight.CompletionItem{TextEdit: &edit}, nil
	}
	own, mate, ok, err := syntax.TagNameMate(ctx, i.grammar, raw, i.start, i.end)
	if err != nil || !ok || own.End-own.Start != mate.End-mate.Start || i.start == own.Start && i.end == own.End && i.key.Text == "" {
		return nil, err
	}
	edit, err := makeEdit(i.start, i.end, i.key.Text)
	if err != nil {
		return nil, err
	}
	linked, err := makeEdit(mate.Start+i.start-own.Start, mate.Start+i.end-own.Start, i.key.Text)
	if err != nil {
		return nil, err
	}
	return &insight.CompletionItem{TextEdit: &edit, AdditionalTextEdits: []insight.LSPTextEdit{linked}}, nil
}
