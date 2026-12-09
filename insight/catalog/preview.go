package catalog

import (
	_ "embed"
	"encoding/json"
	"path/filepath"
	"strings"
)

// Preview is the kind of rendered view a source file can open.
type Preview string

const (
	// PreviewMarkdown renders a document's Markdown blocks.
	PreviewMarkdown Preview = "markdown"
	// PreviewSVG draws a vector image without executing it.
	PreviewSVG Preview = "svg"
)

//go:embed file_previews.json
var previewData []byte

// A specific file format may offer a different preview from other files
// in the same language. These entries do not select syntax or an LSP server.
var previewsByExtension = func() map[string]Preview {
	var result map[string]Preview
	if err := json.Unmarshal(previewData, &result); err != nil {
		panic(err)
	}
	return result
}()

// PreviewForPath selects a rendered view by exact file extension first and
// then by the catalog language. It returns an empty value for source-only files.
func (c *Catalog) PreviewForPath(path string) Preview {
	if preview := previewsByExtension[strings.ToLower(filepath.Ext(path))]; preview != "" {
		return preview
	}
	if id, ok := c.languageIDForPath(path, nil); ok && c.languages[id].MarkdownPreview {
		return PreviewMarkdown
	}
	return ""
}
