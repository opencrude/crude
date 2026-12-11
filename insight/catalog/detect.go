package catalog

import (
	"bytes"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// maxShebangBytes bounds the first line that detection reads.
const maxShebangBytes = 256

// SourcePrefixBytes is the most source language detection examines.
const SourcePrefixBytes = 4096

// LanguageForPath identifies the catalog language of a file. head is an
// optional prefix of the file content; nil is valid. The order is: exact file
// names and file name patterns, then the longest catalog extension, then the
// interpreter in a "#!" first line. A pattern that leaves a known extension
// open ranks below that extension. A candidate with matching source evidence
// takes precedence over a name-only candidate. Ties use catalog ID order.
// Linguist data is used to generate the catalog, not at run time.
func (c *Catalog) LanguageForPath(filePath string, head []byte) (Language, bool) {
	id, ok := c.languageIDForPath(filePath, head)
	if !ok {
		return Language{}, false
	}
	return c.Language(id)
}

func (c *Catalog) languageIDForPath(filePath string, head []byte) (string, bool) {
	if filePath == "" {
		return "", false
	}
	candidates := c.pathCandidates(filePath)
	if len(candidates) == 0 {
		if interpreter := shebangInterpreter(head); interpreter != "" {
			candidates = c.byInterpreter[interpreter]
			if len(candidates) == 0 {
				candidates = c.byInterpreter[strings.TrimRight(interpreter, "0123456789.")]
			}
		}
	}
	head = head[:min(len(head), SourcePrefixBytes)]
	var fallback string
	for _, id := range candidates {
		if pattern := c.sourceMatches[id]; pattern != nil {
			if len(head) > 0 && pattern.Match(head) {
				return id, true
			}
		} else if fallback == "" {
			fallback = id
		}
	}
	return fallback, fallback != ""
}

// NeedsSourcePrefix reports whether source could change the file name's result.
func (c *Catalog) NeedsSourcePrefix(filePath string) bool {
	candidates := c.pathCandidates(filePath)
	return len(candidates) == 0 || slices.ContainsFunc(candidates, func(id string) bool {
		return c.sourceMatches[id] != nil
	})
}

func (c *Catalog) pathCandidates(filePath string) []string {
	base := filepath.Base(filePath)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return nil
	}
	extension, byExtension := c.extensionCandidates(base)
	out := slices.Clone(c.exactNames[base])
	for _, rule := range c.filenames {
		// A pattern that leaves a known extension open, such as "dockerfile.*",
		// names a family of files, not their format: "dockerfile.scm" is
		// Scheme. A pattern that spells the extension ("*.blade.php") still wins.
		if len(byExtension) > 0 && len(rule.suffix) < len(extension) {
			continue
		}
		if !strings.HasPrefix(base, rule.prefix) || !strings.HasSuffix(base, rule.suffix) {
			continue
		}
		if matched, _ := filepath.Match(rule.pattern, base); matched && !slices.Contains(out, rule.language) {
			out = append(out, rule.language)
		}
	}
	if len(out) == 0 {
		return byExtension
	}
	slices.Sort(out)
	return out
}

// extensionCandidates returns the longest known dotted suffix and its
// languages, so ".d.ts"-style extensions win over their last component.
func (c *Catalog) extensionCandidates(base string) (string, []string) {
	lower := strings.ToLower(base)
	dots := make([]int, 0, 4)
	for i := len(lower) - 1; i > 0; i-- {
		if lower[i] == '.' {
			dots = append(dots, i)
			if len(dots) == c.maxExtParts {
				break
			}
		}
	}
	for _, dot := range slices.Backward(dots) {
		if ids := c.byExtension[lower[dot:]]; len(ids) > 0 {
			return lower[dot:], ids
		}
	}
	return "", nil
}

// shebangInterpreter returns the interpreter name of a "#!" first line:
// the base name of the program, or for env the first operand that is not an
// option or an assignment.
func shebangInterpreter(head []byte) string {
	if !bytes.HasPrefix(head, []byte("#!")) {
		return ""
	}
	line := head[2:]
	if len(line) > maxShebangBytes {
		line = line[:maxShebangBytes]
	}
	if end := bytes.IndexAny(line, "\r\n"); end >= 0 {
		line = line[:end]
	}
	fields := strings.Fields(string(line))
	if len(fields) == 0 {
		return ""
	}
	interpreter := path.Base(fields[0])
	if interpreter == "env" {
		interpreter = ""
		for _, field := range fields[1:] {
			if strings.HasPrefix(field, "-") || strings.Contains(field, "=") {
				continue
			}
			interpreter = path.Base(field)
			break
		}
	}
	return interpreter
}
