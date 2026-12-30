package fileio

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"crude/types/usertext"
)

func scopeTree(t testing.TB, names ...string) (string, []ProjectFile) {
	t.Helper()
	root := t.TempDir()
	var files []ProjectFile
	for _, rel := range names {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("needle\n"), 0600); err != nil {
			t.Fatal(err)
		}
		files = append(files, ProjectFile{Path: path, Rel: rel})
	}
	return root, files
}

func TestProjectScopeSearchAndCatalog(t *testing.T) {
	root, files := scopeTree(t, "src/nested/deep.go", "src/main_test.go", "src/main.go", "src/Makefile", "src/other.txt", "src/nested/drop/lost.go", "src2/near.go", "root.go")
	for _, tc := range []struct{ folder, masks, want string }{
		{"src", " , *.go, , Makefile, !*_test.go, !**/drop/**, ", "src/Makefile src/main.go src/nested/deep.go"},
		{"src", `src\**\*.go, !src/nested/**`, "src/main.go src/main_test.go"},
		{`src\nested`, "!lost.go", "src/nested/deep.go"},
		{"src", "!*.go, !*.txt", "src/Makefile"},
		{"", "src/*/*.go", "src/nested/deep.go"},
		{"", "**/main[._]*.go", "src/main_test.go"},
		{"src", "nested/**", ""},
		{"src/nested/", " , ", "src/nested/deep.go src/nested/drop/lost.go"},
		{"", "!src/**, !src2/**, **/*.go", "root.go"},
		{"src", "!**/drop/**, src/**/d??p.go", "src/nested/deep.go"},
		{"", "src/nested/, !src/nested/drop/", "src/nested/deep.go"},
	} {
		for _, namesOnly := range []bool{false, true} {
			opts := ProjectSearchOptions{Folder: tc.folder, Files: tc.masks, NamesOnly: namesOnly, Regex: true}
			query := "needle"
			if namesOnly {
				query = ".+"
			}
			for _, catalog := range []bool{false, true} {
				var hits []ProjectSearchMatch
				var err error
				if catalog {
					hits, err = SearchProjectFiles(t.Context(), files, query, opts)
				} else {
					hits, err = SearchProject(t.Context(), root, query, opts)
				}
				var got []string
				for _, h := range hits {
					if h.NameOnly != namesOnly || h.RelativePath == "" {
						t.Fatal(h)
					}
					got = append(got, h.RelativePath)
				}
				slices.Sort(got)
				want := strings.Fields(tc.want)
				slices.Sort(want)
				if err != nil || !slices.Equal(got, want) {
					t.Errorf("%+v catalog=%t got %v, %v; want %v", opts, catalog, got, err, want)
				}
			}
		}
	}
}

func TestProjectScopeRejectsInvalidInputsBeforeReading(t *testing.T) {
	root, files := scopeTree(t, "needle.go")
	for _, mask := range []string{"!", "[", "!src/**/bad[", "../*.go", "C:/outside/*", "src//name", "/root/*", "/", "x//"} {
		opts := ProjectSearchOptions{Folder: "missing", Files: "*.go, " + mask}
		check := func(err error) {
			t.Helper()
			var input usertext.InputError
			if !errors.As(err, &input) || !strings.Contains(input.UserText(), mask) || strings.Contains(input.UserText(), "missing") {
				t.Errorf("invalid %q error: %v", mask, err)
			}
		}
		_, err := SearchProject(t.Context(), root, "needle", opts)
		check(err)
		_, err = SearchProjectFiles(t.Context(), files, "needle", opts)
		check(err)
		_, _, err = PlanProjectReplaceWithReader([]ProjectSearchMatch{{Path: "needle.go", RelativePath: "needle.go", Line: 1, EndColumn: 6}}, "needle", "other", opts, func(string) ([]byte, error) { t.Fatal("read before mask validation"); return nil, nil })
		check(err)
	}
	for _, folder := range []string{"missing", "needle.go", "..", `..\outside`, "src/../..", root, `C:\outside`, `\\host\share`} {
		hits, err := SearchProject(t.Context(), root, "needle", ProjectSearchOptions{Folder: folder})
		var input usertext.InputError
		if len(hits) != 0 || !errors.As(err, &input) {
			t.Errorf("bad folder %q widened search: %v %v", folder, hits, err)
		}
	}
}

func TestProjectScopeFolderLinkCannotEscape(t *testing.T) {
	root, _ := scopeTree(t, "needle.txt")
	outside, _ := scopeTree(t, "inner/needle.txt")
	link := filepath.Join(root, "alias")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Skip(err)
		}
		if out, e := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, outside).CombinedOutput(); e != nil {
			t.Skipf("no directory link support: %s %v", out, e)
		}
	}
	for _, folder := range []string{"alias", "alias/inner"} {
		if hits, err := SearchProject(t.Context(), root, "needle", ProjectSearchOptions{Folder: folder}); err == nil || len(hits) != 0 {
			t.Fatal(folder, hits, err)
		}
	}
}

func TestProjectScopeCaseHiddenAndCancellation(t *testing.T) {
	root, _ := scopeTree(t, "area/main.Go", "area/.private.go", "area/.nested/find.go", "area/node_modules/find.go", "else/main.go")
	opts := ProjectSearchOptions{Folder: "area", Files: "*.go", CaseSensitive: true}
	hits, err := SearchProject(t.Context(), root, "needle", opts)
	if err != nil || (len(hits) == 1) != (runtime.GOOS == "windows") || len(hits) > 1 {
		t.Fatalf("filename case follows platform: %v %v", hits, err)
	}
	opts.IncludeHidden = true
	opts.Files = "*.Go,*.go"
	hits, err = SearchProject(t.Context(), root, "needle", opts)
	if err != nil || len(hits) != 3 {
		t.Fatalf("hidden: %v %v", hits, err)
	}
	for _, opts := range []ProjectSearchOptions{{Folder: "area/.nested"}, {Folder: "area/node_modules", IncludeHidden: true}} {
		if hits, _ := SearchProject(t.Context(), root, "needle", opts); len(hits) != 0 {
			t.Fatal("folder bypassed exclusions", hits)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := SearchProject(ctx, root, "needle", opts); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestProjectScopeReplaceRejectsStaleList(t *testing.T) {
	root, _ := scopeTree(t, "src/main.go", "src/main_test.go", "src2/main.go")
	all, err := SearchProject(t.Context(), root, "needle", ProjectSearchOptions{})
	if err != nil || len(all) != 3 {
		t.Fatal(err)
	}
	opts := ProjectSearchOptions{Folder: "src", Files: "*.go,!*_test.go"}
	if edits, _, err := PlanProjectReplaceWithReader(all, "needle", "next", opts, func(string) ([]byte, error) { t.Fatal("read stale selection"); return nil, nil }); err == nil || len(edits) != 0 {
		t.Fatal("accepted stale list")
	}
	hits, err := SearchProject(t.Context(), root, "needle", opts)
	if err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	edits, _, err := PlanProjectReplace(hits, "needle", "next", opts)
	if err != nil || len(edits) != 1 || edits[0].RelativePath != "src/main.go" || edits[0].NewContent != "next\n" {
		t.Fatal(edits, err)
	}
}

func TestProjectScopePruning(t *testing.T) {
	scope, err := compileProjectScope(ProjectSearchOptions{Files: "src/*/main.go, examples/**/sample.go, !examples/**/cache/**"})
	if err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]bool{"src": true, "src/one": true, "src/one/two": false, "src2": false, "other": false, "examples": true, "examples/a/b": true, "examples/a/cache": false, "examples/cache/sub": false} {
		if got := scope.mayDescend(folder); got != want {
			t.Errorf("descend %q: got %t", folder, got)
		}
	}
	if _, err := SearchProjectFiles(t.Context(), []ProjectFile{{Rel: "src2/other.go"}}, "other", ProjectSearchOptions{NamesOnly: true, Folder: "src"}); err == nil {
		t.Fatal("no indication of a missing catalog folder")
	}
}

func TestProjectScopeKeepsNearestBeforeLimit(t *testing.T) {
	files := []ProjectFile{{Rel: "src/deep/first.go", Text: []byte(strings.Repeat("needle\n", MaxProjectSearchResults))}, {Rel: "src/last.go", Text: []byte("needle")}, {Rel: "src/a.txt", Text: []byte(strings.Repeat("needle\n", MaxProjectSearchResults))}}
	got, err := SearchProjectFiles(t.Context(), files, "needle", ProjectSearchOptions{Folder: "src", Files: "src/**/*.go"})
	if err != nil || len(got) != MaxProjectSearchResults || got[0].RelativePath != "src/last.go" || got[len(got)-1].RelativePath != "src/deep/first.go" {
		t.Fatal("filtered rows displaced a closer result", err, len(got))
	}
}
