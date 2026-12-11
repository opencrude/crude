package snippet

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTemplatePrefixIndexCoversAutomaticEntries(t *testing.T) {
	library, err := builtInTemplates()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, entry := range library.all {
		if entry.FileTemplate {
			continue
		}
		for _, scope := range entry.Scopes {
			for _, language := range scope.Languages {
				if language == "global" || language == "all" {
					language = ""
				}
				for _, prefix := range entry.Prefix {
					if prefix != "" && !strings.ContainsRune(prefix, '\n') {
						want[language+"\t"+prefix+"|"] = true
					}
				}
			}
		}
	}
	if !slices.Equal(templatePrefixes, slices.Sorted(maps.Keys(want))) {
		t.Fatal("automatic prefix index does not match the compiled corpus")
	}
	if HasTemplatePrefix("go", "go", "base") || !HasTemplatePrefix("html", "html", "base") {
		t.Fatal("a markup-only prefix affected Tab in Go")
	}
	if !HasTemplatePrefix("cobol", "cobol", "IEBGENER ") || HasTemplatePrefix("cobol", "cobol", "IEBGENER") {
		t.Fatal("prefix lookup did not preserve the trailing space")
	}
}

func TestEmbeddedTemplateCorpusCompilesEveryEntry(t *testing.T) {
	library, err := builtInTemplates()
	if err != nil {
		t.Fatal(err)
	}
	if len(library.all) != 6343 {
		t.Fatalf("expected the entire pinned corpus, got %d", len(library.all))
	}
	variables := map[string]string{"TM_FILENAME": "sample.file", "TM_FILENAME_BASE": "sample", "TM_SELECTED_TEXT": "selected", "CURRENT_YEAR": "2026"}
	failures := 0
	for _, entry := range library.all {
		text, plan, err := entry.expand(variables)
		if err != nil {
			failures++
			if failures <= 16 {
				t.Errorf("%s: %v", entry.ID, err)
			}
			continue
		}
		if plan == nil || Validate(text, plan) != nil {
			t.Fatalf("%s: no checked insertion plan", entry.ID)
		}
	}
	if failures != 0 {
		t.Fatalf("%d template definitions failed", failures)
	}
}

func TestTemplateLookupUsesExactPrefixAndLanguage(t *testing.T) {
	rows, err := Templates("go", "go", "sample.go", "for")
	if err != nil || len(rows) == 0 {
		t.Fatalf("Go for prefix: %+v %v", rows, err)
	}
	for _, row := range rows {
		if !strings.Contains(row.ID, "go.json:") && !strings.Contains(row.ID, "global.json") {
			t.Fatal("wrong scope", row.ID)
		}
	}
	rows, err = Templates("go", "go", "sample.go", "fo")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		for _, prefix := range row.Prefix {
			if prefix == "fo" {
				return
			}
		}
	}
	if len(rows) > 0 {
		t.Fatal("a partial prefix matched")
	}
}

func TestTemplatePickerScopeIndexPreservesCorpusOrder(t *testing.T) {
	library, err := builtInTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct{ language, wire, name string }{
		{"go", "go", "main.go"},
		{"tsx", "typescriptreact", "View.tsx"},
		{"javascript", "javascriptreact", "View.jsx"},
		{"unknown", "unknown", "note.txt"},
	} {
		t.Run(file.name, func(t *testing.T) {
			path := filepath.Join("project", "src", file.name)
			var want []string
			for _, entry := range library.all {
				if entry.applies(file.language, file.wire, filepath.ToSlash(path)) {
					want = append(want, entry.ID)
				}
			}
			rows, err := Templates(file.language, file.wire, path, "")
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(rows))
			for i, row := range rows {
				got[i] = row.ID
			}
			if !slices.Equal(got, want) {
				t.Fatalf("indexed picker returned %d rows instead of the %d applicable rows in order", len(got), len(want))
			}
		})
	}
}

func BenchmarkTemplatePickerForLanguage(b *testing.B) {
	if _, err := builtInTemplates(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		rows, err := Templates("go", "go", "main.go", "")
		if err != nil || len(rows) == 0 {
			b.Fatalf("load Go picker rows: %d, %v", len(rows), err)
		}
	}
}
