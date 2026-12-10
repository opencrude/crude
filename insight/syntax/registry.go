package syntax

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"path"
	"strings"
	"unsafe"

	"crude/insight/catalog"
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

// Only explicitly selected, reviewed grammars/scanners are linked. There is
// no aggregate grammar registry or runtime executable grammar acquisition.
//
//go:embed queries/*.scm
var querySources embed.FS

type grammarSpec struct {
	module, version string
	language        func() unsafe.Pointer
	queries         []string
	// Some upstreams publish the generated C sources or Go bindings on a
	// specific ref instead of in their tagged Go module releases.
	track string
}

const typescriptModule = "github.com/tree-sitter/tree-sitter-typescript"
const typescriptVersion = "v0.23.3-0.20250130221139-75b3874edb2d"

var grammars = map[syntaxdata.LanguageID]grammarSpec{
	Go:           {module: "github.com/tree-sitter/tree-sitter-go", version: "v0.25.0", language: tsgo.Language, queries: []string{"go"}},
	Python:       {module: "github.com/tree-sitter/tree-sitter-python", version: "v0.25.0", language: tspy.Language, queries: []string{"python"}},
	JavaScript:   {module: "github.com/tree-sitter/tree-sitter-javascript", version: "v0.25.0", language: tsjs.Language, queries: []string{"javascript"}},
	TypeScript:   {module: typescriptModule, version: typescriptVersion, language: tsts.LanguageTypescript, queries: []string{"javascript", "typescript"}},
	TSX:          {module: typescriptModule, version: typescriptVersion, language: tsts.LanguageTSX, queries: []string{"javascript", "typescript"}},
	"bash":       {module: "github.com/tree-sitter/tree-sitter-bash", version: "v0.25.1", language: tsbash.Language, queries: []string{"bash"}},
	"c":          {module: "github.com/tree-sitter/tree-sitter-c", version: "v0.24.2", language: tsc.Language, queries: []string{"c"}},
	"c-sharp":    {module: "github.com/tree-sitter/tree-sitter-c-sharp", version: "v0.24.0", language: tscsharp.Language, queries: []string{"c-sharp"}},
	"cmake":      {module: "github.com/uyha/tree-sitter-cmake", version: "v0.7.6", language: tscmake.Language, queries: []string{"cmake"}},
	"cpp":        {module: "github.com/tree-sitter/tree-sitter-cpp", version: "v0.23.4", language: tscpp.Language, queries: []string{"c", "cpp"}},
	"css":        {module: "github.com/tree-sitter/tree-sitter-css", version: "v0.25.0", language: tscss.Language, queries: []string{"css"}},
	"dart":       {module: "github.com/nielsenko/tree-sitter-dart", version: "v0.3.0", language: tsdart.Language, queries: []string{"dart"}},
	"dockerfile": {module: "github.com/debkanchan/tree-sitter-dockerfile", version: "v0.2.2", language: tsdockerfile.Language, queries: []string{"dockerfile"}},
	"hcl":        {module: "github.com/tree-sitter-grammars/tree-sitter-hcl", version: "v1.2.0", language: tshcl.Language, queries: []string{"hcl"}},
	"html":       {module: "github.com/tree-sitter/tree-sitter-html", version: "v0.23.2", language: tshtml.Language, queries: []string{"html"}},
	"java":       {module: "github.com/tree-sitter/tree-sitter-java", version: "v0.23.5", language: tsjava.Language, queries: []string{"java"}},
	"json":       {module: "github.com/tree-sitter/tree-sitter-json", version: "v0.24.8", language: tsjson.Language, queries: []string{"json"}},
	"kotlin":     {module: "github.com/tree-sitter-grammars/tree-sitter-kotlin", version: "v1.1.0", language: tskotlin.Language, queries: []string{"kotlin"}},
	"lua":        {module: "github.com/tree-sitter-grammars/tree-sitter-lua", version: "v0.5.0", language: tslua.Language, queries: []string{"lua"}},
	"make":       {module: "github.com/tree-sitter-grammars/tree-sitter-make", version: "v1.1.1", language: tsmake.Language, queries: []string{"make"}},
	"nix":        {module: "github.com/numtide/tree-sitter-nix", version: "v0.5.0", language: tsnix.Language, queries: []string{"nix"}},
	"objc":       {module: "github.com/tree-sitter-grammars/tree-sitter-objc", version: "v1.2.1-0.20250131075517-181a81b8f23a", language: tsobjc.Language, queries: []string{"c", "objc"}, track: "master"},
	"php":        {module: "github.com/tree-sitter/tree-sitter-php", version: "v0.25.2", language: tsphp.LanguagePHP, queries: []string{"php"}},
	"powershell": {module: "github.com/wharflab/tree-sitter-powershell", version: "v0.38.1", language: tspowershell.Language, queries: []string{"powershell"}},
	"r":          {module: "github.com/r-lib/tree-sitter-r", version: "v1.3.0", language: tsr.Language, queries: []string{"r"}},
	"ruby":       {module: "github.com/tree-sitter/tree-sitter-ruby", version: "v0.23.1", language: tsruby.Language, queries: []string{"ruby"}},
	"rust":       {module: "github.com/tree-sitter/tree-sitter-rust", version: "v0.24.2", language: tsrust.Language, queries: []string{"rust"}},
	"sql":        {module: "github.com/DerekStride/tree-sitter-sql", version: "v0.0.0-20261110201637-2d088525f3f9", language: tssql.Language, queries: []string{"sql"}, track: "gh-pages"},
	"swift":      {module: "github.com/alex-pinkus/tree-sitter-swift", version: "v0.0.0-20261004031734-82bb3a533e08", language: tsswift.Language, queries: []string{"swift"}, track: "with-generated-files"},
	"toml":       {module: "github.com/tree-sitter-grammars/tree-sitter-toml", version: "v0.7.0", language: tstoml.Language, queries: []string{"toml"}},
	"xml":        {module: "github.com/tree-sitter-grammars/tree-sitter-xml", version: "v0.7.0", language: tsxml.LanguageXML, queries: []string{"xml"}},
	"yaml":       {module: "github.com/tree-sitter-grammars/tree-sitter-yaml", version: "v0.7.2", language: tsyaml.Language, queries: []string{"yaml"}},
	"zig":        {module: "github.com/tree-sitter-grammars/tree-sitter-zig", version: "v1.1.2", language: tszig.Language, queries: []string{"zig"}},
}

type grammar struct {
	language *ts.Language
	identity syntaxdata.Identity
	query    string
}

// LanguageForPath returns the linked grammar for a file name, without source.
func LanguageForPath(filePath string) (syntaxdata.LanguageID, bool) {
	return LanguageForSource(filePath, nil)
}

// LanguageForSource returns the linked grammar that the catalog selects from a
// path and an optional bounded prefix of its source.
func LanguageForSource(filePath string, head []byte) (syntaxdata.LanguageID, bool) {
	language, ok := catalog.Current().LanguageForPath(filePath, head)
	if !ok {
		return "", false
	}
	return LanguageFor(language)
}

// LanguageFor returns the linked grammar that the catalog names for a
// language, such as the language a user chose for a file.
func LanguageFor(language catalog.Language) (syntaxdata.LanguageID, bool) {
	id := syntaxdata.LanguageID(language.Grammar)
	if _, ok := grammars[id]; !ok {
		return "", false
	}
	return id, true
}

func bundled(id syntaxdata.LanguageID) (grammar, error) {
	spec, ok := grammars[id]
	if !ok {
		return grammar{}, fmt.Errorf("%w: %s", ErrUnsupported, id)
	}
	g := grammar{
		language: ts.NewLanguage(spec.language()),
		identity: syntaxdata.Identity{Language: id, Grammar: path.Base(spec.module) + "@" + spec.version, Runtime: "go-tree-sitter@v0.25.0+crude-lifetime-1"},
	}
	var source strings.Builder
	for _, name := range spec.queries {
		data, err := querySources.ReadFile("queries/" + name + ".scm")
		if err != nil {
			return grammar{}, err
		}
		source.Write(data)
		source.WriteByte('\n')
	}
	g.query = source.String()
	g.identity.QueryDigest = sha256.Sum256([]byte(g.query))
	return g, nil
}
