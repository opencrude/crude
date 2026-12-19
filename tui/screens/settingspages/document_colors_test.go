package settingspages

import (
	"strings"
	"testing"

	"crude/tui/theme"
	"crude/types/setting"
)

// Document colors match the theme until the user keeps the originals. The
// choice saves as editor.document_colors, and a workspace inherits the
// application's choice until it overrides it.
func TestDocumentColorsChoice(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	if got := m.value(catEditor, "document-colors"); got != setting.DocumentColorsTheme {
		t.Fatalf("default %q", got)
	}
	m.SetValueForTest(catEditor, "document-colors", setting.DocumentColorsOriginal)
	edits := m.Edits()
	if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "editor.document_colors" || string(edits[0].After) != `"original"` {
		t.Fatalf("edits %+v", edits)
	}

	app := setting.App{Editor: setting.Editor{DocumentColors: setting.DocumentColorsOriginal}}
	stored := setting.WorkspaceOverrides{Editor: []byte(`{"tab_size":8}`)}
	ws := NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, stored), nil, setting.ScopeWorkspace, app, stored)
	if ws.value(catEditor, "document-colors") != setting.DocumentColorsOriginal {
		t.Fatal("the workspace did not inherit Original")
	}
	ws.SetValueForTest(catEditor, "document-colors", setting.DocumentColorsTheme)
	if got := setting.MergeAppWorkspace(app, ws.Overrides()).Editor; got.DocumentColorsOrDefault() != setting.DocumentColorsTheme || got.TabSize != 8 {
		t.Fatalf("an explicit Match the theme must override Original: %+v", got)
	}
}
