package editor

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"crude/insight/catalog"
	"crude/insight/syntax"
	"crude/types/syntaxdata"
)

// SyntaxChoice describes one bundled highlighter that the user can select.
type SyntaxChoice struct {
	ID, Name         string
	FileHint, Search string
}

type syntaxChoice struct {
	SyntaxChoice
	preview   catalog.Preview
	catalogID string
	grammar   syntaxdata.LanguageID
	lexer     chroma.Lexer
}

type syntaxChoiceIndex struct {
	byID  map[string]syntaxChoice
	items []SyntaxChoice
}

var syntaxChoices = sync.OnceValue(buildSyntaxChoices)

// SyntaxChoices returns the bundled choices in display order. Automatic and
// Plain text are separate modes, not highlighters.
func SyntaxChoices() []SyntaxChoice { return slices.Clone(syntaxChoices().items) }

func buildSyntaxChoices() syntaxChoiceIndex {
	index := syntaxChoiceIndex{byID: make(map[string]syntaxChoice)}
	add := func(choice syntaxChoice, labels, files []string) {
		hints := make([]string, 0, len(files))
		for _, file := range files {
			hint := strings.TrimPrefix(file, "*.")
			if hint != file {
				hint = "." + hint
			}
			if hint != "*" && !slices.Contains(hints, hint) {
				hints = append(hints, hint)
			}
		}
		choice.FileHint = strings.Join(hints[:min(2, len(hints))], " ")
		choice.Search = strings.Join(labels, " ") + " " + strings.Join(hints, " ")
		index.byID[choice.ID] = choice
		index.items = append(index.items, choice.SyntaxChoice)
	}

	forName, forID := make(map[string]catalog.Language), make(map[string]catalog.Language)
	languages := catalog.Current().Languages()
	for _, language := range languages {
		key := strings.ToLower(language.Name)
		if forName[key].ID == "" || key == language.ID {
			forName[key] = language
		}
		forID[strings.ToLower(language.ID)] = language
	}
	for _, language := range languages {
		if grammar, ok := syntax.LanguageFor(language); ok {
			name := language.Name
			if forName[strings.ToLower(name)].ID != language.ID {
				variant := language.ID
				switch {
				case len(language.Filenames) > 0:
					variant = language.Filenames[0]
				case len(language.Extensions) > 0:
					variant = strings.ToUpper(strings.TrimPrefix(language.Extensions[0], "."))
				}
				name += " (" + variant + ")"
			}
			add(syntaxChoice{ID: language.ID, Name: name, catalogID: language.ID, grammar: grammar},
				append([]string{language.ID}, language.Linguist...), append(slices.Clone(language.Extensions), language.Filenames...))
		}
	}
	for _, lexer := range lexers.GlobalLexerRegistry.Lexers {
		if plainLexer(lexer) {
			continue
		}
		cfg := lexer.Config()
		// Prefer a name match. Then use an explicit lexer alias that matches
		// a catalog ID. Do not guess from shared extensions such as headers.
		key := strings.ToLower(cfg.Name)
		language := forName[key]
		if language.ID == "" {
			language = forID[key]
		}
		if language.ID == "" {
			for _, alias := range cfg.Aliases {
				if candidate := forID[strings.ToLower(alias)]; candidate.ID != "" {
					language = candidate
					break
				}
			}
		}
		id := "lexer:" + key
		files := append(slices.Clone(cfg.Filenames), cfg.AliasFilenames...)
		labels := slices.Clone(cfg.Aliases)
		if language.ID != "" {
			if existing, ok := index.byID[language.ID]; !ok {
				id = language.ID
			} else if existing.grammar != "" && strings.EqualFold(language.Name, cfg.Name) {
				// One canonical choice per language; the native grammar
				// takes precedence over its lexical equivalent.
				continue
			}
			labels = append(labels, language.ID, language.Name)
			labels = append(labels, language.Linguist...)
			files = append(files, language.Extensions...)
			files = append(files, language.Filenames...)
		}
		if _, exists := index.byID[id]; !exists {
			add(syntaxChoice{ID: id, Name: cfg.Name, catalogID: language.ID, lexer: lexer}, labels, files)
		}
	}
	// Editable formats share a highlighter with ordinary source files. Keep
	// the format choice separate so selecting JSON or XML never guesses a viewer.
	for ext, format := range catalog.FilePreviews() {
		var name string
		switch format {
		case catalog.PreviewSVG:
			name = "SVG"
		case catalog.PreviewNotebook:
			name = "Jupyter Notebook"
		default:
			continue
		}
		lang, ok := catalog.Current().LanguageForPath("file"+ext, nil)
		if !ok {
			continue
		}
		choice := index.byID[lang.ID]
		choice.ID, choice.Name, choice.catalogID, choice.preview = "format:"+string(format), name, lang.ID, format
		add(choice, []string{string(format), lang.Name}, []string{ext})
	}
	slices.SortFunc(index.items, func(a, b SyntaxChoice) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return index
}
