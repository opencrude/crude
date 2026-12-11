package snippet

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"crude/types/insight"
	"github.com/bmatcuk/doublestar/v4"
)

//go:embed templates.json.gz
var templateAsset []byte

//go:embed templates.sha256
var templateDigest string

//go:embed templates.prefixes
var templatePrefixAsset string

var templatePrefixes = strings.Split(strings.TrimSuffix(templatePrefixAsset, "\n"), "\n")

// HasTemplatePrefix reports whether the compiled corpus could match Tab in
// this language. The worker still checks the exact file and source scope.
// The small index keeps a plain Tab off the worker, even with a cold corpus.
func HasTemplatePrefix(languageID, wireID, prefix string) bool {
	if prefix == "" {
		return false
	}
	for _, scope := range [...]string{"", languageID, wireID} {
		if _, ok := slices.BinarySearch(templatePrefixes, scope+"\t"+prefix+"|"); ok {
			return true
		}
	}
	return false
}

// Template is one compiled package entry. Entries are immutable; the caller
// may copy its identity and captions, but has no access to the renderer data.
type Template struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Prefix         []string `json:"prefix"`
	FileTemplate   bool     `json:"fileTemplate,omitempty"`
	NeedsClipboard bool     `json:"-"`
}

type templateRecord struct {
	Template
	Scopes []templateScope `json:"scopes"`
	Scope  string          `json:"scope,omitempty"`
	Body   []templateNode  `json:"body"`
}

type templateScope struct{ Languages, Include, Exclude []string }
type templateNode struct {
	Text      string
	Stop      *int
	Variable  string
	Children  []templateNode
	Choices   []string
	Transform *insight.SnippetTransform
}

type templateLibrary struct {
	all        []templateRecord
	byPrefix   map[string][]int
	byLanguage map[string][]int
	global     []int
}

var builtInTemplates = sync.OnceValues(readTemplates)

func readTemplates() (*templateLibrary, error) {
	expected := strings.TrimSpace(templateDigest)
	digest := sha256.Sum256(templateAsset)
	if hex.EncodeToString(digest[:]) != expected {
		return nil, fmt.Errorf("compiled templates do not match their source inventory")
	}
	gzipReader, err := gzip.NewReader(bytes.NewReader(templateAsset))
	if err != nil {
		return nil, err
	}
	defer func() { _ = gzipReader.Close() }()
	const maxCatalogBytes = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(gzipReader, maxCatalogBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxCatalogBytes {
		return nil, ErrLimit
	}
	var pack struct {
		Version        int
		Source, Parser string
		Entries        []templateRecord
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&pack); err != nil {
		return nil, err
	}
	if pack.Version != 1 || pack.Source == "" || pack.Parser == "" || len(pack.Entries) == 0 || len(pack.Entries) > 10000 {
		return nil, ErrInvalid
	}
	known := make(map[string]bool, len(pack.Entries))
	lib := &templateLibrary{all: pack.Entries, byPrefix: make(map[string][]int), byLanguage: make(map[string][]int)}
	for i, t := range pack.Entries {
		if t.ID == "" || t.Name == "" || known[t.ID] || len(t.Scopes) == 0 {
			return nil, ErrInvalid
		}
		known[t.ID] = true
		lib.all[i].NeedsClipboard = containsVariable(t.Body, "CLIPBOARD")
		for _, prefix := range t.Prefix {
			if prefix != "" {
				lib.byPrefix[prefix] = append(lib.byPrefix[prefix], i)
			}
		}
		for _, rule := range t.Scopes {
			for _, language := range rule.Languages {
				if language == "global" || language == "all" {
					lib.global = appendTemplateIndex(lib.global, i)
				} else {
					lib.byLanguage[language] = appendTemplateIndex(lib.byLanguage[language], i)
				}
			}
		}
	}
	return lib, nil
}

// The corpus is indexed in order. A repeated scope for the same entry adds
// no second candidate or picker row.
func appendTemplateIndex(index []int, entry int) []int {
	if len(index) == 0 || index[len(index)-1] != entry {
		return append(index, entry)
	}
	return index
}

// Templates returns a detached set of applicable exact-prefix rows, or the
// language's picker rows for an empty prefix. It only uses the built-in corpus.
func Templates(languageID, wireID, path, prefix string) ([]Template, error) {
	library, err := builtInTemplates()
	if err != nil {
		return nil, err
	}
	path = filepath.ToSlash(path)
	var out []Template
	include := func(t templateRecord) {
		if t.FileTemplate && prefix != "" || !t.applies(languageID, wireID, path) {
			return
		}
		// The unexported subtypes still carry mutable slices; keep them private
		// to the library when handing a row to the editor.
		out = append(out, Template{ID: t.ID, Name: t.Name, Description: t.Description, Prefix: slices.Clone(t.Prefix), FileTemplate: t.FileTemplate, NeedsClipboard: t.NeedsClipboard})
	}
	if prefix != "" {
		for _, i := range library.byPrefix[prefix] {
			include(library.all[i])
		}
		return out, nil
	}
	// Merge the relevant, sorted index buckets instead of scanning the corpus.
	// One entry may be both global and language-specific, or match both IDs.
	// applies still gates path restrictions and definition scope.
	buckets := [3][]int{library.global, library.byLanguage[languageID]}
	if wireID != languageID {
		buckets[2] = library.byLanguage[wireID]
	}
	for {
		next := len(library.all)
		for _, bucket := range buckets {
			if len(bucket) != 0 {
				next = min(next, bucket[0])
			}
		}
		if next == len(library.all) {
			break
		}
		include(library.all[next])
		for i, bucket := range buckets {
			if len(bucket) != 0 && bucket[0] == next {
				buckets[i] = bucket[1:]
			}
		}
	}
	return out, nil
}

func (t templateRecord) applies(languageID, wireID, path string) bool {
	if t.Scope != "" {
		allowed := false
		for language := range strings.SplitSeq(t.Scope, ",") {
			scope := strings.TrimSpace(language)
			allowed = allowed || scope == languageID || scope == wireID
		}
		if !allowed {
			return false
		}
	}
	for _, rule := range t.Scopes {
		languages := rule.Languages
		if !slices.Contains(languages, languageID) && !slices.Contains(languages, wireID) && !slices.Contains(languages, "global") && !slices.Contains(languages, "all") {
			continue
		}
		if len(rule.Include) > 0 && !matchesTemplatePaths(rule.Include, path) || matchesTemplatePaths(rule.Exclude, path) {
			continue
		}
		return true
	}
	return false
}

func matchesTemplatePaths(patterns []string, path string) bool {
	for _, pattern := range patterns {
		name := path
		if !strings.Contains(pattern, "/") {
			name = filepath.Base(path)
		}
		if ok, err := doublestar.Match(pattern, name); err == nil && ok {
			return true
		}
	}
	return false
}

// ExpandTemplate resolves one exact installed entry. Variables are read only
// from the supplied, detached context; an undefined variable uses the template
// default, or its editable name when no default is declared.
func ExpandTemplate(id string, variables map[string]string) (string, *insight.CompletionSnippet, error) {
	library, err := builtInTemplates()
	if err != nil {
		return "", nil, err
	}
	index, found := slices.BinarySearchFunc(library.all, id, func(a templateRecord, b string) int { return strings.Compare(a.ID, b) })
	if !found {
		return "", nil, ErrInvalid
	}
	return library.all[index].expand(variables)
}

func (t templateRecord) expand(variables map[string]string) (string, *insight.CompletionSnippet, error) {
	compiler := templateCompiler{variables: variables, defs: make(map[int]node), unknown: make(map[string]int)}
	compiler.limit = highestTemplateStop(t.Body)
	tree, err := compiler.compile(t.Body, -1, 0)
	if err != nil {
		return "", nil, err
	}
	return expand(tree, compiler.defs)
}

func highestTemplateStop(parts []templateNode) int {
	maximum := 0
	for _, part := range parts {
		if part.Stop != nil {
			maximum = max(maximum, *part.Stop)
		}
		maximum = max(maximum, highestTemplateStop(part.Children))
	}
	return maximum
}

type templateCompiler struct {
	variables    map[string]string
	defs         map[int]node
	unknown      map[string]int
	limit, nodes int
}

func (c *templateCompiler) compile(parts []templateNode, parent, depth int) ([]node, error) {
	if depth > MaxDepth {
		return nil, ErrLimit
	}
	var out []node
	for _, part := range parts {
		c.nodes++
		if c.nodes > maxNodes {
			return nil, ErrLimit
		}
		if part.Variable != "" {
			value, provided := c.variables[part.Variable]
			if provided || part.Transform != nil {
				if part.Transform != nil {
					var err error
					value, err = ApplyTransform(part.Transform, value)
					if err != nil {
						return nil, err
					}
				}
				out = append(out, node{stop: -1, text: value})
			} else if len(part.Children) != 0 {
				fallback, err := c.compile(part.Children, parent, depth+1)
				if err != nil {
					return nil, err
				}
				out = append(out, fallback...)
			} else {
				stop, ok := c.unknown[part.Variable]
				if !ok {
					c.limit++
					if c.limit > MaxStop {
						return nil, ErrLimit
					}
					stop = c.limit
					c.unknown[part.Variable] = stop
					c.defs[stop] = node{stop: stop, parts: []node{{stop: -1, text: part.Variable}}}
				}
				out = append(out, node{stop: stop})
			}
			continue
		}
		if part.Stop == nil {
			if len(part.Choices) != 0 || !utf8.ValidString(part.Text) {
				return nil, ErrInvalid
			}
			out = append(out, node{stop: -1, text: part.Text})
			continue
		}
		stop := *part.Stop
		if stop < 0 || stop > MaxStop {
			return nil, ErrLimit
		}
		if part.Transform != nil {
			out = append(out, node{stop: stop, transform: part.Transform})
			continue
		}
		def := node{stop: stop}
		if len(part.Children) == 1 && len(part.Children[0].Choices) != 0 {
			def.choices = part.Children[0].Choices
		} else {
			children, err := c.compile(part.Children, stop, depth+1)
			if err != nil {
				return nil, err
			}
			def.parts = children
		}
		if stop == parent {
			// An enclosing stop already owns this span. A nested occurrence with
			// the same identity is its own definition, not an additional field.
			out = append(out, def.parts...)
			continue
		}
		if _, defined := c.defs[stop]; !defined && (len(def.parts) > 0 || len(def.choices) > 0) {
			c.defs[stop] = def
		}
		out = append(out, node{stop: stop})
	}
	return out, nil
}

func containsVariable(parts []templateNode, name string) bool {
	for _, part := range parts {
		if part.Variable == name || containsVariable(part.Children, name) {
			return true
		}
	}
	return false
}
