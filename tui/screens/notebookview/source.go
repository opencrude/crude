package notebookview

import (
	"strings"

	"crude/text/nbformat"
	"crude/tui/editor"
	"crude/tui/screens/shelleditor"
	"crude/tui/ui"
	"crude/types/setting"
)

// Only the active surface participates in input. Command mode paints the
// same document, including its already prepared syntax, without a caret.
type cellEditor struct {
	*shelleditor.Screen
	owner   *Screen
	doc     *editor.Editor
	source  string
	lastUse uint64
}

// SetEditorClipboard supplies the shell's ordinary document copy handler.
func (s *Screen) SetEditorClipboard(bind func(*editor.Editor)) { s.clipboardEditor = bind }

// SetEditorSettings applies file editor presentation to the inline surfaces.
// Cells wrap to the available width and L controls their number lane.
func (s *Screen) SetEditorSettings(p setting.Editor) {
	p.FileLanguages = nil
	p.Minimap = false
	p.WordWrap = true
	if s.settings.TabSize == p.TabSize && s.settings.SyntaxTheme == p.SyntaxTheme && s.settings.IndentSize == p.IndentSize && s.settings.IndentStyle == p.IndentStyle && s.settings.TextDirection == p.TextDirection && s.settings.IndentGuides == p.IndentGuides && s.settings.RenderWhitespace == p.RenderWhitespace && s.settings.WordWrapColumn == p.WordWrapColumn {
		return
	}
	s.settings = p
	for _, v := range s.sources {
		v.doc.SetPresentation(p)
	}
	s.invalidateRenders()
}

func (s *Screen) syncLanguage() {
	language := strings.TrimSpace(s.kernel.language)
	if language == "" {
		language = s.choice.Language
	}
	var alias, extension string
	if language == "" {
		language = s.nb.Language()
		if info, ok := s.nb.Metadata.Object("language_info"); ok {
			alias, _ = info.String("pygments_lexer")
			extension, _ = info.String("file_extension")
		}
	}
	key := language + "\x00" + alias + "\x00" + extension
	if s.languageKey == key {
		return
	}
	if language == "" && alias == "" && extension == "" {
		language = "python"
	}
	s.languageKey, s.language = key, editor.InlineLanguage(language, alias, extension)
	s.invalidateRenders()
}

func (s *Screen) sourceFor(c *nbformat.Cell) *cellEditor {
	key, text := c.Key(), c.Source()
	language := s.language
	switch c.Type {
	case nbformat.CellMarkdown:
		language = editor.InlineLanguage("markdown", "", "")
	case nbformat.CellRaw:
		language = setting.PlainTextLanguage
	}
	v := s.sources[key]
	if v != nil && v.source != text {
		v.doc.Close()
		v = nil
	}
	if v == nil {
		doc := editor.NewInline(s.th, text, language)
		if s.clipboardEditor != nil {
			s.clipboardEditor(doc)
		}
		v = &cellEditor{Screen: shelleditor.NewWithID(s.th, ui.NewID(s.ID(), "editor")), owner: s, doc: doc, source: text}
		v.Bind(doc)
		v.SetTokens(s.tokens)
		if s.settings.WordWrap {
			doc.SetPresentation(s.settings)
		}
		s.sources[key] = v
	} else {
		v.doc.SetPathlessLanguage(language)
	}
	v.doc.SetLineNumbers(s.lineNumbers && c.Type == nbformat.CellCode)
	v.lastUse = s.layoutSeq
	if s.mode == editMode && key == s.editKey {
		s.editor = v
	}
	return v
}

func (s *Screen) pruneSources() {
	for key, v := range s.sources {
		if v.lastUse+1 < s.layoutSeq && (s.mode != editMode || s.editor != v) {
			v.doc.Close()
			delete(s.sources, key)
		}
	}
}
func (s *Screen) closeSources() {
	for _, v := range s.sources {
		v.doc.Close()
	}
	clear(s.sources)
	s.editor = nil
}

// VisitEditors registers the bounded viewport set with the existing syntax
// scheduler and shutdown barrier, not a second notebook worker pool.
func (s *Screen) VisitEditors(visit func(*editor.Editor)) {
	for _, v := range s.sources {
		visit(v.doc)
	}
}

// RefreshEditor applies a row or syntax notification only to its live owner.
func (s *Screen) RefreshEditor(ed *editor.Editor) bool {
	for key, v := range s.sources {
		if v.doc == ed {
			if c, _ := s.cellByKey(key); c != nil {
				m := s.metaFor(c)
				m.src, m.render = nil, nil
				s.dirty = true
			}
			return true
		}
	}
	return false
}
