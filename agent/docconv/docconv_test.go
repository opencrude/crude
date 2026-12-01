package docconv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/conductor-oss/markitdown"
)

func TestFileConversionMatchesUpstreamDetection(t *testing.T) {
	notebook := `{"cells":[{"cell_type":"markdown","metadata":{},"source":["# Notebook\n","hello"]}],"metadata":{},"nbformat":4,"nbformat_minor":5}`
	for _, tc := range []struct {
		name, content, want string
	}{
		{"notebook.ipynb", notebook, "Notebook"},
		// Detection uses content as well as extension. This must not become
		// a broken PDF just because its file name has a PDF suffix.
		{"misnamed.pdf", "<html><body><h1>Detected HTML</h1></body></html>", "Detected HTML"},
		{"page.html", "<html><body><h1>HTML page</h1></body></html>", "HTML page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.name)
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			upstream, err := markitdown.New().ConvertFile(path)
			if err != nil {
				t.Fatalf("upstream conversion: %v", err)
			}
			got, meta, err := ConvertFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != strings.TrimSpace(upstream.Markdown) || !strings.Contains(got, tc.want) || meta.FileSize != int64(len(tc.content)) {
				t.Fatalf("conversion = %q, meta=%+v; upstream=%q", got, meta, upstream.Markdown)
			}
		})
	}
}
