package catalog

import (
	_ "embed"
	"encoding/json"
	"maps"
	"path/filepath"
	"strings"
)

// Preview is the kind of rendered view a source file can open.
type Preview string

const (
	// PreviewMarkdown renders a document's Markdown blocks.
	PreviewMarkdown Preview = "markdown"
	// PreviewTypst renders a Typst document's markup and draws its
	// equations and code with the embedded Typst engine.
	PreviewTypst Preview = "typst"
	// PreviewSVG draws a vector image without executing it.
	PreviewSVG Preview = "svg"
	// PreviewModel3D opens a 3D model in a read-only view that the user can
	// turn, move and zoom. The file never opens as text.
	PreviewModel3D Preview = "model3d"
	// PreviewNotebook opens a Jupyter notebook as cells that the user edits
	// and runs. The file text stays one alternative view of the same tab.
	PreviewNotebook Preview = "notebook"
	// PreviewPDF opens a PDF document in a read-only page view with search,
	// selection and links. The file never opens as text.
	PreviewPDF Preview = "pdf"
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
	if id, ok := c.languageIDForPath(path, nil); ok {
		return c.languages[id].Preview
	}
	return ""
}

// FilePreviews returns the explicit format rules, independently of syntax.
func FilePreviews() map[string]Preview { return maps.Clone(previewsByExtension) }
