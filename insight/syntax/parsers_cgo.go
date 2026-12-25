//go:build cgo

package syntax

import (
	"unsafe"

	"crude/types/syntaxdata"

	tssql "github.com/DerekStride/tree-sitter-sql/bindings/go"
	tsswift "github.com/alex-pinkus/tree-sitter-swift/bindings/go"
	tsdockerfile "github.com/debkanchan/tree-sitter-dockerfile/bindings/go"
	tsdart "github.com/nielsenko/tree-sitter-dart/bindings/go"
	tsnix "github.com/numtide/tree-sitter-nix/bindings/go"
	tsr "github.com/r-lib/tree-sitter-r/bindings/go"
	tshcl "github.com/tree-sitter-grammars/tree-sitter-hcl/bindings/go"
	tskotlin "github.com/tree-sitter-grammars/tree-sitter-kotlin/bindings/go"
	tslua "github.com/tree-sitter-grammars/tree-sitter-lua/bindings/go"
	tsmake "github.com/tree-sitter-grammars/tree-sitter-make/bindings/go"
	tsobjc "github.com/tree-sitter-grammars/tree-sitter-objc/bindings/go"
	tstoml "github.com/tree-sitter-grammars/tree-sitter-toml/bindings/go"
	tsxml "github.com/tree-sitter-grammars/tree-sitter-xml/bindings/go"
	tsyaml "github.com/tree-sitter-grammars/tree-sitter-yaml/bindings/go"
	tszig "github.com/tree-sitter-grammars/tree-sitter-zig/bindings/go"
	ts "github.com/tree-sitter/go-tree-sitter"
	tsbash "github.com/tree-sitter/tree-sitter-bash/bindings/go"
	tscsharp "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"
	tsc "github.com/tree-sitter/tree-sitter-c/bindings/go"
	tscpp "github.com/tree-sitter/tree-sitter-cpp/bindings/go"
	tscss "github.com/tree-sitter/tree-sitter-css/bindings/go"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"
	tshtml "github.com/tree-sitter/tree-sitter-html/bindings/go"
	tsjava "github.com/tree-sitter/tree-sitter-java/bindings/go"
	tsjs "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	tsjson "github.com/tree-sitter/tree-sitter-json/bindings/go"
	tsphp "github.com/tree-sitter/tree-sitter-php/bindings/go"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsruby "github.com/tree-sitter/tree-sitter-ruby/bindings/go"
	tsrust "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
	tscmake "github.com/uyha/tree-sitter-cmake/bindings/go"
	tspowershell "github.com/wharflab/tree-sitter-powershell/bindings/go"
)

// parsers links the C parser of every grammar in the registry.
var parsers = map[syntaxdata.LanguageID]func() unsafe.Pointer{
	Go:           tsgo.Language,
	Python:       tspy.Language,
	JavaScript:   tsjs.Language,
	TypeScript:   tsts.LanguageTypescript,
	TSX:          tsts.LanguageTSX,
	"bash":       tsbash.Language,
	"c":          tsc.Language,
	"c-sharp":    tscsharp.Language,
	"cmake":      tscmake.Language,
	"cpp":        tscpp.Language,
	"css":        tscss.Language,
	"dart":       tsdart.Language,
	"dockerfile": tsdockerfile.Language,
	"hcl":        tshcl.Language,
	"html":       tshtml.Language,
	"java":       tsjava.Language,
	"json":       tsjson.Language,
	"kotlin":     tskotlin.Language,
	"lua":        tslua.Language,
	"make":       tsmake.Language,
	"nix":        tsnix.Language,
	"objc":       tsobjc.Language,
	"php":        tsphp.LanguagePHP,
	"powershell": tspowershell.Language,
	"r":          tsr.Language,
	"ruby":       tsruby.Language,
	"rust":       tsrust.Language,
	"sql":        tssql.Language,
	"swift":      tsswift.Language,
	"toml":       tstoml.Language,
	"xml":        tsxml.LanguageXML,
	"yaml":       tsyaml.Language,
	"zig":        tszig.Language,
}

type grammar struct {
	grammarSource
	language *ts.Language
}

func bundled(id syntaxdata.LanguageID) (grammar, error) {
	source, err := bundledSource(id)
	if err != nil {
		return grammar{}, err
	}
	return grammar{grammarSource: source, language: ts.NewLanguage(parsers[id]())}, nil
}
