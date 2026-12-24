package findinfiles

import (
	"context"
	"strings"

	"crude/tui/editor"
	"crude/workspace/fileio"
)

// FilePreview holds one complete source and the results that adorn it.
type FilePreview struct {
	document *editor.PreviewDocument
	hits     map[int]int
	matches  []editor.SearchMatch
}

// PrepareFilePreview indexes search ranges on the file worker. The result slice
// belongs to this query and is never modified by a selection or a new search.
func PrepareFilePreview(ctx context.Context, ed *editor.PreviewDocument, path string, results []fileio.ProjectSearchMatch) (*FilePreview, error) {
	out := &FilePreview{document: ed, hits: map[int]int{}}
	// One minified line may own every result. Read the actual document once
	// per line and walk its geometry in source order, not once per endpoint.
	type sourceLine struct {
		text   string
		column func(int) int
	}
	lines := make(map[int]sourceLine)
	for i, r := range results {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line := r.Line - 1
		if r.Path != path || r.NameOnly || line < 0 || line >= ed.LineCount() {
			continue
		}
		expected := strings.TrimSuffix(r.LineText, "\r")
		src, ok := lines[line]
		if !ok {
			raw := ed.LineText(line)
			if raw == expected {
				// Reuse verified text so SourceColumns can compare subsequent
				// hits without scanning a second copy of this line.
				raw = expected
			}
			src = sourceLine{raw, editor.RuneColumnMapper(raw, ed.TabWidth())}
			lines[line] = src
		}
		from, to, valid := r.SourceColumns(src.text)
		if !valid || r.FuzzyOnly && src.text != expected {
			continue
		}
		out.hits[i] = len(out.matches)
		if r.FuzzyOnly {
			if len(r.TextMatches) == 0 {
				delete(out.hits, i)
			}
			for _, n := range r.TextMatches {
				sc, ec := src.column(n), src.column(n+1)
				out.matches = append(out.matches, editor.SearchMatch{Start: editor.Position{Line: line, Col: sc}, End: editor.Position{Line: line, Col: max(sc+1, ec)}})
			}
			continue
		}
		endLine := max(line, r.EndLine-1)
		if endLine >= ed.LineCount() {
			delete(out.hits, i)
			continue
		}
		sc, ec := src.column(from), 0
		if endLine == line {
			ec = src.column(to)
		} else {
			ec = editor.RuneColumnMapper(ed.LineText(endLine), ed.TabWidth())(r.EndColumn)
		}
		if line == endLine {
			ec = max(ec, sc+1)
		}
		out.matches = append(out.matches, editor.SearchMatch{Start: editor.Position{Line: line, Col: sc}, End: editor.Position{Line: endLine, Col: ec}})
	}
	return out, nil
}
