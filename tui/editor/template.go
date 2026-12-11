package editor

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/text/emmet"
	"crude/text/snippet"
	"crude/types/insight"
	"github.com/google/uuid"
)

// TemplateIntent binds a local template to one editor revision and insertion
// range. The selection and variables are captured before an asynchronous lookup.
type TemplateIntent struct {
	buffer                         *PieceTable
	revision                       uint64
	indentationRevision            uint64
	language                       languageKey
	caret                          Position
	first, last                    Position
	selected                       bool
	trigger                        string
	path, root, languageID, wireID string
	indent, ending                 string
	variables                      map[string]string
	preferAbbreviation             bool
	scope                          automationScope
	prefixOffset                   int
}

// PrepareTemplate captures an exact prefix for Tab, or an insertion range for
// the explicit picker. It does not load the catalog or look at the clipboard.
func (e *Editor) PrepareTemplate(root string, automatic bool) (TemplateIntent, bool) {
	if e == nil || e.buf == nil || !e.open || e.readOnly || e.SnippetActive() || e.HoldsDocumentInput() || e.HasMultipleCarets() {
		return TemplateIntent{}, false
	}
	if _, _, ghost := e.GhostText(); automatic && ghost {
		return TemplateIntent{}, false
	}
	i := TemplateIntent{buffer: e.buf, revision: e.Revision(), indentationRevision: e.IndentationGeneration(), language: e.languageKey(), caret: e.cursor, first: e.cursor, last: e.cursor, path: e.filePath, root: root, selected: e.HasSelection(), variables: map[string]string{}}
	language, _ := e.catalogLanguage()
	i.languageID, i.wireID = language.ID, language.LSPLanguageID
	if i.languageID == "" {
		i.languageID = "plaintext"
	}
	if i.selected {
		if automatic {
			return TemplateIntent{}, false
		}
		a, b, c, d := e.SelectionRange()
		i.first, i.last = Position{Line: a, Col: b}, Position{Line: c, Col: d}
		start, ok := e.buf.exactSourceOffset(i.first)
		if !ok {
			return TemplateIntent{}, false
		}
		end, ok := e.buf.exactSourceOffset(i.last)
		if !ok || end-start > snippet.MaxSourceBytes {
			return TemplateIntent{}, false
		}
		i.variables["TM_SELECTED_TEXT"] = string(e.buf.cachedBytes[start:end])
	}
	line, err := e.buf.lineView(e.cursor.Line)
	if err != nil || len(line) > 16<<10 {
		return TemplateIntent{}, false
	}
	i.indent, i.ending = leadingWhitespace(string(line)), e.lineEnding()
	offset, ok := e.buf.exactSourceOffset(e.cursor)
	if !ok {
		return TemplateIntent{}, false
	}
	cursor := offset - e.buf.lineOffsets[e.cursor.Line]
	if automatic {
		before := string(line[:cursor])
		start := strings.LastIndexFunc(before, unicode.IsSpace)
		if start >= 0 {
			_, n := utf8.DecodeRuneInString(before[start:])
			start += n
		} else {
			start = 0
		}
		i.trigger = before[start:]
		if i.trigger == "" || len(i.trigger) > 128 {
			return TemplateIntent{}, false
		}
		profile, abbreviation := language.AbbreviationProfile()
		if !abbreviation && !snippet.HasTemplatePrefix(i.languageID, i.wireID, i.trigger) {
			return TemplateIntent{}, false
		}
		i.first.Col = visualWidthFromBytes(line[:start], e.TabWidth())
		i.prefixOffset = e.buf.lineOffsets[e.cursor.Line] + start
		i.preferAbbreviation = slices.Contains(profile.Prefer, i.trigger)
		scope, ok := e.prepareAutomationScope()
		if !ok {
			return TemplateIntent{}, false
		}
		i.scope = scope
	}
	i.variables["TM_CURRENT_LINE"] = string(line)
	i.variables["TM_LINE_NUMBER"] = strconv.Itoa(e.cursor.Line + 1)
	i.variables["TM_LINE_INDEX"] = strconv.Itoa(e.cursor.Line)
	i.variables["CURSOR_INDEX"], i.variables["CURSOR_NUMBER"] = "0", "1"
	if i.trigger != "" {
		i.variables["TM_CURRENT_WORD"] = i.trigger
	}
	if len(language.CommentTokens) > 0 {
		i.variables["LINE_COMMENT"] = language.CommentTokens[0]
	}
	if b := language.BlockComment; b != nil {
		i.variables["BLOCK_COMMENT_START"], i.variables["BLOCK_COMMENT_END"] = b.Start, b.End
	}
	return i, true
}

func visualWidthFromBytes(raw []byte, tab int) int {
	col := 0
	text := string(raw)
	for len(text) > 0 {
		size, width := firstSourceUnit(tab, text, col)
		if size <= 0 {
			break
		}
		text = text[size:]
		col += width
	}
	return col
}

// Rows returns the matching compiled templates. Call this on a worker.
func (i TemplateIntent) Rows(ctx context.Context) ([]snippet.Template, error) {
	if i.preferAbbreviation {
		return nil, nil
	}
	if i.trigger != "" {
		allowed, err := i.scope.permits(ctx, i.prefixOffset)
		if err != nil || !allowed {
			return nil, err
		}
	}
	return snippet.Templates(i.languageID, i.wireID, i.path, i.trigger)
}

// Expand resolves variables for this operation. Clipboard text may only be
// supplied by the existing explicit clipboard request owner.
func (i TemplateIntent) Expand(row snippet.Template, clipboard *string) (string, *insight.CompletionSnippet, error) {
	vars := maps.Clone(i.variables)
	if i.path != "" {
		name := filepath.Base(i.path)
		vars["TM_FILENAME"], vars["TM_FILENAME_BASE"] = name, strings.TrimSuffix(name, filepath.Ext(name))
		vars["TM_DIRECTORY"], vars["TM_FILEPATH"] = filepath.Dir(i.path), i.path
	}
	if i.root != "" {
		vars["WORKSPACE_NAME"], vars["WORKSPACE_FOLDER"] = filepath.Base(i.root), i.root
		if i.path != "" {
			if rel, err := filepath.Rel(i.root, i.path); err == nil {
				vars["RELATIVE_FILEPATH"] = rel
			}
		}
	}
	now := time.Now()
	for name, layout := range map[string]string{"CURRENT_YEAR": "2006", "CURRENT_YEAR_SHORT": "06", "CURRENT_MONTH": "01", "CURRENT_MONTH_NAME": "January", "CURRENT_MONTH_NAME_SHORT": "Jan", "CURRENT_DATE": "02", "CURRENT_DAY_NAME": "Monday", "CURRENT_DAY_NAME_SHORT": "Mon", "CURRENT_HOUR": "15", "CURRENT_MINUTE": "04", "CURRENT_SECOND": "05", "CURRENT_SECONDS_UNIX": ""} {
		if layout != "" {
			vars[name] = now.Format(layout)
		} else {
			vars[name] = strconv.FormatInt(now.Unix(), 10)
		}
	}
	vars["UUID"] = uuid.NewString()
	if clipboard != nil {
		vars["CLIPBOARD"] = *clipboard
	}
	text, plan, err := snippet.ExpandTemplate(row.ID, vars)
	if err != nil {
		return "", nil, err
	}
	indent := i.indent
	if row.FileTemplate {
		indent = ""
	}
	return snippet.LayoutTemplate(text, plan, indent, i.ending)
}

// TemplateStillCurrent checks the source, selection and editing scope again.
func (e *Editor) TemplateStillCurrent(i TemplateIntent) bool {
	if e == nil || !e.open || e.readOnly || e.buf != i.buffer || e.Revision() != i.revision ||
		e.IndentationGeneration() != i.indentationRevision || e.languageKey() != i.language || e.cursor != i.caret ||
		e.HasSelection() != i.selected || e.HasMultipleCarets() || e.HoldsDocumentInput() || e.SnippetActive() {
		return false
	}
	if !i.selected {
		return true
	}
	a, b, c, d := e.SelectionRange()
	return i.first == (Position{Line: a, Col: b}) && i.last == (Position{Line: c, Col: d})
}

// ApplyTemplate commits exactly one completion edit, including file templates.
func (e *Editor) ApplyTemplate(i TemplateIntent, row snippet.Template, text string, plan *insight.CompletionSnippet) error {
	if !e.TemplateStillCurrent(i) {
		return ErrDocumentPending
	}
	from, to := i.first, i.last
	if row.FileTemplate {
		from = Position{}
		to.Line = e.LineCount() - 1
		to.Col = visualWidthFromBytes([]byte(e.LineText(to.Line)), e.TabWidth())
	}
	a, b := e.LSPPosition(from)
	c, d := e.LSPPosition(to)
	return e.ApplyCompletion(insight.CompletionItem{TextEdit: &insight.LSPTextEdit{Line: a, Col: b, EndLine: c, EndCol: d, NewText: text}, Snippet: plan})
}

// PrepareAbbreviationWrap captures a selection in an admitted markup profile.
func (e *Editor) PrepareAbbreviationWrap() (TemplateIntent, emmet.Request, bool) {
	intent, ok := e.PrepareTemplate("", false)
	if !ok || !intent.selected {
		return TemplateIntent{}, emmet.Request{}, false
	}
	language, ok := e.catalogLanguage()
	if !ok {
		return TemplateIntent{}, emmet.Request{}, false
	}
	profile, ok := language.AbbreviationProfile()
	if !ok || profile.Type != "markup" {
		return TemplateIntent{}, emmet.Request{}, false
	}
	style := e.indentStyle()
	indent := strings.Repeat(" ", min(16, max(1, style.size)))
	if style.tab {
		indent = "\t"
	}
	return intent, emmet.Request{Type: profile.Type, Syntax: profile.Syntax, Indent: indent, BaseIndent: intent.indent, Newline: intent.ending, Selection: intent.variables["TM_SELECTED_TEXT"]}, true
}
