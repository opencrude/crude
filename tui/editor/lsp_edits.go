package editor

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"crude/lsp/lspcompletion"
	"crude/lsp/lspedit"
	"crude/text/snippet"
	"crude/types/insight"
	"crude/workspace/document"
)

// LSPCursorPosition returns the visual editor cursor as a UTF-16 wire position.
func (e *Editor) LSPCursorPosition() (line, col int) {
	return e.LSPPosition(e.cursor)
}

// LSPPosition returns a visual source position as a UTF-16 wire position.
func (e *Editor) LSPPosition(pos Position) (line, col int) {
	line = pos.Line
	raw := e.LineText(line)
	off := VisualColToByteOffset(raw, pos.Col, e.TabWidth())
	for _, r := range raw[:off] {
		col += utf16.RuneLen(r)
	}
	return line, col
}

// LSPVisualRange converts a UTF-16 wire range to visual positions. It rejects
// a reversed range or an endpoint outside the document.
func (e *Editor) LSPVisualRange(r insight.LSPNavigationRange) (start, end Position, err error) {
	if r.End.Line < r.Start.Line || r.End.Line == r.Start.Line && r.End.Character < r.Start.Character {
		return Position{}, Position{}, fmt.Errorf("LSP range: reversed")
	}
	if start, err = e.lspVisualPosition(r.Start.Line, r.Start.Character); err != nil {
		return Position{}, Position{}, err
	}
	if end, err = e.lspVisualPosition(r.End.Line, r.End.Character); err != nil {
		return Position{}, Position{}, err
	}
	return start, end, nil
}

// SetLSPCursorPosition rejects invalid wire positions without moving the cursor.
// Valid positions within a grapheme are displayed at that grapheme's start.
func (e *Editor) SetLSPCursorPosition(line, col int) error {
	pos, err := e.lspVisualPosition(line, col)
	if err != nil {
		return err
	}
	e.SetCursorPosition(pos.Line, pos.Col)
	return nil
}

// lspVisualPosition validates only the addressed source line. Navigation must
// not export/scan the complete document to place a cursor.
func (e *Editor) lspVisualPosition(line, col int) (Position, error) {
	if e.buf == nil {
		return Position{}, fmt.Errorf("LSP cursor: no document")
	}
	raw, err := e.buf.lineView(line)
	if err != nil {
		return Position{}, fmt.Errorf("LSP cursor: line outside document")
	}
	if _, err := lspEditOffset(string(raw), 0, col); err != nil {
		return Position{}, err
	}
	return Position{Line: line, Col: UTF16ColToVisualCol(string(raw), col, e.TabWidth())}, nil
}

// SetLSPDiagnosticPosition accepts a raw UTF-16 range, validates both endpoints
// against their own source lines, then atomically positions and selects it.
// Editor.Diagnostics/NextError already return visual coordinates; use the visual
// cursor/selection APIs for those instead.
func (e *Editor) SetLSPDiagnosticPosition(d insight.LSPDiagnostic) error {
	if d.EndLine < d.Line || d.EndLine == d.Line && d.EndCol < d.Col {
		return fmt.Errorf("LSP diagnostic: reversed range")
	}
	start, err := e.lspVisualPosition(d.Line, d.Col)
	if err != nil {
		return err
	}
	end, err := e.lspVisualPosition(d.EndLine, d.EndCol)
	if err != nil {
		return err
	}
	e.SetCursorPosition(start.Line, start.Col)
	e.SetSelection(start.Line, start.Col, end.Line, end.Col)
	return nil
}

// SetLSPNavigationRange validates both raw UTF-16 endpoints before moving the
// caret. The cue is not an editable selection: typing at a destination must not
// replace the symbol or span a provider returned.
func (e *Editor) SetLSPNavigationRange(r insight.LSPNavigationRange) error {
	if r.End.Line < r.Start.Line || r.End.Line == r.Start.Line && r.End.Character < r.Start.Character {
		return fmt.Errorf("LSP navigation: reversed range")
	}
	start, err := e.lspVisualPosition(r.Start.Line, r.Start.Character)
	if err != nil {
		return err
	}
	end, err := e.lspVisualPosition(r.End.Line, r.End.Character)
	if err != nil {
		return err
	}
	e.SetCursorPosition(start.Line, start.Col)
	e.ClearSelection()
	if start != end {
		e.landing = &SearchMatch{Start: start, End: end}
		e.landingRevision = e.Revision()
	}
	return nil
}

type completionEdit struct {
	start, end int
	text       string
	primary    bool
}

// ApplyCompletion validates all UTF-16 ranges against one immutable document,
// then commits one undo group and one notification. It never writes to disk.
// InsertText and NewText carry expanded text; the optional initial snippet plan
// must match exactly. Additional edits remain literal, in original coordinates.
func (e *Editor) ApplyCompletion(item insight.CompletionItem) error {
	if state := e.DocumentState(); state.UndoPending || state.HistoryQueued || state.Conflict != nil || e.HoldsDocumentInput() {
		return ErrDocumentPending // these ranges describe the pre-undo snapshot
	}
	return e.applyCompletion(item)
}

// ApplyHeldCompletion applies a suggestion as the guarded edit of h. Input that
// arrived after the acceptance key stays queued behind it. Its canonical command
// commits at the hold's revision or leaves this view; it is never rebased.
func (e *Editor) ApplyHeldCompletion(h DocumentHold, item insight.CompletionItem) error {
	p := e.documentProjection
	if p == nil || h.projection != p || p.hold == nil || p.hold.sequence != h.sequence || p.hold.applied ||
		p.snapshot.Revision != p.hold.revision || len(p.pending) != 0 || p.inflight != nil || p.undoPending || p.conflict != nil {
		return ErrDocumentPending
	}
	before := e.captureViewState()
	if err := e.applyCompletion(item); err != nil {
		return err
	}
	if len(p.pending) == 0 {
		p.hold = nil // byte-identical: nothing waits for a receipt
		return nil
	}
	p.hold.applied, p.hold.before, p.hold.editor = true, before, e
	return nil
}

func (e *Editor) applyCompletion(item insight.CompletionItem) error {
	if e.HasMultipleCarets() {
		return fmt.Errorf("press Esc to use one caret before accepting a suggestion")
	}
	if e.buf == nil || !e.open || e.readOnly {
		return fmt.Errorf("completion: document is not editable")
	}
	if len(item.AdditionalTextEdits) >= document.MaxEdits {
		return fmt.Errorf("completion: too many edits")
	}
	before := e.Value()
	if !utf8.ValidString(before) {
		return fmt.Errorf("completion: document is not UTF-8")
	}
	edits := make([]completionEdit, 0, 1+len(item.AdditionalTextEdits))
	if item.TextEdit != nil {
		edit, err := validateCompletionEdit(before, *item.TextEdit)
		if err != nil {
			return err
		}
		edit.primary = true
		edits = append(edits, edit)
	} else {
		line, col := e.LSPCursorPosition()
		wire, err := lspcompletion.PrimaryEdit(before, line, col, item)
		if err != nil {
			return err
		}
		edit, err := validateCompletionEdit(before, wire)
		if err != nil {
			return err
		}
		edit.primary = true
		edits = append(edits, edit)
	}
	if item.AdjustIndentation {
		adjusted, plan, err := e.adjustCompletionInsertion(edits[0].text, item)
		if err != nil {
			return err
		}
		edits[0].text, item.Snippet = adjusted, plan
	}
	for _, wire := range item.AdditionalTextEdits {
		edit, err := validateCompletionEdit(before, wire)
		if err != nil {
			return err
		}
		edits = append(edits, edit)
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	for i := 1; i < len(edits); i++ {
		previous, current := edits[i-1], edits[i]
		if current.start < previous.end || current.start == previous.start {
			return fmt.Errorf("completion: overlapping or ambiguous edits")
		}
	}
	size := len(before)
	for _, edit := range edits {
		size += len(edit.text) - (edit.end - edit.start)
		if size > document.MaxBytes {
			return fmt.Errorf("completion: document exceeds its byte bound")
		}
		if edit.primary && item.Snippet != nil {
			if err := snippet.Validate(edit.text, item.Snippet); err != nil {
				return fmt.Errorf("completion: invalid snippet: %w", err)
			}
		}
	}
	var result strings.Builder
	last, cursorOffset, primaryStart := 0, 0, 0
	primaryText := ""
	for _, edit := range edits {
		result.WriteString(before[last:edit.start])
		if edit.primary {
			primaryStart = result.Len()
			primaryText = edit.text
		}
		result.WriteString(edit.text)
		if edit.primary {
			cursorOffset = result.Len()
		}
		last = edit.end
	}
	result.WriteString(before[last:])
	after := result.String()
	var session *snippetSession
	if item.Snippet != nil {
		var err error
		session, err = newSnippetSession(primaryText, item.Snippet, primaryStart)
		if err != nil || !snippetSourceBoundaries(after, session) {
			return fmt.Errorf("completion: snippet positions are not editable source boundaries")
		}
	}
	// A suggestion with its own fields replaces the current snippet. A plain
	// one is an ordinary edit: inside the active field it keeps the snippet,
	// and the mutation observer retires the snippet for any other edit.
	if session != nil {
		e.CancelSnippet()
	}
	if after == before {
		if session != nil {
			e.installSnippet(session)
		}
		return nil
	}
	// Sparse exact-byte recording also supports rune boundaries inside joined
	// graphemes, without turning an import into a whole-document peer conflict.
	cursorBefore := e.cursor
	e.BreakUndoGroup()
	e.beginUndoGroup()
	defer e.endUndoGroup()
	batch := make([]document.Edit, len(edits))
	for i, edit := range edits {
		batch[i] = document.Edit{Start: edit.start, End: edit.end, Text: edit.text}
	}
	if err := e.spliceRecordedBatch(batch, cursorBefore); err != nil {
		return err
	}
	e.cursor = e.buf.positionAtOffset(cursorOffset)
	e.ClearSelection()
	if session != nil {
		e.installSnippet(session)
	} else {
		e.DismissGhostText()
	}
	e.finishEdit()
	return nil
}

func validateCompletionEdit(text string, wire insight.LSPTextEdit) (completionEdit, error) {
	start, err := lspEditOffset(text, wire.Line, wire.Col)
	if err != nil {
		return completionEdit{}, err
	}
	end, err := lspEditOffset(text, wire.EndLine, wire.EndCol)
	if err != nil {
		return completionEdit{}, err
	}
	if end < start || !utf8.ValidString(wire.NewText) {
		return completionEdit{}, fmt.Errorf("completion: reversed range or invalid UTF-8 replacement")
	}
	return completionEdit{start: start, end: end, text: wire.NewText}, nil
}

// lspEditOffset shares the strict source primitive with reviewed workspace edits.
func lspEditOffset(text string, line, col int) (int, error) {
	return lspedit.Offset(text, line, col)
}

// ApplySourceEdits applies a checked plan through the native simultaneous writer
// and author history. It preserves every private selection without saving files.
func (e *Editor) ApplySourceEdits(revision uint64, edits []document.Edit) error {
	return e.applySourceEdits(revision, edits, -1)
}

// A live edit can choose its insertion point. Set it before the native
// transaction records its final view, so Redo restores the same caret.
func (e *Editor) applySourceEdits(revision uint64, edits []document.Edit, caret int) error {
	if !e.IsOpen() || e.ReadOnly() || e.Revision() != revision {
		return document.ErrRevision
	}
	if e.HoldsDocumentInput() {
		return ErrDocumentPending
	}
	if err := e.buf.checkOffsets(edits); err != nil {
		return err
	}
	if len(edits) == 0 {
		return nil
	}
	if _, _, err := document.Apply(e.buf.cachedBytes, edits); err != nil {
		return err
	}
	e.CancelSnippet()
	e.DismissGhostText()
	e.BreakUndoGroup()
	if caret >= 0 {
		return e.applyMappedCaretEdits(edits, []selectionSpan{{primary: true}}, func(selectionSpan) SourceSelection {
			off := e.buf.positionToOffset(e.buf.positionAtOffset(caret))
			return SourceSelection{Anchor: off, Cursor: off}
		})
	}
	spans := e.selectionSpans()
	return e.applyMappedCaretEdits(edits, spans, func(s selectionSpan) SourceSelection {
		mapped := remapSourceSelection(s.SourceSelection, edits)
		mapped.Anchor = e.buf.positionToOffset(e.buf.positionAtOffset(mapped.Anchor))
		mapped.Cursor = e.buf.positionToOffset(e.buf.positionAtOffset(mapped.Cursor))
		return mapped
	})
}
