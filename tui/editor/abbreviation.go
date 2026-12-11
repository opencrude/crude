package editor

import (
	"context"
	"strings"
	"unicode/utf16"

	"crude/text/emmet"
	"crude/types/insight"
	"github.com/alecthomas/chroma/v2"
)

// AbbreviationIntent carries source and caret authority across the local worker.
// No editor pointer is read by Expand; it operates on detached, immutable data.
type AbbreviationIntent struct {
	buffer         *PieceTable
	revision       uint64
	indentRevision uint64
	language       languageKey
	caret          Position
	lineStart      int
	request        emmet.Request
	scope          automationScope
}

// PrepareAbbreviation captures one line. The automatic path leaves snippets,
// selections, multiple carets, and ghost text under their existing owners.
func (e *Editor) PrepareAbbreviation() (AbbreviationIntent, bool) {
	if e == nil || e.buf == nil || !e.open || e.readOnly || e.HasSelection() || e.HasMultipleCarets() || e.SnippetActive() || e.HoldsDocumentInput() {
		return AbbreviationIntent{}, false
	}
	if _, _, offered := e.GhostText(); offered {
		return AbbreviationIntent{}, false
	}
	language, ok := e.catalogLanguage()
	if !ok {
		return AbbreviationIntent{}, false
	}
	profile, ok := language.AbbreviationProfile()
	if !ok {
		return AbbreviationIntent{}, false
	}
	raw, err := e.buf.lineView(e.cursor.Line)
	if err != nil || len(raw) > 8<<10 {
		return AbbreviationIntent{}, false
	}
	start := e.buf.lineOffsets[e.cursor.Line]
	offset, ok := e.buf.exactSourceOffset(e.cursor)
	if !ok || offset == start || strings.TrimSpace(string(raw[:offset-start])) == "" {
		return AbbreviationIntent{}, false
	}
	style := e.indentStyle()
	indent := strings.Repeat(" ", min(16, max(1, style.size)))
	if style.tab {
		indent = "\t"
	}
	newline := e.lineEnding()
	scope, ok := e.prepareAutomationScope()
	if !ok {
		return AbbreviationIntent{}, false
	}
	intent := AbbreviationIntent{buffer: e.buf, revision: e.Revision(), indentRevision: e.IndentationGeneration(), language: e.languageKey(), caret: e.cursor, lineStart: start, scope: scope,
		request: emmet.Request{Type: profile.Type, Syntax: profile.Syntax, Line: string(raw), Cursor: offset - start, Indent: indent, Newline: newline, BaseIndent: leadingWhitespace(string(raw))}}
	return intent, true
}

// Expand checks that the original abbreviation is not in a comment or string.
func (i AbbreviationIntent) Expand(ctx context.Context, engine *emmet.Engine) (emmet.Expansion, error) {
	expansion, err := engine.Expand(ctx, i.request)
	if err != nil {
		return emmet.Expansion{}, err
	}
	allowed, err := i.scope.permits(ctx, i.lineStart+expansion.Start)
	if err != nil {
		return emmet.Expansion{}, err
	}
	if !allowed {
		return emmet.Expansion{}, emmet.ErrNoAbbreviation
	}
	return expansion, nil
}

// AbbreviationStillCurrent fences results against intervening typing, caret
// moves, peer edits and language or indentation changes.
func (e *Editor) AbbreviationStillCurrent(i AbbreviationIntent) bool {
	return e != nil && e.open && !e.readOnly && e.buf == i.buffer && e.Revision() == i.revision && e.cursor == i.caret &&
		e.IndentationGeneration() == i.indentRevision && e.languageKey() == i.language && !e.HasSelection() && !e.HasMultipleCarets() && !e.SnippetActive() && !e.HoldsDocumentInput()
}

// ApplyAbbreviation uses the canonical completion insertion and author Undo.
func (e *Editor) ApplyAbbreviation(i AbbreviationIntent, expansion emmet.Expansion) error {
	if !e.AbbreviationStillCurrent(i) {
		return ErrDocumentPending
	}
	line := i.request.Line
	units := func(end int) int {
		n := 0
		for _, r := range line[:end] {
			n += utf16.RuneLen(r)
		}
		return n
	}
	if expansion.Start < 0 || expansion.End < expansion.Start || expansion.End > len(line) {
		return ErrDocumentPending
	}
	return e.ApplyCompletion(insight.CompletionItem{TextEdit: &insight.LSPTextEdit{Line: i.caret.Line, EndLine: i.caret.Line, Col: units(expansion.Start), EndCol: units(expansion.End), NewText: expansion.Text}, Snippet: expansion.Snippet})
}

// A source rewrite cannot rely on stale or provisional syntax paint.
type automationScope struct {
	syntax   indentContext
	snapshot textSnapshot
	lexer    chroma.Lexer
}

func (e *Editor) prepareAutomationScope() (automationScope, bool) {
	scope := automationScope{syntax: e.indentationContext()}
	if scope.syntax.native == nil && scope.syntax.lexical == nil && !e.syntaxPlain {
		// Retain a bounded exact lexical fallback while syntax catches up to the
		// just-typed prefix. No parsing runs on the input goroutine.
		if len(e.buf.cachedBytes) > 64<<10 {
			return automationScope{}, false
		}
		scope.snapshot = e.buf.snapshotText()
		scope.lexer = e.syntaxLexer()
	}
	return scope, true
}

func (s automationScope) permits(ctx context.Context, offset int) (bool, error) {
	if s.lexer != nil {
		source, err := lexSyntax(ctx, s.lexer, s.snapshot)
		if err != nil {
			return false, err
		}
		s.syntax.lexical = source
	}
	return !structuralExcluded(s.syntax.kind(offset)), nil
}
