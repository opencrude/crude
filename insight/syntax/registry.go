package syntax

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"path"
	"strings"

	"crude/insight/catalog"
	"crude/types/syntaxdata"
)

// Only explicitly selected, reviewed grammars/scanners are linked. There is
// no aggregate grammar registry or runtime executable grammar acquisition.
//
//go:embed queries/*.scm queries/places/*.scm
var querySources embed.FS

type grammarSpec struct {
	module, version string
	queries         []string
	// Some upstreams publish the generated C sources or Go bindings on a
	// specific ref instead of in their tagged Go module releases.
	track string
	// places names the query that finds the parts of a document with other
	// comment marks (places.go).
	places string
}

const typescriptModule = "github.com/tree-sitter/tree-sitter-typescript"
const typescriptVersion = "v0.23.3-0.20250130221139-75b3874edb2d"

var grammars = map[syntaxdata.LanguageID]grammarSpec{
	Go:           {module: "github.com/tree-sitter/tree-sitter-go", version: "v0.25.0", queries: []string{"go"}},
	Python:       {module: "github.com/tree-sitter/tree-sitter-python", version: "v0.25.0", queries: []string{"python"}},
	JavaScript:   {module: "github.com/tree-sitter/tree-sitter-javascript", version: "v0.25.0", queries: []string{"javascript"}, places: "javascript"},
	TypeScript:   {module: typescriptModule, version: typescriptVersion, queries: []string{"javascript", "typescript"}},
	TSX:          {module: typescriptModule, version: typescriptVersion, queries: []string{"javascript", "typescript"}, places: "javascript"},
	"bash":       {module: "github.com/tree-sitter/tree-sitter-bash", version: "v0.25.1", queries: []string{"bash"}},
	"c":          {module: "github.com/tree-sitter/tree-sitter-c", version: "v0.24.2", queries: []string{"c"}},
	"c-sharp":    {module: "github.com/tree-sitter/tree-sitter-c-sharp", version: "v0.25.0", queries: []string{"c-sharp"}},
	"cmake":      {module: "github.com/uyha/tree-sitter-cmake", version: "v0.7.7", queries: []string{"cmake"}},
	"cpp":        {module: "github.com/tree-sitter/tree-sitter-cpp", version: "v0.23.4", queries: []string{"c", "cpp"}},
	"css":        {module: "github.com/tree-sitter/tree-sitter-css", version: "v0.25.0", queries: []string{"css"}},
	"dart":       {module: "github.com/nielsenko/tree-sitter-dart", version: "v0.3.0", queries: []string{"dart"}},
	"dockerfile": {module: "github.com/debkanchan/tree-sitter-dockerfile", version: "v0.2.2", queries: []string{"dockerfile"}},
	"hcl":        {module: "github.com/tree-sitter-grammars/tree-sitter-hcl", version: "v1.2.0", queries: []string{"hcl"}},
	"html":       {module: "github.com/tree-sitter/tree-sitter-html", version: "v0.23.2", queries: []string{"html"}, places: "html"},
	"java":       {module: "github.com/tree-sitter/tree-sitter-java", version: "v0.23.5", queries: []string{"java"}},
	"json":       {module: "github.com/tree-sitter/tree-sitter-json", version: "v0.24.8", queries: []string{"json"}},
	"kotlin":     {module: "github.com/tree-sitter-grammars/tree-sitter-kotlin", version: "v1.2.0", queries: []string{"kotlin"}},
	"lua":        {module: "github.com/tree-sitter-grammars/tree-sitter-lua", version: "v0.5.0", queries: []string{"lua"}},
	"make":       {module: "github.com/tree-sitter-grammars/tree-sitter-make", version: "v1.1.1", queries: []string{"make"}},
	"nix":        {module: "github.com/numtide/tree-sitter-nix", version: "v0.5.0", queries: []string{"nix"}},
	"objc":       {module: "github.com/tree-sitter-grammars/tree-sitter-objc", version: "v1.2.1-0.20261228132614-5d70a4c66f22", queries: []string{"c", "objc"}, track: "master"},
	"php":        {module: "github.com/tree-sitter/tree-sitter-php", version: "v0.26.0", queries: []string{"php"}, places: "php"},
	"powershell": {module: "github.com/wharflab/tree-sitter-powershell", version: "v0.38.1", queries: []string{"powershell"}},
	"r":          {module: "github.com/r-lib/tree-sitter-r", version: "v1.3.0", queries: []string{"r"}},
	"ruby":       {module: "github.com/tree-sitter/tree-sitter-ruby", version: "v0.23.1", queries: []string{"ruby"}},
	"rust":       {module: "github.com/tree-sitter/tree-sitter-rust", version: "v0.24.2", queries: []string{"rust"}},
	"sql":        {module: "github.com/DerekStride/tree-sitter-sql", version: "v0.0.0-20261216044459-df94628d6880", queries: []string{"sql"}, track: "gh-pages"},
	"swift":      {module: "github.com/alex-pinkus/tree-sitter-swift", version: "v0.0.0-20261227005937-f137ac5cee3e", queries: []string{"swift"}, track: "with-generated-files"},
	"toml":       {module: "github.com/tree-sitter-grammars/tree-sitter-toml", version: "v0.7.0", queries: []string{"toml"}},
	"xml":        {module: "github.com/tree-sitter-grammars/tree-sitter-xml", version: "v0.7.0", queries: []string{"xml"}},
	"yaml":       {module: "github.com/tree-sitter-grammars/tree-sitter-yaml", version: "v0.8.0", queries: []string{"yaml"}},
	"zig":        {module: "github.com/tree-sitter-grammars/tree-sitter-zig", version: "v1.1.2", queries: []string{"zig"}},
}

type grammarSource struct {
	identity syntaxdata.Identity
	query    string
	places   string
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

func bundledSource(id syntaxdata.LanguageID) (grammarSource, error) {
	spec, ok := grammars[id]
	if !ok {
		return grammarSource{}, fmt.Errorf("%w: %s", ErrUnsupported, id)
	}
	g := grammarSource{
		identity: syntaxdata.Identity{Language: id, Grammar: path.Base(spec.module) + "@" + spec.version, Runtime: "go-tree-sitter@v0.25.0+crude-lifetime-1"},
	}
	var source strings.Builder
	for _, name := range spec.queries {
		data, err := querySources.ReadFile("queries/" + name + ".scm")
		if err != nil {
			return grammarSource{}, err
		}
		source.Write(data)
		source.WriteByte('\n')
	}
	g.query = source.String()
	if spec.places != "" {
		data, err := querySources.ReadFile("queries/places/" + spec.places + ".scm")
		if err != nil {
			return grammarSource{}, err
		}
		g.places = string(data)
	}
	g.identity.QueryDigest = sha256.Sum256([]byte(g.query + g.places))
	return g, nil
}
