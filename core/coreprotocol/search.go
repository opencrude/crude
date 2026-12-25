package coreprotocol

import (
	"errors"
	"slices"

	"crude/workspace/fileio"
)

// FileSearchResult carries the same ordered hits in search replies and
// replacement requests. A nonzero LineRefs[i] names an earlier hit (one
// based) with the same source line. Zero always means literal, even for "".
type FileSearchResult struct {
	Hits     []fileio.ProjectSearchMatch `json:"hits"`
	LineRefs []int                       `json:"line_refs"`
}

// MinimumPayloadBytes counts literal bytes and at least one byte per
// position in the packed result. Msgsize is an upper bound and cannot
// establish that a near-limit result is too large to send.
func (r FileSearchResult) MinimumPayloadBytes() int {
	n := len(r.LineRefs)
	for i := range r.Hits {
		h := &r.Hits[i]
		n += len(h.Path) + len(h.RelativePath) + len(h.LineText) + len(h.MultilineDigest) + len(h.PathMatches) + len(h.TextMatches)
	}
	return n
}

// PackSearchMatches shares a line across hits without changing the caller's
// selected rows. Key by location, not by hashing a long line for every hit.
func PackSearchMatches(matches []fileio.ProjectSearchMatch) FileSearchResult {
	type location struct {
		path string
		line int
	}
	out := FileSearchResult{Hits: slices.Clone(matches)}
	first := make(map[location]int)
	for i, hit := range matches {
		if hit.LineText == "" {
			continue
		}
		at := location{hit.Path, hit.Line}
		if j, ok := first[at]; ok && matches[j].LineText == hit.LineText {
			if out.LineRefs == nil {
				out.LineRefs = make([]int, len(matches))
			}
			out.LineRefs[i] = j + 1
			out.Hits[i].LineText = ""
		} else {
			first[at] = i
		}
	}
	return out
}

// Matches restores full lines for presentation and stale-source checks.
// The caller can resolve paths without modifying the wire record.
func (r FileSearchResult) Matches() ([]fileio.ProjectSearchMatch, error) {
	if len(r.LineRefs) != 0 && len(r.LineRefs) != len(r.Hits) {
		return nil, errors.New("invalid search line table")
	}
	hits := slices.Clone(r.Hits)
	for i, ref := range r.LineRefs {
		if ref == 0 {
			continue
		}
		if ref < 1 || ref > i || r.LineRefs[ref-1] != 0 || hits[i].LineText != "" {
			return nil, errors.New("invalid search line reference")
		}
		source := hits[ref-1]
		if source.Path != hits[i].Path || source.Line != hits[i].Line {
			return nil, errors.New("search line belongs to a different location")
		}
		hits[i].LineText = source.LineText
	}
	return hits, nil
}
