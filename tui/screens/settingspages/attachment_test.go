package settingspages

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
)

func TestAttachmentOpenGeneralFieldChoicesAndSearch(t *testing.T) {
	for _, choice := range []string{"", "system", "file-manager", "crude", "unknown"} {
		t.Run(choice, func(t *testing.T) {
			m := New(theme.DefaultDark(), setting.App{UI: setting.UI{AttachmentOpen: choice}}, nil)
			form := m.categories[catUI].Form
			field := form.Field("attachment-open")
			if field == nil || field.Label != "Open attachments in" || field.Style != ui.StyleSegmented {
				t.Fatalf("missing native destination segments: %+v", field)
			}
			want := []ui.FormOption{{ID: "system", Label: "System app"}, {ID: "file-manager", Label: "File manager"}, {ID: "crude", Label: "Crude"}}
			if !reflect.DeepEqual(field.Options, want) {
				t.Fatalf("destination options = %+v", field.Options)
			}
			if section := form.Field("attachments"); section == nil || section.Label != "Attachments" {
				t.Fatal("missing Attachments section")
			}
			expected := choice
			if expected == "" || expected == "unknown" {
				expected = "system"
			}
			if field.Value.String() != expected || m.AppSettings().UI.AttachmentOpen != expected || len(m.Edits()) != 0 {
				t.Fatalf("untouched preference did not round-trip cleanly: %+v", field)
			}
			if !strings.Contains(field.Description, "low-resolution") || len(field.Description) > 80 {
				t.Fatalf("preview limitation missing or help too long: %q", field.Description)
			}
		})
	}
	m := New(theme.DefaultDark(), setting.App{}, nil)
	for _, query := range []string{"attachments", "attachment-open", "low-resolution"} {
		m.SetSearchQuery(query)
		if !slices.Contains(m.visibleCategoryIndices(), catUI) {
			t.Fatalf("General not discoverable by %q", query)
		}
	}
}

func TestAttachmentOpenSparseFormEditsPreserveSiblings(t *testing.T) {
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		t.Run(string(scope), func(t *testing.T) {
			app := setting.App{UI: setting.UI{AttachmentOpen: "file-manager", SidebarWidth: 42, ShowIcons: new(true), CompactMode: true, MessageDelay: 15, AnimationsEnabled: true}}
			setting.ApplyAppDefaults(&app)
			stored := setting.WorkspaceOverrides{UI: json.RawMessage(`{"show_hidden_files":true}`), Editor: json.RawMessage(`{"tab_size":8}`)}
			current := app
			if scope == setting.ScopeWorkspace {
				current = setting.MergeAppWorkspace(app, stored)
			}
			m := NewScoped(theme.DefaultDark(), current, nil, scope, app, stored)
			m.SetValueForTest(catUI, "attachment-open", "system")
			edits := m.Edits()
			if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui.attachment_open" || string(edits[0].After) != `"system"` {
				t.Fatalf("destination edit replayed neighbors: %+v", edits)
			}
			want := current.UI
			want.AttachmentOpen = "system"
			if got := m.AppSettings().UI; !reflect.DeepEqual(got, want) {
				t.Fatalf("collector changed untouched General values: %+v, want %+v", got, want)
			}
			if scope == setting.ScopeWorkspace {
				got := m.Overrides()
				if string(got.UI) != `{"attachment_open":"system","show_hidden_files":true}` || string(got.Editor) != `{"tab_size":8}` {
					t.Fatalf("workspace save changed neighbors: %+v", got)
				}
			}
		})
	}
}

func TestHiddenFilePreferenceDefaultsAndExplicitOff(t *testing.T) {
	app := setting.App{}
	m := New(theme.DefaultDark(), app, nil)
	if field := m.categories[catAppearance].Form.Field("show-hidden"); field == nil || field.Value.String() != "on" {
		t.Fatal("the General page did not show the default On value")
	}
	if edits := m.Edits(); len(edits) != 0 {
		t.Fatalf("opening Settings made a default explicit: %+v", edits)
	}
	m.SetValueForTest(catAppearance, "show-hidden", "off")
	edits := m.Edits()
	if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui.show_hidden_files" || string(edits[0].After) != "false" {
		t.Fatalf("hiding files did not create the exact preference: %+v", edits)
	}
	stored, err := setting.PatchStored(nil, edits)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded setting.App
	if err := setting.DecodeStored(stored, &reloaded); err != nil {
		t.Fatal(err)
	}
	if reloaded.UI.ShowHiddenFilesOrDefault() {
		t.Fatal("explicit Off did not survive a reload")
	}
	workspace := setting.WorkspaceOverrides{UI: json.RawMessage(`{"show_hidden_files":true}`)}
	if !setting.MergeAppWorkspace(reloaded, workspace).UI.ShowHiddenFilesOrDefault() {
		t.Fatal("the workspace could not override the application choice")
	}
}

func TestFileTreePreferencesDefaultOnAndSaveOnlyChangedFields(t *testing.T) {
	app := setting.App{}
	m := New(theme.DefaultDark(), app, nil)
	fields := map[string]string{
		"show-hidden": "show_hidden_files",
		"show-icons":  "show_icons",
		"git-status":  "show_git_status",
		"diagnostics": "show_diagnostics",
	}
	for field, path := range fields {
		if got := m.value(catAppearance, field); got != "on" {
			t.Fatalf("%s is %q with no preference; want On", field, got)
		}
		m.SetValueForTest(catAppearance, field, "off")
		edits := m.Edits()
		if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui."+path || string(edits[0].After) != "false" {
			t.Errorf("turning off %s produced edits %+v; want one explicit Off", field, edits)
		}
		m.SetValueForTest(catAppearance, field, "on")
	}
	if edits := m.Edits(); len(edits) != 0 {
		t.Fatalf("putting the controls back produced edits: %+v", edits)
	}
}

func TestAttachmentOpenNativeControlAndPaint(t *testing.T) {
	for _, size := range [][2]int{{130, 36}, {80, 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			th := theme.DefaultDark()
			m := New(th, setting.App{}, nil)
			m.SelectCategory(catUI)
			s := NewSurface(th, m)
			host := ui.NewHost(th, s)
			host.Resize(size[0], size[1])
			host.Layout()
			id := ui.NewID(WorkspaceSettingsFormID, "attachment-open")
			field, path := s.controlField(id)
			if field == nil || path != "ui.attachment_open" {
				t.Fatalf("wrong stable preference metadata: %q", path)
			}
			effect, human, err := s.ControlMetadata(id, "form.changed")
			if err != nil || effect != control.Write || human || !s.ControlValueAllowed(id) {
				t.Fatalf("ordinary preference control denied: %s, %v, %v", effect, human, err)
			}
			if !s.form.FocusField("attachment-open") {
				t.Fatal("attachment destination cannot receive focus")
			}
			native := s.form.Field("attachment-open")
			result, err := native.HandleControl(ui.EventContext{}, ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"crude"`)})
			if err != nil || !result.Handled {
				t.Fatalf("native destination edit failed: %v", err)
			}
			host.MarkLayout()
			host.Layout()
			buf := surface.NewCellBuffer(size[0], size[1])
			host.Paint(buf)
			painted := bufferPlain(buf)
			for _, text := range []string{"Attachments", "Open attachments in", "Crude"} {
				if !strings.Contains(painted, text) {
					t.Fatalf("destination UI missing %q:\n%s", text, painted)
				}
			}
			if m.AppSettings().UI.AttachmentOpen != "crude" || len(m.Edits()) != 1 {
				t.Fatal("native interaction did not update the preference draft")
			}
		})
	}
}

func TestAttachmentOpenGeneralResetPreservesOtherDrafts(t *testing.T) {
	app := setting.App{UI: setting.UI{AttachmentOpen: "file-manager"}}
	setting.ApplyAppDefaults(&app)
	stored := setting.WorkspaceOverrides{UI: json.RawMessage(`{"attachment_open":"crude","sidebar_width":45}`), Editor: json.RawMessage(`{"tab_size":8}`)}
	m := NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, stored), nil, setting.ScopeWorkspace, app, stored)
	m.SelectCategory(catUI)
	m.SetValueForTest(catUI, "attachment-open", "system")
	m.SetValueForTest(catEditor, "tab-size", "2")
	edits, ok := m.PageResetEdits()
	if !ok {
		t.Fatal("General reset unavailable")
	}
	if err := setting.ApplyEdits(&stored, edits); err != nil {
		t.Fatal(err)
	}
	next := m.SectionResetModel(app, setting.MergeAppWorkspace(app, stored), stored, catUI)
	if next.AppSettings().UI.AttachmentOpen != "file-manager" || next.AppSettings().Editor.TabSize != 2 {
		t.Fatal("reset did not restore application choice and preserve unrelated draft")
	}
	if got := next.Overrides(); string(got.UI) != `{"sidebar_width":45}` || string(got.Editor) != `{"tab_size":2}` {
		t.Fatalf("reset saved stale General draft or lost Editor: %+v", got)
	}
}
