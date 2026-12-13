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

// The editor stores explicit choices by syntax ID. A choice selects a linked
// grammar, a bundled lexer, or plain text. Automatic preserves normal path-based
// detection and any existing lexical coverage. Language servers ignore it.

// PlainTextName is the display name of a document without highlighting.
const PlainTextName = "Plain text"

// LanguageChoice returns the syntax ID that the user chose for the
// document, setting.PlainTextLanguage, or "" when its name decides. A stored
// ID that no longer has a highlighter is ignored.
func (e *Editor) LanguageChoice() string {
	if e.buf == nil {
		return ""
	}
	if e.filePath != "" {
		return FileLanguageChoice(e.filePath, e.buf.languageChoices)
	}
	return validLanguageChoice(e.buf.pathlessLanguage)
}

// FileLanguageChoice returns the effective saved choice, even for an unopened file.
func FileLanguageChoice(path string, choices map[string]string) string {
	return validLanguageChoice(choices[setting.FileLanguageKey(path)])
}

func validLanguageChoice(choice string) string {
	if choice == "" || choice == setting.PlainTextLanguage {
		return choice
	}
	if _, ok := syntaxChoices().byID[choice]; !ok {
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
// syntax ID, setting.PlainTextLanguage, or "" for its name. The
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

// DocumentPreview resolves the same explicit choice and document name as
// highlighting, including named buffers which do not yet have a file path.
func (e *Editor) DocumentPreview() catalog.Preview {
	choice := e.LanguageChoice()
	if choice == "" {
		return catalog.Current().PreviewForPath(e.languagePath())
	}
	if format := syntaxChoices().byID[choice].preview; format != "" {
		return format
	}
	if language, ok := e.catalogLanguage(); ok && language.MarkdownPreview {
		return catalog.PreviewMarkdown
	}
	return ""
}

// LanguageName is the display name of the language that highlights the
// document now.
func (e *Editor) LanguageName() string {
	if choice := e.LanguageChoice(); choice != "" {
		return SyntaxChoiceName(choice)
	}
	return e.DetectedLanguageName()
}

// SyntaxChoiceName returns the display name for an explicit syntax choice.
func SyntaxChoiceName(choice string) string {
	switch choice {
	case "":
		return ""
	case setting.PlainTextLanguage:
		return PlainTextName
	default:
		return syntaxChoices().byID[choice].Name
	}
}

// DetectedLanguageName is the language selected by the document name and
// source, independently of any explicit highlighting choice.
func (e *Editor) DetectedLanguageName() string {
	return e.detectedLanguage().label
}

// DetectLanguageName returns the display name for automatic, path-based detection.
func DetectLanguageName(path string) string {
	language, _ := catalog.Current().LanguageForPath(path, nil)
	return detectedLanguageName(path, language)
}

func detectedLanguageName(path string, language catalog.Language) string {
	if language.Name != "" {
		return language.Name
	}
	if lexer := rendering.MatchLexer(path); lexer != nil && !plainLexer(lexer) {
		return lexer.Config().Name
	}
	return PlainTextName
}

type detectedLanguage struct {
	catalog         *catalog.Catalog
	buffer          *PieceTable
	path            string
	revision        uint64
	sourceSensitive bool
	language        catalog.Language
	label           string
}

// detectedLanguage caches name-only detection across edits, and evidence
// from an ambiguous filename for one exact source revision.
func (e *Editor) detectedLanguage() *detectedLanguage {
	c, path := catalog.Current(), e.languagePath()
	d := &e.detected
	if d.catalog == c && d.path == path && d.buffer == e.buf &&
		(!d.sourceSensitive || d.revision == e.Revision()) {
		return d
	}
	sensitive := c.NeedsSourcePrefix(path)
	var prefix []byte
	if sensitive && e.buf != nil {
		prefix = e.buf.sourcePrefix(catalog.SourcePrefixBytes)
	}
	language, _ := c.LanguageForPath(path, prefix)
	label := d.label
	if d.path != path || d.language.Name != language.Name || label == "" {
		label = detectedLanguageName(path, language)
	}
	*d = detectedLanguage{c, e.buf, path, e.Revision(), sensitive, language, label}
	return d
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

// languageKey identifies editing facts without constructing a string on paint.
type languageKey struct {
	catalog                *catalog.Catalog
	path, choice, detected string
}

func (e *Editor) languageKey() languageKey {
	key := languageKey{path: e.languagePath(), choice: e.LanguageChoice()}
	if key.choice != "" {
		key.catalog = catalog.Current()
		return key
	}
	detected := e.detectedLanguage()
	key.catalog, key.detected = detected.catalog, detected.language.ID
	return key
}

// catalogLanguage is the catalog language of the document. Plain text has
// no catalog language and no editing facts.
func (e *Editor) catalogLanguage() (catalog.Language, bool) {
	switch choice := e.LanguageChoice(); choice {
	case "":
		language := e.detectedLanguage().language
		return language, language.ID != ""
	case setting.PlainTextLanguage:
		return catalog.Language{}, false
	default:
		return catalog.Current().Language(syntaxChoices().byID[choice].catalogID)
	}
}

// syntaxLexer chooses the bundled lexer for automatic or explicit highlighting.
func (e *Editor) syntaxLexer() chroma.Lexer {
	switch choice := e.LanguageChoice(); choice {
	case "":
		if lexer := rendering.MatchLexer(e.languagePath()); lexer != nil {
			return lexer
		}
	case setting.PlainTextLanguage:
		// The plain lexer emits a single uncolored span and retains the
		// bracket index, just like an automatically detected text file.
		return lexers.Get(setting.PlainTextLanguage)
	default:
		if lexer := syntaxChoices().byID[choice].lexer; lexer != nil {
			return lexer
		}
	}
	return lexers.Fallback
}

func plainLexer(lexer chroma.Lexer) bool {
	name := lexer.Config().Name
	return name == lexers.Fallback.Config().Name || strings.EqualFold(name, "plaintext")
}

// nativeLanguage is the linked tree-sitter grammar of the document's
// language.
func (e *Editor) nativeLanguage() (syntaxdata.LanguageID, bool) {
	choice := e.LanguageChoice()
	if choice == "" {
		return syntax.LanguageFor(e.detectedLanguage().language)
	}
	if choice == setting.PlainTextLanguage {
		return "", false
	}
	grammar := syntaxChoices().byID[choice].grammar
	return grammar, grammar != ""
}

// sharedSyntax reports whether the core's syntax applies. The core parses a
// document with the grammar that its path selects; a choice of another
// language is parsed here.
func (e *Editor) sharedSyntax() bool {
	if e.LanguageChoice() == "" {
		return true
	}
	chosen, native := e.nativeLanguage()
	if !native {
		return false
	}
	if p := e.documentProjection; p != nil {
		detected, _ := syntax.LanguageForSource(e.filePath, p.snapshot.Text)
		return chosen == detected
	}
	detected, _ := syntax.LanguageFor(e.detectedLanguage().language)
	return chosen == detected
}
