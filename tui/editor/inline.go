package editor

import (
	"context"
	"crypto/sha256"
	"strings"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2/lexers"

	"crude/text/textencoding"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/types/setting"
)

// InlineLanguage resolves metadata through the same language choices as a
// document. Explicit grammar choices take precedence over lexical aliases.
func InlineLanguage(language, alias, extension string) string {
	index := syntaxChoices()
	for _, name := range []string{language, alias} {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if choice, ok := index.byID[strings.ToLower(name)]; ok {
			return choice.ID
		}
		if lexer := lexers.Get(name); lexer != nil {
			name = lexer.Config().Name
		}
		for _, choice := range index.items {
			if strings.EqualFold(name, choice.Name) {
				return choice.ID
			}
		}
	}
	if extension != "" {
		if l := rendering.MatchLexer("source." + strings.TrimPrefix(extension, ".")); l != nil {
			return InlineLanguage(l.Config().Name, "", "")
		}
	}
	return setting.PlainTextLanguage
}

// NewInline creates a pathless document projection. Its parent owns file
// operations and receives edits; the editor owns input, syntax and geometry.
func NewInline(th *theme.Theme, text, language string) *Editor {
	e := New(th)
	e.inline = true
	data := []byte(text)
	e.buffer.ApplyDisk(data, textencoding.UTF8, sha256.Sum256(data))
	e.buf.pathlessLanguage = language
	e.open = true
	e.wordWrap = true
	e.hideLineNumbers = true
	e.cursorBlink.MarkActivity()
	e.initChroma()
	return e
}

// Inline reports whether the parent supplies the surrounding file chrome.
func (e *Editor) Inline() bool { return e.inline }

// InlineRows measures the same visual rows as Render. A small cell needs
// exact geometry on its first click. Large sources retain the row worker.
func (e *Editor) InlineRows(width, height int) int {
	e.viewW, e.viewH = max(1, width), max(1, height)
	e.finishRows()
	e.buf.ensureCache()
	if e.wordWrap && e.rows.needsCold(e) && e.rowJob == nil && len(e.buf.cachedBytes) <= 4096 {
		if rows, err := buildSourceRows(context.Background(), string(e.buf.cachedBytes), e.buf.lineOffsets, e.TabWidth()); err == nil {
			rows.buffer, rows.revision, rows.tabWidth = e.buf, e.Revision(), e.TabWidth()
			e.rows = rows
		}
	}
	return e.visualRowCount()
}

// SetInlineSlice positions a passive excerpt; active editors scroll themselves.
func (e *Editor) SetInlineSlice(row int) { e.pendingReveal = false; e.setScrollRow(row) }

// CursorRunes is the source offset used by the Jupyter completion protocol.
func (e *Editor) CursorRunes() int {
	off := e.buf.positionToOffset(e.cursor)
	return utf8.RuneCount(e.buf.cachedBytes[:off])
}

// SetCursorRunes restores a logical source position without splitting a cluster.
func (e *Editor) SetCursorRunes(offset int) {
	text := e.Value()
	pos := len(text)
	for i := range text {
		if offset <= 0 {
			pos = i
			break
		}
		offset--
	}
	p := e.buf.positionAtOffset(pos)
	e.SetCursorPosition(p.Line, p.Col)
}
