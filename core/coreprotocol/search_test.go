package coreprotocol

import (
	"reflect"
	"strings"
	"testing"

	"crude/workspace/fileio"
)

func TestRepeatedSearchLineWireSize(t *testing.T) {
	line := strings.Repeat("x", 4<<20)
	matches := make([]fileio.ProjectSearchMatch, fileio.MaxProjectSearchResults)
	for i := range matches {
		matches[i] = fileio.ProjectSearchMatch{Path: "min.js", Line: 1, Column: i, EndColumn: i + 1, LineText: line, TextMatches: []int{i}}
	}
	result := PackSearchMatches(matches)
	replace := ProjectReplaceRequest{Search: result, Query: "x", Replacement: "y"}
	for name, size := range map[string]int{"result": result.Msgsize(), "replace": replace.Msgsize()} {
		if size > 2*len(line) {
			t.Fatalf("%s: codec would reserve %d bytes for one %d-byte line", name, size, len(line))
		}
		t.Logf("%s: %d bytes for %d hits", name, size, len(matches))
	}
	data, err := Marshal(&replace)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ProjectReplaceRequest
	if err := Decode(data, &decoded); err != nil {
		t.Fatal(err)
	}
	got, err := decoded.Search.Matches()
	if err != nil || len(got) != len(matches) {
		t.Fatalf("hits=%d error=%v", len(got), err)
	}
	if got[0].LineText != line {
		t.Fatal("source text changed")
	}
	for i, m := range got {
		if m.Column != i || m.EndColumn != i+1 || len(m.TextMatches) != 1 || m.TextMatches[0] != i || m.LineText != got[0].LineText || matches[i].LineText != line {
			t.Fatalf("lost position or changed the source of hit %d", i)
		}
	}
}

func TestSearchLineReferencesCheckIdentity(t *testing.T) {
	matches := []fileio.ProjectSearchMatch{{Path: "a", Line: 1, LineText: "one"}, {Path: "b", Line: 1, LineText: "two"}, {Path: "a", Line: 1, LineText: "one"}, {Path: "a", Line: 2}, {Path: "a", Line: 1, LineText: "stale"}}
	result := PackSearchMatches(matches)
	got, err := result.Matches()
	if err != nil || len(got) != len(matches) {
		t.Fatal("missing hits", err)
	}
	for i, m := range got {
		if m.LineText != matches[i].LineText {
			t.Fatalf("wrong line at %d: %s", i, m.LineText)
		}
	}
	for _, refs := range [][]int{{0}, {0, 0, -1, 0, 0}, {0, 0, 3, 0, 0}, {0, 0, 2, 0, 0}, {0, 0, 1, 1, 0}, {0, 0, 1, 0, 1}} {
		result.LineRefs = refs
		if _, err := result.Matches(); err == nil {
			t.Fatalf("accepted invalid references %v", refs)
		}
	}
}

func FuzzSearchLineSharing(f *testing.F) {
	f.Add([]byte{1, 1, 2, 1, 0, 9, 17}, "abc界")
	f.Add([]byte{1, 33}, "same first line")
	f.Add([]byte{0, 0, 0, 0}, "")
	f.Fuzz(func(t *testing.T, locations []byte, text string) {
		if len(locations) > 256 || len(text) > 2048 {
			t.Skip()
		}
		var matches []fileio.ProjectSearchMatch
		for i, b := range locations {
			line := text
			if b&8 != 0 {
				line = ""
			} else if b&16 != 0 {
				line = "different"
			}
			hit := fileio.ProjectSearchMatch{Path: string(rune('a' + b%2)), Line: 1 + int(b>>1&3), LineText: line, Column: i, EndColumn: i + 1}
			if b&32 != 0 {
				hit.EndLine = hit.Line + 1
				hit.MultilineDigest = strings.Repeat("3a", 32)
			}
			matches = append(matches, hit)
		}
		packed := PackSearchMatches(matches)
		raw, err := Marshal(&packed)
		if err != nil {
			t.Fatal(err)
		}
		var result FileSearchResult
		if err := Decode(raw, &result); err != nil {
			t.Fatal(err)
		}
		got, err := result.Matches()
		if err != nil || !reflect.DeepEqual(got, matches) {
			t.Fatalf("source or occurrence changed after wire round trip: %v", err)
		}
	})
}
