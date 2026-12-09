package editor

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"crude/insight/catalog"
	"crude/insight/syntax"
	"crude/tui/rendering"
	"crude/types/setting"
	"crude/types/syntaxdata"
)

// The editor stores explicit choices by catalog ID. A choice selects a linked
// tree-sitter grammar or plain text. Automatic preserves normal path-based
// detection and any existing lexical coverage. Language servers ignore it.

// PlainTextName is the display name of a document without highlighting.
const PlainTextName = "Plain text"

// LanguageChoice returns the catalog language ID that the user chose for the
// document, setting.PlainTextLanguage, or "" when its name decides. A stored
// ID that the catalog no longer has is ignored.
func (e *Editor) LanguageChoice() string {
	if e.buf == nil {
		return ""
	}
	choice := e.buf.pathlessLanguage
	if e.filePath != "" {
		choice = e.buf.languageChoices[setting.FileLanguageKey(e.filePath)]
	}
	if choice == "" || choice == setting.PlainTextLanguage {
		return choice
	}
	if language, ok := catalog.Current().Language(choice); !ok || !hasNativeLanguage(language) {
		return ""
	}
	return choice
}

// SetLanguageChoices installs the remembered choice of every file. The map
// is read, never changed. Every view of a document whose choice changed
// highlights it again.
func (e *Editor) SetLanguageChoices(choices map[string]string) {
	if e.buf == nil {
		return
	}
	before := e.LanguageChoice()
	e.buf.languageChoices = choices
	if e.LanguageChoice() != before {
		e.languageChanged()
	}
}

// SetPathlessLanguage chooses the language of a document without a path: a
// catalog language ID, setting.PlainTextLanguage, or "" for its name. The
// choice lasts while the document is open.
func (e *Editor) SetPathlessLanguage(choice string) {
	if e.buf == nil {
		return
	}
	before := e.LanguageChoice()
	e.buf.pathlessLanguage = choice
	if e.LanguageChoice() != before {
		e.languageChanged()
	}
}

func (e *Editor) languageChanged() {
	e.eachView(func(view *Editor) { view.initChroma() })
}

// LanguageName is the display name of the language that highlights the
// document now.
func (e *Editor) LanguageName() string {
	if e.languageLabel != "" {
		return e.languageLabel
	}
	return PlainTextName
}

func (e *Editor) currentLanguageLabel() string {
	switch choice := e.LanguageChoice(); choice {
	case "":
		return e.DetectedLanguageName()
	case setting.PlainTextLanguage:
		return PlainTextName
	default:
		language, _ := catalog.Current().Language(choice)
		return language.Name
	}
}

// DetectedLanguageName is the display name of the language that the
// document's name selects.
func (e *Editor) DetectedLanguageName() string {
	path := e.languagePath()
	if language, ok := catalog.Current().LanguageForPath(path, nil); ok && language.Name != "" {
		return language.Name
	}
	if lexer := rendering.MatchLexer(path); lexer != nil && !plainLexer(lexer) {
		return lexer.Config().Name
	}
	return PlainTextName
}

func (e *Editor) languagePath() string {
	if e.filePath != "" {
		return e.filePath
	}
	if p := e.documentProjection; p != nil {
		return p.snapshot.Name
	}
	return e.title
}

// languageKey identifies the inputs of the document's language facts.
func (e *Editor) languageKey() string {
	return e.languagePath() + "\x00" + e.LanguageChoice()
}

// catalogLanguage is the catalog language of the document. Plain text has
// no catalog language and no editing facts.
func (e *Editor) catalogLanguage() (catalog.Language, bool) {
	switch choice := e.LanguageChoice(); choice {
	case "":
		return catalog.Current().LanguageForPath(e.languagePath(), nil)
	case setting.PlainTextLanguage:
		return catalog.Language{}, false
	default:
		return catalog.Current().Language(choice)
	}
}

// syntaxLexer keeps the existing lexical fallback for automatic detection only.
func (e *Editor) syntaxLexer() chroma.Lexer {
	switch e.LanguageChoice() {
	case "":
		if lexer := rendering.MatchLexer(e.languagePath()); lexer != nil {
			return lexer
		}
	case setting.PlainTextLanguage:
		// The plain lexer emits a single uncolored span and retains the
		// bracket index, just like an automatically detected text file.
		return lexers.Get(setting.PlainTextLanguage)
	}
	return lexers.Fallback
}

func plainLexer(lexer chroma.Lexer) bool {
	name := lexer.Config().Name
	return name == lexers.Fallback.Config().Name || strings.EqualFold(name, "plaintext")
}

func hasNativeLanguage(language catalog.Language) bool {
	_, ok := syntax.LanguageFor(language)
	return ok
}

// nativeLanguage is the linked tree-sitter grammar of the document's
// language.
func (e *Editor) nativeLanguage() (syntaxdata.LanguageID, bool) {
	if e.LanguageChoice() == "" {
		return syntax.LanguageForPath(e.languagePath())
	}
	language, ok := e.catalogLanguage()
	if !ok {
		return "", false
	}
	return syntax.LanguageFor(language)
}

// sharedSyntax reports whether the core's syntax applies. The core parses a
// document with the grammar that its path selects; a choice of another
// language is parsed here.
func (e *Editor) sharedSyntax() bool {
	if e.LanguageChoice() == "" {
		return true
	}
	chosen, native := e.nativeLanguage()
	detected, shared := syntax.LanguageForPath(e.filePath)
	return native && shared && chosen == detected
}
