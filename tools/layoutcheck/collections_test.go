package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Resource lists must opt into the shared interaction contract. Every other
// constructor needs a reviewed role. Counts, not just package names, catch a
// second unclassified list added to an already reviewed screen.
func TestCollectionRoles(t *testing.T) {
	single := map[string]int{
		// Single-answer and command pickers, not resource management.
		"screens/filepicker/file_picker.go": 1, // one drive or starting folder
		"input/input.go":                    2, "screens/codeactions/screen.go": 1,
		"screens/launcher/workspace_rows.go": 1, // a workspace to open, on the start page and on workspace home
		"screens/completion/screen.go":       1, "screens/inlay/screen.go": 1, "screens/navigation/screen.go": 1,
		"screens/notebookview/screen.go":              2, // one completion or kernel
		"screens/sessionsettings/session_settings.go": 1,
		"screens/toolsetup/screen.go":                 1, "screens/settingspages/find.go": 1, "viewmodel/editor_snippet.go": 1,
		"screens/boardbrowser/board.go": 1, "screens/memorybrowser/memory_browser.go": 1,
		// Detail navigators: choose one immutable preview, then act on its evidence.
		"screens/gitmerge/resolver.go": 1, "screens/localhistory/safety.go": 1, "viewmodel/editor_recovery_browser.go": 1,
		"screens/launcher/capabilities.go":  1,
		"viewmodel/workspace_hub.go":        1, // Tools opens one Settings destination; it has no group operations.
		"screens/updatework/update_work.go": 1, // Inspect opens one blocker; Force and Cancel apply to the update.
		// Reading surfaces, not independently actionable resources.
		"screens/planpopover/plan.go": 1, "screens/question/reading.go": 1, "screens/question/question.go": 1, "screens/shellchat/chat.go": 1,
		// Settings has an option chooser and a read-only source tree.
		"screens/settingspages/capability_catalog.go": 1,
	}
	// These owners also handle specialized row layout or checked review state.
	custom := map[string]string{
		"screens/activitylist/sections.go":            "screens/activitylist/list.go:EnableRowActions",
		"screens/localhistory/history.go":             "screens/localhistory/history.go:toggleSelected",
		"screens/filepicker/file_picker.go":           "screens/filepicker/file_picker.go:SetSelectionMarks",
		"screens/shelltree/tree.go":                   "screens/shelltree/tree.go:RowGroup",
		"screens/settingspages/capability_catalog.go": "screens/settingspages/capability_store.go:RowMarks",
	}
	root := filepath.Join("..", "..", "tui")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "ui" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(data), "ui.New") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		file, err := parser.ParseFile(token.NewFileSet(), path, data, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		count, joined := 0, 0
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "NewList", "NewTable", "NewTree", "NewVirtualList":
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "ui" {
					count++
				}
			case "SetRowActions":
				joined++
			}
			return true
		})
		if count == 0 {
			return nil
		}
		if spec, ok := custom[rel]; ok {
			owner, symbol, _ := strings.Cut(spec, ":")
			source, err := os.ReadFile(filepath.Join(root, owner))
			if err != nil {
				return err
			}
			if !strings.Contains(string(source), symbol) {
				t.Errorf("%s lost its %s selection owner", rel, symbol)
			}
			joined++
			delete(custom, rel)
		}
		if count != joined+single[rel] {
			t.Errorf("%s: %d collections, %d joined, %d single. Use SetRowActions for resources or document the single choice in TestCollectionRoles.", rel, count, joined, single[rel])
		}
		delete(single, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(custom)+len(single) > 0 {
		t.Errorf("obsolete collection roles: %v %v", custom, single)
	}
}
