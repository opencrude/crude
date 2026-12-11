package settingspages

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/fileuri"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
)

func TestCodeToolsDescribesPreparedTreeDigest(t *testing.T) {
	text := toolDescription(insight.CodeTool{Package: "fixture", DigestOrigin: "prepared-tree"})
	if !strings.Contains(text, "Calculated from installed files, not a source checksum") ||
		strings.Contains(text, "Checked against the source checksum") {
		t.Fatalf("prepared digest provenance is misleading: %q", text)
	}
}

func TestLanguageToolsWheelReadingSurvivesPointerLeaveAndRefresh(t *testing.T) {
	for _, size := range []ui.Size{{W: 160, H: 40}, {W: 80, H: 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m, s, _ := codeToolsFixture(t)
			s.lsp.project.SetChecked(false)
			s.lsp.installed.SetChecked(false)
			s.lsp.all.SetChecked(true)
			s.lsp.filterTouched = true
			s.lsp.refreshRows()
			host := ui.NewHost(theme.DefaultDark(), s)
			host.Resize(size.W, size.H)
			host.Layout()
			rect, ok := host.ScreenRect(s.lsp.table.ID())
			if !ok || s.lsp.table.Scroll().MaxOffset() == 0 {
				t.Fatal("language tools collection is not mounted and scrollable")
			}
			for range 4 {
				host.Handle(tea.MouseWheelMsg{X: rect.X + 2, Y: rect.Y + 2, Button: tea.MouseWheelDown})
			}
			before := s.lsp.table.Scroll().Offset()
			if before == 0 {
				t.Fatal("the real Settings list did not scroll")
			}
			host.Handle(tea.MouseMotionMsg{X: 1, Y: 1})
			s.SetModel(m)
			host.MarkLayout()
			host.Layout()
			if got := s.lsp.table.Scroll().Offset(); got != before {
				t.Fatalf("leaving/refreshing Language Tools reset scroll: %d -> %d", before, got)
			}
		})
	}
}

func TestLanguageToolsManagedDetailsScrollInMountedSettings(t *testing.T) {
	m, s, _ := codeToolsFixture(t)
	for index, row := range s.lsp.table.Rows() {
		if row.ID == "managed/fixture/v1-digest" {
			s.lsp.table.SelectIndex(index)
			break
		}
	}
	s.lsp.openTool()
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(80, 24)
	host.Layout()
	formRect, ok := host.ScreenRect(LanguageServerFormID)
	if !ok {
		t.Fatal("tool details form is not mounted")
	}
	field := s.lsp.form.Field("tool-overview")
	area := field.Area()
	fieldRect, areaRect := field.Bounds(), area.Bounds()
	x := formRect.X + fieldRect.X + areaRect.X + 1
	y := formRect.Y + fieldRect.Y + areaRect.Y
	seen := false
	for range 12 {
		host.Handle(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown})
		// Inventory refreshes retain the same page; they must not throw away
		// the reader's position while it is being browsed.
		s.SetModel(m)
		host.Layout()
		buffer := surface.NewCellBuffer(80, 24)
		host.Paint(buffer)
		if strings.Contains(bufferPlain(buffer), "Checksum source") {
			seen = true
			break
		}
	}
	if !seen {
		t.Fatalf("managed tool checksum never became visible; scroll offset %d", area.ScrollOffset())
	}
	m.codeTools.inventory.Tools[0].Source = "updated registry"
	s.SetModel(m)
	host.Layout()
	buffer := surface.NewCellBuffer(80, 24)
	host.Paint(buffer)
	if got := bufferPlain(buffer); !strings.Contains(got, "updated registry") {
		t.Fatalf("changed tool details did not replace the reader at the top:\n%s", got)
	}
}

func TestLanguageToolsReturnFromLaunchEditorRestoresDetails(t *testing.T) {
	for _, action := range []string{"lsp.cancel", "settings.breadcrumb.back"} {
		t.Run(action, func(t *testing.T) {
			m, s, _ := codeToolsFixture(t)
			for index, row := range s.lsp.table.Rows() {
				if row.ID == "managed/fixture/v1-digest" {
					s.lsp.table.SelectIndex(index)
					break
				}
			}
			s.lsp.openTool()
			var id string
			for _, server := range m.lspServers() {
				id = server.id
				break
			}
			if id == "" {
				t.Fatal("no language server is available for the launch editor")
			}
			s.lsp.begin(id)
			if s.lsp.draft == nil {
				t.Fatal("launch editor did not open")
			}
			if action == "lsp.cancel" {
				s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: action})
			} else {
				s.HandleAction(ui.EventContext{}, ui.Action{ID: action})
			}
			if s.lsp.draft != nil || s.lsp.form.Field("tool-overview") == nil {
				t.Fatal("return from launch editor did not restore tool details")
			}
		})
	}
}

type codeToolsStub struct {
	inventory                insight.CodeToolInventory
	preview                  insight.CodeToolRemovalPreview
	reads, previews, removes int
	unused                   bool
	ids                      []string
	err                      error
	removeErr                error
}

func (s *codeToolsStub) ReadCodeToolInventory(_ context.Context, offset, limit int) (insight.CodeToolInventory, error) {
	s.reads++
	out := s.inventory
	out.HistoryOffset = offset
	return out, s.err
}
func (s *codeToolsStub) PreviewCodeToolRemoval(_ context.Context, ids []string, unused bool) (insight.CodeToolRemovalPreview, error) {
	s.previews++
	s.ids, s.unused = ids, unused
	return s.preview, s.err
}
func (s *codeToolsStub) RemoveCodeTools(_ context.Context, preview insight.CodeToolRemovalPreview) error {
	s.removes++
	if preview.Token != s.preview.Token {
		return errors.New("wrong preview")
	}
	if s.err == nil {
		s.inventory.Tools = nil
	}
	if s.removeErr != nil {
		return s.removeErr
	}
	return s.err
}

func codeToolsFixture(t *testing.T) (*Model, *WorkspaceSettingsSurface, *codeToolsStub) {
	t.Helper()
	tool := insight.CodeTool{ID: "fixture/v1-digest", Package: "fixture", Version: "v1", Size: 2048, Dir: "C:/managed/fixture", Executable: "C:/managed/fixture/files/server",
		Source: "test registry", URL: "https://example.test/tool", SHA256: "reviewed-sha256", DigestOrigin: "first-download",
		Licenses: []string{"MIT"}, InstalledBy: "automatic with user approval", Approval: "review-123",
		Workspaces: []string{"C:/project"}, InstalledAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		FileEntries: []insight.CodeToolFile{{Path: "files/server", Kind: "file", Size: 2048}, {Path: "manifest.json", Kind: "file", Size: 100}}}
	stub := &codeToolsStub{inventory: insight.CodeToolInventory{Tools: []insight.CodeTool{tool}, TotalBytes: 2048,
		Unmanaged: []insight.UnmanagedCodeTool{{Name: "personal-server", Executable: "C:/user/bin/server", Source: "path"}},
		History:   []insight.CodeToolHistoryEvent{{Kind: "install-failed", Package: "other", Detail: "download failed", By: "user"}}},
		preview: insight.CodeToolRemovalPreview{Tools: []insight.CodeTool{tool}, Paths: []string{tool.Dir}, Bytes: 2148, Token: "native-review"}}
	m := New(theme.DefaultDark(), setting.App{}, nil)
	m.SelectCategory(catLanguageServers)
	s := NewSurface(theme.DefaultDark(), m)
	cmd := s.SetCodeTools(stub)
	if cmd == nil || stub.reads != 0 {
		t.Fatal("binding must defer I/O")
	}
	m.Update(cmd())
	s.SetModel(m)
	return m, s, stub
}

func applyCodeToolsCommand(t *testing.T, m *Model, s *WorkspaceSettingsSurface, action string) {
	t.Helper()
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: action})
	if result.Cmd == nil {
		t.Fatalf("missing command: %s", action)
	}
	m.Update(result.Cmd())
	s.SetModel(m)
}

func TestCodeToolsSettingsDetailsAndRemovalNeedExactNativeDecision(t *testing.T) {
	m, s, stub := codeToolsFixture(t)
	for index, row := range s.lsp.table.Rows() {
		if row.ID == "managed/fixture/v1-digest" {
			s.lsp.table.SelectIndex(index)
			break
		}
	}
	s.lsp.openTool()
	for _, want := range []string{"test registry", "https://example.test/tool", "reviewed-sha256", "MIT", "review-123", "C:/project", "Installed:"} {
		if !strings.Contains(s.lsp.form.Field("tool-overview").FieldState().Value.String(), want) {
			t.Fatalf("accountability missing %q", want)
		}
	}
	s.lsp.detailPage = "files"
	s.lsp.showDetail()
	if !strings.Contains(s.lsp.form.Field("tool-files").FieldState().Value.String(), "manifest.json") {
		t.Fatal("exact files absent")
	}
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 80, H: 24}} {
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(size.W, size.H)
		host.Layout()
		if !s.lsp.form.FocusField("tool-files") {
			t.Fatal("managed file list is not keyboard reachable")
		}
		plain := bufferPlain(paintAccountSurface(t, s, size.W, size.H))
		if !strings.Contains(plain, "manifest.json") || !strings.Contains(plain, "files/server") {
			t.Fatalf("exact managed files were not rendered at %+v:\n%s", size, plain)
		}
	}
	if result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.confirm-remove"}); result.Cmd != nil {
		t.Fatal("unreviewed action removed tools")
	}
	applyCodeToolsCommand(t, m, s, "settings.code-tools.remove")
	if stub.removes != 0 || m.codeTools.preview == nil || stub.previews != 1 {
		t.Fatal("preview changed files or missing review")
	}
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 80, H: 24}} {
		plain := bufferPlain(paintAccountSurface(t, s, size.W, size.H))
		if !strings.Contains(plain, "Review removal") || !strings.Contains(plain, "Will remove") || !strings.Contains(plain, "Remove") {
			t.Fatalf("review not rendered at %+v:\n%s", size, plain)
		}
	}
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.remove"})
	prompt := result.Cmd().(PromptMsg)
	if !s.PromptRelevant(prompt) || prompt.Kind != PromptRemoveCodeTools || stub.removes != 0 {
		t.Fatal("native confirmation missing")
	}
	applyCodeToolsCommand(t, m, s, "settings.code-tools.confirm-remove")
	if stub.removes != 1 || s.PromptRelevant(prompt) || len(m.codeTools.inventory.Tools) != 0 || m.codeTools.preview != nil {
		t.Fatal("remove outcome did not refresh/invalidate review")
	}
}

func TestCodeToolsSettingsUnusedCancellationAndStaleResults(t *testing.T) {
	m, s, stub := codeToolsFixture(t)
	applyCodeToolsCommand(t, m, s, "settings.code-tools.remove-unused")
	if !stub.unused || len(stub.ids) != 0 {
		t.Fatal("Remove unused selected a different operation")
	}
	prompt := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.remove"}).Cmd().(PromptMsg)
	m.SelectCategory(catEditor)
	if s.PromptRelevant(prompt) || m.codeTools.preview != nil {
		t.Fatal("page switch retained consent")
	}
	m.SelectCategory(catLanguageServers)
	s.SetModel(m)
	cmd := m.beginCodeTools("refresh", nil, false, 0)
	s.CancelCodeTools()
	before := stub.reads
	m.Update(cmd())
	if stub.reads != before || m.codeTools.busy {
		t.Fatal("closed Settings started queued I/O")
	}
	m.Update(CodeToolsResultMsg{Target: m, Generation: m.codeTools.generation - 1, Operation: "preview", Preview: stub.preview})
	if m.codeTools.preview != nil {
		t.Fatal("old result reopened removal")
	}
}

func TestCodeToolsSettingsMountedInventoryAndFailure(t *testing.T) {
	m, s, stub := codeToolsFixture(t)
	for index, row := range s.lsp.table.Rows() {
		if row.ID == "external/C:/user/bin/server" {
			s.lsp.table.SelectIndex(index)
			break
		}
	}
	s.lsp.openTool()
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 80, H: 24}} {
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(size.W, size.H)
		host.Layout()
		if !s.lsp.form.FocusField("tool-overview") {
			t.Fatal("unmanaged tool not keyboard reachable")
		}
		plain := bufferPlain(paintAccountSurface(t, s, size.W, size.H))
		if !strings.Contains(plain, "outside Crude") || !strings.Contains(plain, "cannot remove") {
			t.Fatalf("unmanaged protection not rendered:\n%s", plain)
		}
		if strings.Contains(plain, "[ Save ]") {
			t.Fatal("inventory offered preference Save")
		}
	}
	if s.lsp.bar.ActionEnabled("settings.code-tools.remove") {
		t.Fatal("unmanaged tool offered removal")
	}
	stub.err = errors.New("disk unavailable")
	applyCodeToolsCommand(t, m, s, "settings.code-tools.refresh")
	if !strings.Contains(m.codeTools.notice, "disk unavailable") || m.codeTools.busy {
		t.Fatal("read failure missing")
	}
}

func TestCodeToolsSettingsRemoveFailureObservesInventoryWithoutReplay(t *testing.T) {
	m, s, stub := codeToolsFixture(t)
	applyCodeToolsCommand(t, m, s, "settings.code-tools.remove-unused")
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.remove"})
	stub.removeErr = errors.New("could not clean the removal folder")
	applyCodeToolsCommand(t, m, s, "settings.code-tools.confirm-remove")
	if stub.removes != 1 || stub.reads != 2 || len(m.codeTools.inventory.Tools) != 0 ||
		m.codeTools.preview != nil || !strings.Contains(m.codeTools.notice, "could not clean") {
		t.Fatal("removal error did not observe the actual store without replay")
	}
}

func TestLanguageToolsCombinesConfigurationAndInstallOwnership(t *testing.T) {
	managed := insight.CodeTool{ID: "fixture/v1-digest", Package: "fixture", Version: "v1",
		Command: "fixture-server", Executable: "/crude/fixture/bin/fixture-server", Size: 2048,
		FileEntries: []insight.CodeToolFile{{Path: "bin/fixture-server", Kind: "file", Size: 2048}}}
	stub := &codeToolsStub{inventory: insight.CodeToolInventory{
		Tools:     []insight.CodeTool{managed},
		Unmanaged: []insight.UnmanagedCodeTool{{Name: "personal", Command: "personal-server", Executable: "/user/bin/personal-server", Source: "path"}},
	}}
	cfg := setting.DefaultLSP()
	cfg.Languages["fixture"] = setting.LSPLanguage{Enabled: true, Command: "fixture-server", Extensions: []string{".fx"}, LanguageID: "fixture"}
	cfg.Languages["personal"] = setting.LSPLanguage{Enabled: true, Command: "personal-server", Extensions: []string{".ps"}, LanguageID: "personal"}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	s := NewSurface(theme.DefaultDark(), m)
	cmd := s.SetCodeTools(stub)
	m.Update(cmd())
	s.SetModel(m)

	var names []string
	for _, index := range m.pageOrder() {
		names = append(names, m.categories[index].Name)
	}
	for _, obsolete := range []string{"Language Servers", "Code intelligence tools"} {
		if strings.Contains(strings.Join(names, "\n"), obsolete) {
			t.Fatalf("separate page %q remains in the Settings rail: %v", obsolete, names)
		}
	}
	if !strings.Contains(strings.Join(names, "\n"), "Language Tools") {
		t.Fatalf("combined page is missing: %v", names)
	}
	var rows strings.Builder
	for _, row := range s.lsp.table.Rows() {
		for _, cell := range row.Cells {
			rows.WriteString(cell.Text)
			rows.WriteByte(' ')
		}
		rows.WriteByte('\n')
	}
	for _, want := range []string{"fixture", "Crude", "personal", "Outside Crude"} {
		if !strings.Contains(rows.String(), want) {
			t.Fatalf("combined table is missing %q:\n%s", want, rows.String())
		}
	}
}

func TestLanguageToolsMountedManagedRemovalAndExternalProtection(t *testing.T) {
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 80, H: 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			tool := insight.CodeTool{ID: "fixture/v1-digest", Package: "fixture", Version: "v1",
				Command: "fixture-server", Executable: "/crude/fixture/server", Dir: "/crude/fixture",
				FileEntries: []insight.CodeToolFile{{Path: "files/server", Kind: "file", Size: 12}}}
			stub := &codeToolsStub{
				inventory: insight.CodeToolInventory{Tools: []insight.CodeTool{tool},
					Unmanaged: []insight.UnmanagedCodeTool{{Name: "personal", Command: "personal-server", Executable: "/user/bin/server", Source: "path"}}},
				preview: insight.CodeToolRemovalPreview{Token: "reviewed", Tools: []insight.CodeTool{tool}, Paths: []string{tool.Dir}, Bytes: 12},
			}
			cfg := setting.DefaultLSP()
			cfg.Languages["fixture"] = setting.LSPLanguage{Enabled: true, Command: tool.Executable, Extensions: []string{".fx"}, LanguageID: "fixture"}
			cfg.Languages["personal"] = setting.LSPLanguage{Enabled: true, Command: "personal-server", Extensions: []string{".ps"}, LanguageID: "personal"}
			m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
			m.SelectCategory(catLanguageServers)
			h := newEditorHarness(t, m, size.W, size.H)
			cmd := h.surface.SetCodeTools(stub)
			m.Update(cmd())
			h.surface.SetModel(m)
			h.host.MarkLayout()
			h.host.Layout()
			h.host.Focus(h.surface.lsp.filter.ID())
			for _, r := range "fixture" {
				h.press(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			h.press(tea.KeyPressMsg{Code: tea.KeyDown})
			h.press(tea.KeyPressMsg{Code: tea.KeyEnter})
			if h.surface.lsp.detail == nil || m.codeTools.detail != tool.ID {
				t.Fatal("keyboard did not open the exact managed tool")
			}
			h.host.MarkLayout()
			h.host.Layout()
			h.host.Focus(h.surface.lsp.tabs.ID())
			h.press(tea.KeyPressMsg{Code: tea.KeyRight})
			if h.surface.lsp.form.Field("configure/fixture") == nil {
				t.Fatal("launch tab did not contain the tool's configuration")
			}
			h.host.Focus(h.surface.lsp.form.ID())
			if !h.surface.lsp.form.FocusField("configure/fixture") {
				t.Fatal("configuration control is not reachable")
			}
			h.press(tea.KeyPressMsg{Code: tea.KeyEnter})
			if h.surface.lsp.draft == nil || h.surface.lsp.editing != "fixture" {
				t.Fatal("configuration did not open the server editor")
			}
			h.press(tea.KeyPressMsg{Code: tea.KeyEsc})
			if h.surface.lsp.draft != nil || h.surface.lsp.detail == nil {
				t.Fatal("back from configuration did not return to the tool")
			}
			if !h.surface.lsp.bar.ActionEnabled("settings.code-tools.remove") {
				t.Fatal("managed tool has no removal review")
			}
			h.host.Focus(h.surface.lsp.bar.ID())
			h.surface.lsp.bar.FocusFirst()
			result := h.host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if result.Cmd == nil {
				t.Fatal("removal did not request a preview")
			}
			m.Update(result.Cmd())
			h.surface.SetModel(m)
			if stub.previews != 1 || stub.removes != 0 || len(stub.ids) != 1 || stub.ids[0] != tool.ID || m.codeTools.preview == nil {
				t.Fatalf("wrong removal preview: ids=%v previews=%d removes=%d", stub.ids, stub.previews, stub.removes)
			}
			if h.surface.lsp.form.Field("code-tools-delete-0") == nil {
				t.Fatal("exact deletion review is not in the combined page")
			}
			h.surface.lsp.backTool()
			h.surface.lsp.backTool()
			h.surface.lsp.filter.SetValue("personal")
			h.surface.lsp.refreshRows()
			if len(h.surface.lsp.table.Rows()) != 1 {
				t.Fatalf("external tool was duplicated: %v", h.surface.lsp.table.Rows())
			}
			h.surface.lsp.openTool()
			if h.surface.lsp.bar.ActionEnabled("settings.code-tools.remove") || m.codeTools.detail != "" {
				t.Fatal("external tool was given a destructive action")
			}
		})
	}
}

func TestLanguageToolsInstalledFilterAndNarrowOwnership(t *testing.T) {
	cfg := setting.DefaultLSP()
	cfg.Languages["personal"] = setting.LSPLanguage{
		Enabled: true, Command: "personal-server", Extensions: []string{".ps"}, LanguageID: "personal",
	}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	h := newEditorHarness(t, m, 80, 24)
	stub := &codeToolsStub{inventory: insight.CodeToolInventory{
		Unmanaged: []insight.UnmanagedCodeTool{{Name: "personal", Command: "personal-server", Executable: "/user/bin/server", Source: "path"}},
	}}
	cmd := h.surface.SetCodeTools(stub)
	m.Update(cmd())
	h.surface.SetModel(m)
	h.host.MarkLayout()
	h.host.Layout()
	h.host.Focus(h.surface.lsp.installed.ID())
	h.press(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !h.surface.lsp.installed.Checked() || len(h.surface.lsp.table.Rows()) != 1 {
		t.Fatal("Installed filter did not select the observed installation")
	}
	painted := bufferPlain(paintAccountSurface(t, h.surface, 80, 24))
	for _, text := range []string{"Installed by", "Outside Crude"} {
		if !strings.Contains(painted, text) {
			t.Fatalf("narrow table hides %q:\n%s", text, painted)
		}
	}
}

func TestLanguageToolsModelReplacementCancelsOldReview(t *testing.T) {
	m, s, stub := codeToolsFixture(t)
	for index, row := range s.lsp.table.Rows() {
		if row.ID == "managed/fixture/v1-digest" {
			s.lsp.table.SelectIndex(index)
		}
	}
	s.lsp.openTool()
	applyCodeToolsCommand(t, m, s, "settings.code-tools.remove")
	prompt := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.remove"}).Cmd().(PromptMsg)
	replacement := New(theme.DefaultDark(), setting.App{}, nil)
	replacement.SelectCategory(catLanguageServers)
	s.SetModel(replacement)
	if s.PromptRelevant(prompt) || s.lsp.detail != nil || m.codeTools.preview != nil || stub.removes != 0 {
		t.Fatal("old tool review survived replacement of its Settings owner")
	}
}

func TestLanguageToolsDetailTabsMountedKeyboardJourney(t *testing.T) {
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 80, H: 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			tool := insight.CodeTool{
				ID: "fixture/v1-digest", Package: "fixture", Version: "v1",
				Executable:  "/managed/fixture/server",
				FileEntries: []insight.CodeToolFile{{Path: "manifest.json", Kind: "file"}},
			}
			cfg := setting.DefaultLSP()
			cfg.Languages["fixture"] = setting.LSPLanguage{
				Enabled: true, Command: tool.Executable, Extensions: []string{".fx"}, LanguageID: "fixture",
			}
			m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
			m.SelectCategory(catLanguageServers)
			h := newEditorHarness(t, m, size.W, size.H)
			stub := &codeToolsStub{inventory: insight.CodeToolInventory{
				Tools:   []insight.CodeTool{tool},
				History: []insight.CodeToolHistoryEvent{{ToolID: tool.ID, Package: tool.Package, Kind: "install", By: "user"}},
			}}
			m.Update(h.surface.SetCodeTools(stub)())
			h.surface.SetModel(m)
			h.surface.lsp.filter.SetValue("fixture")
			h.surface.lsp.refreshRows()
			h.surface.lsp.openTool()
			h.host.MarkLayout()
			h.host.Layout()

			tabsID := ui.ComponentID("settings/language-tools/detail-tabs")
			if !h.host.Focus(tabsID) {
				t.Fatal("detail tabs are not mounted")
			}
			plain := bufferPlain(paintAccountSurface(t, h.surface, size.W, size.H))
			for _, label := range []string{"Overview", "Launch", "Files", "History"} {
				if !strings.Contains(plain, label) {
					t.Fatalf("%s tab is not visible at %v:\n%s", label, size, plain)
				}
			}
			h.press(tea.KeyPressMsg{Code: tea.KeyRight})
			if h.surface.lsp.form.Field("configure/fixture") == nil {
				t.Fatal("Launch tab did not expose the language configuration")
			}
			h.press(tea.KeyPressMsg{Code: tea.KeyRight})
			if field := h.surface.lsp.form.Field("tool-files"); field == nil || !strings.Contains(field.FieldState().Value.String(), "manifest.json") {
				t.Fatal("Files tab did not expose the exact managed files")
			}
			h.press(tea.KeyPressMsg{Code: tea.KeyRight})
			if field := h.surface.lsp.form.Field("tool-history"); field == nil || !strings.Contains(field.FieldState().Value.String(), "user") {
				t.Fatal("History tab did not expose the tool's history")
			}
			rect, ok := h.host.ScreenRect(tabsID)
			if !ok {
				t.Fatal("detail tabs have no bounds")
			}
			clickX := -1
			for x := 0; x < rect.W; x++ {
				index, _ := h.surface.lsp.tabs.HitTest(x)
				if index == 2 {
					clickX = x
					break
				}
			}
			if clickX < 0 {
				t.Fatal("Files tab has no pointer target")
			}
			h.host.Handle(tea.MouseClickMsg{X: rect.X + clickX, Y: rect.Y, Button: tea.MouseLeft})
			h.host.Handle(tea.MouseReleaseMsg{X: rect.X + clickX, Y: rect.Y, Button: tea.MouseLeft})
			if h.surface.lsp.form.Field("tool-files") == nil {
				t.Fatal("pointer did not switch to the Files tab")
			}
		})
	}
}

func TestLanguageToolsProjectStatusDoesNotGuess(t *testing.T) {
	server := lspServer{id: "fixture", cfg: setting.LSPLanguage{Command: "fixture-server"}}
	first := insight.CodeTool{ID: "one", Executable: "/tools/one"}
	second := insight.CodeTool{ID: "two", Executable: "/tools/two"}
	row := languageToolRow{managed: &second, servers: []lspServer{server}}
	plan := insight.AssemblyPlan{State: insight.AssemblyReady, Languages: []insight.AssemblyLanguage{{
		ID: "fixture", Command: "fixture-server", Executable: first.Executable, Status: insight.ToolReady,
	}}}
	if status, included := row.projectState(plan); status != "Not used" || included {
		t.Fatalf("unused installed version was marked ready: %q %v", status, included)
	}
	plan.State = insight.AssemblyScanning
	if status, included := row.projectState(plan); status != "Checking" || included {
		t.Fatalf("an incomplete project produced a final state: %q %v", status, included)
	}
	plan.State = insight.AssemblyReady
	plan.Languages[0].Status, plan.Languages[0].Executable = insight.ToolMissing, ""
	if status, included := row.projectState(plan); status != "Not resolved" || !included {
		t.Fatalf("installed artifact was falsely marked absent: %q %v", status, included)
	}
}

func TestLanguageToolsProjectShowsEffectiveWorkspaceOverride(t *testing.T) {
	cfg := setting.DefaultLSP()
	cfg.Languages["fixture"] = setting.LSPLanguage{
		Enabled: true, Command: "default-server", Extensions: []string{".fx"}, LanguageID: "fixture",
	}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	s := NewSurface(theme.DefaultDark(), m)
	stub := &codeToolsStub{inventory: insight.CodeToolInventory{
		Unmanaged: []insight.UnmanagedCodeTool{{Name: "fixture", Command: "workspace-server", Executable: "/user/bin/workspace-server", Source: insight.ToolSourceSettings}},
		Project: insight.AssemblyPlan{State: insight.AssemblyReady, Languages: []insight.AssemblyLanguage{{
			ID: "fixture", Command: "workspace-server", Executable: "/user/bin/workspace-server",
			Source: insight.ToolSourceSettings, Status: insight.ToolReady,
		}}},
	}}
	m.Update(s.SetCodeTools(stub)())
	s.SetModel(m)
	rows := s.lsp.table.Rows()
	if len(rows) != 1 || rows[0].ID != "external//user/bin/workspace-server" ||
		len(rows[0].Cells) < 4 || rows[0].Cells[3].Text != "Ready" {
		t.Fatalf("application settings hid the project's workspace override: %+v", rows)
	}
	s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.filter-all"})
	found := false
	for _, row := range s.lsp.table.Rows() {
		if row.ID == "configured/default-server" {
			found = true
			if row.Cells[2].Text != "Not checked" || row.Cells[3].Text != "Not used" {
				t.Fatalf("unresolved application default was misrepresented: %+v", row.Cells)
			}
		}
	}
	if !found {
		t.Fatal("workspace override hid the application configuration")
	}
}

func TestLanguageToolsProjectFilterUsesAssemblyEvidence(t *testing.T) {
	cfg := setting.DefaultLSP()
	for id, command := range map[string]string{
		"personal": "personal-server",
		"missing":  "missing-server",
		"other":    "other-server",
	} {
		cfg.Languages[id] = setting.LSPLanguage{
			Enabled: true, Command: command, Extensions: []string{"." + id}, LanguageID: id,
		}
	}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	s := NewSurface(theme.DefaultDark(), m)
	stub := &codeToolsStub{inventory: insight.CodeToolInventory{
		Unmanaged: []insight.UnmanagedCodeTool{{Name: "personal", Command: "personal-server", Executable: "/user/bin/server", Source: insight.ToolSourcePath}},
		Project: insight.AssemblyPlan{State: insight.AssemblyReady, Generation: 4, Languages: []insight.AssemblyLanguage{
			{ID: "personal", Command: "personal-server", Executable: "/user/bin/server", Source: insight.ToolSourcePath, Status: insight.ToolReady},
			{ID: "missing", Command: "missing-server", Status: insight.ToolMissing},
		}},
	}}
	m.Update(s.SetCodeTools(stub)())
	s.SetModel(m)
	s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.filter-project"})
	rows := s.lsp.table.Rows()
	if len(rows) != 2 {
		t.Fatalf("project filter included unrelated tools: %+v", rows)
	}
	byID := make(map[string]ui.TableRow)
	for _, row := range rows {
		byID[row.ID] = row
	}
	for id, want := range map[string][2]string{
		"external//user/bin/server": {"Outside Crude", "Ready"},
		"configured/missing-server": {"Not installed", "Not installed"},
	} {
		row, ok := byID[id]
		if !ok || len(row.Cells) < 4 || row.Cells[2].Text != want[0] || row.Cells[3].Text != want[1] {
			t.Fatalf("project status for %s = %+v, want %v", id, row.Cells, want)
		}
	}
	for index, row := range s.lsp.table.Rows() {
		if row.ID == "configured/missing-server" {
			s.lsp.table.SelectIndex(index)
			break
		}
	}
	s.lsp.openTool()
	detail := s.lsp.form.Field("tool-overview").FieldState().Value.String()
	if !strings.Contains(detail, "Not installed") || strings.Contains(detail, "has not checked") {
		t.Fatalf("tool detail contradicts the project table: %q", detail)
	}
	action := s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.setup"})
	if action.Cmd == nil {
		t.Fatal("missing tool did not offer setup")
	}
	setup, ok := action.Cmd().(OpenProjectToolsMsg)
	if !ok || !s.ProjectToolsRequestRelevant(setup) {
		t.Fatal("missing tool did not open a current native setup request")
	}
	if setup.Selection != (insight.ProjectToolSetupRequest{Explicit: true, LanguageID: "missing", AssemblyGeneration: 4}) {
		t.Fatalf("setup did not select the exact project tool: %+v", setup.Selection)
	}
	stale := setup
	stale.Selection.AssemblyGeneration++
	if s.ProjectToolsRequestRelevant(stale) {
		t.Fatal("a changed project generation was accepted")
	}
	s.lsp.backTool()
	if s.ProjectToolsRequestRelevant(setup) {
		t.Fatal("setup request from the old detail survived navigation")
	}
}

func TestLanguageToolsSingleToolSelectionRejectsAmbiguousPackages(t *testing.T) {
	row := languageToolRow{servers: []lspServer{
		{id: "first", cfg: setting.LSPLanguage{Command: "shared"}},
		{id: "second", cfg: setting.LSPLanguage{Command: "shared"}},
	}}
	plan := insight.AssemblyPlan{State: insight.AssemblyReady, Generation: 5, Languages: []insight.AssemblyLanguage{
		{ID: "first", Command: "shared", Package: "first-package", Status: insight.ToolMissing},
		{ID: "second", Command: "shared", Package: "second-package", Status: insight.ToolMissing},
	}}
	if _, ok := row.setupTarget(plan); ok {
		t.Fatal("the same command from different packages was guessed")
	}
	plan.Languages[1].Package = "first-package"
	if selected, ok := row.setupTarget(plan); !ok || selected.LanguageID != "first" || selected.AssemblyGeneration != 5 {
		t.Fatalf("a shared package was not selected: %+v %v", selected, ok)
	}
	plan.Limited = true
	if _, ok := row.setupTarget(plan); ok {
		t.Fatal("an incomplete project was used for a single-tool review")
	}
}

func TestLanguageToolsUnavailableServerShowsCauseNotInstallAdvice(t *testing.T) {
	cfg := setting.DefaultLSP()
	cfg.Languages["fixture"] = setting.LSPLanguage{
		Enabled: true, Command: "fixture-server", Extensions: []string{".fixture"}, LanguageID: "fixture",
	}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	s := NewSurface(theme.DefaultDark(), m)
	reason := "The server is installed as a script. Set its interpreter as the command in Language Tools settings. Use the script path as the first argument"
	stub := &codeToolsStub{inventory: insight.CodeToolInventory{
		Project: insight.AssemblyPlan{State: insight.AssemblyReady, Generation: 1, Languages: []insight.AssemblyLanguage{{
			ID: "fixture", Command: "fixture-server", Status: insight.ToolUnavailable, Reason: reason,
		}}},
	}}
	m.Update(s.SetCodeTools(stub)())
	s.SetModel(m)
	for index, row := range s.lsp.table.Rows() {
		if row.ID != "configured/fixture-server" {
			continue
		}
		if row.Cells[len(row.Cells)-1].Text != "Cannot start" {
			t.Fatalf("launch failure mislabeled: %+v", row.Cells)
		}
		s.lsp.table.SelectIndex(index)
		s.lsp.openTool()
		detail := s.lsp.form.Field("tool-overview").FieldState().Value.String()
		if !strings.Contains(detail, reason) || strings.Contains(detail, "Not installed") {
			t.Fatalf("launch cause missing or contradicted: %q", detail)
		}
		if _, ok := s.lsp.detail.setupTarget(stub.inventory.Project); ok {
			t.Fatal("an installed script offered server reinstallation")
		}
		return
	}
	t.Fatal("server row is missing")
}

func TestLanguageToolsRefreshIsVisibleOnNarrowPage(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	m.SelectCategory(catLanguageServers)
	h := newEditorHarness(t, m, 80, 24)
	stub := &codeToolsStub{}
	m.Update(h.surface.SetCodeTools(stub)())
	h.surface.SetModel(m)
	h.host.MarkLayout()
	h.host.Layout()
	id := ui.ComponentID("settings/language-tools/more")
	bar, ok := h.host.Component(id).(*ui.ActionBar)
	if !ok {
		t.Fatal("refresh actions are not mounted")
	}
	rect, _ := h.host.ScreenRect(id)
	button, ok := bar.ButtonBounds("settings.code-tools.refresh")
	if !ok || button.Empty() {
		t.Fatal("Refresh is not visible")
	}
	stub.err = errors.New("cannot read fixture")
	result := h.host.Handle(tea.MouseClickMsg{X: rect.X + button.X + 1, Y: rect.Y + button.Y, Button: tea.MouseLeft})
	if result.Cmd == nil {
		t.Fatal("Refresh did not start an inventory read")
	}
	m.Update(result.Cmd())
	h.surface.SetModel(m)
	if stub.reads != 2 || !strings.Contains(m.codeTools.notice, "cannot read fixture") {
		t.Fatal("Refresh did not report the new read failure")
	}
}

// The server limit is a link that ends the last action row. Alone on the
// status row it floated above the actions with nothing beside it, so the
// more actions wrap below the primary ones before the link leaves the row.
func TestLanguageToolsServerLimitEndsTheActionRow(t *testing.T) {
	// Page widths 92, 87 and 47: one action row, wrapped more actions, and a
	// page too narrow for the more actions and the link together.
	for _, size := range []struct{ w, rows int }{{96, 1}, {91, 2}, {51, 0}} {
		m := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
		m.SelectCategory(catLanguageServers)
		h := newEditorHarness(t, m, size.w, 30)
		lsp := h.surface.lsp
		page := lsp.Bounds()
		limit, bar, more := lsp.capacity.Bounds(), lsp.bar.Bounds(), lsp.more.Bounds()
		if limit.Empty() || limit.X+limit.W != page.W {
			t.Fatalf("width %d: server limit %+v must end at the right edge of %+v", size.w, limit, page)
		}
		if size.rows == 0 {
			if limit.Y != lsp.status.Y || lsp.status.Y != bar.Y-1 || lsp.status.W >= limit.X {
				t.Fatalf("width %d: server limit %+v must end the status row %+v", size.w, limit, lsp.status)
			}
			continue
		}
		if limit.Y != page.H-1 || more.Y != limit.Y || more.X+more.W+2 > limit.X {
			t.Fatalf("width %d: server limit %+v must end the more actions %+v on the last row", size.w, limit, more)
		}
		if rows := more.Y - bar.Y + 1; rows != size.rows {
			t.Fatalf("width %d: %d action rows, want %d", size.w, rows, size.rows)
		}
		if lsp.status.W != page.W || lsp.status.Y != bar.Y-1 {
			t.Fatalf("width %d: status row %+v, want the full row above the actions", size.w, lsp.status)
		}
	}
}

func TestLanguageToolsRemovingCustomConfigurationReturnsToList(t *testing.T) {
	cfg := setting.DefaultLSP()
	cfg.Languages["custom-fixture"] = setting.LSPLanguage{
		Enabled: true, Command: "custom-server", Extensions: []string{".fixture"}, LanguageID: "fixture",
	}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	h := newEditorHarness(t, m, 80, 24)
	h.surface.lsp.filter.SetValue("custom-server")
	h.surface.lsp.refreshRows()
	h.surface.lsp.openTool()
	h.host.MarkLayout()
	h.host.Layout()
	h.host.Focus(h.surface.lsp.tabs.ID())
	h.press(tea.KeyPressMsg{Code: tea.KeyRight})
	h.host.Focus(h.surface.lsp.form.ID())
	if !h.surface.lsp.form.FocusField("configure/custom-fixture") {
		t.Fatal("custom configuration is not reachable")
	}
	h.press(tea.KeyPressMsg{Code: tea.KeyEnter})
	if h.surface.lsp.draft == nil {
		t.Fatal("custom configuration editor did not open")
	}
	result := h.surface.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.remove"})
	if !result.Handled || h.surface.lsp.draft != nil || h.surface.lsp.detail != nil {
		t.Fatal("removing a custom configuration left an empty detail open")
	}
	if _, ok := m.lspLanguages["custom-fixture"]; ok {
		t.Fatal("custom configuration was not removed from the draft")
	}
}

// The scope segments share the search row like the other collection
// toolbars, form one keyboard stop and never open a tool with an arrow key.
func TestLanguageToolsScopeIsOneToolbarStop(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
	m.SelectCategory(catLanguageServers)
	h := newEditorHarness(t, m, 140, 40)
	lsp := h.surface.lsp
	plain := bufferPlain(paintAccountSurface(t, h.surface, 140, 40))
	toolbar := ""
	for line := range strings.SplitSeq(plain, "\n") {
		if strings.Contains(line, "Search tools") {
			toolbar = line
		}
	}
	for _, label := range []string{"This project", "Installed", "All"} {
		if !strings.Contains(toolbar, label) {
			t.Fatalf("%s is not on the search row:\n%s", label, plain)
		}
	}
	// The rule is the table's top edge: the captions follow it directly,
	// on the row where Accounts and Agents start their tables.
	if lsp.table.Bounds().Y != lsp.rule.Bounds().Y+1 || lsp.table.Bounds().Y != 2 {
		t.Fatalf("table at %d, want the row below the rule at %d", lsp.table.Bounds().Y, lsp.rule.Bounds().Y)
	}

	focused := func(want ui.ComponentID, step string) {
		t.Helper()
		if got := h.host.Focused(); got != want {
			t.Fatalf("%s: focus %q, want %q", step, got, want)
		}
	}
	h.host.Focus(lsp.filter.ID())
	h.press(tea.KeyPressMsg{Code: tea.KeyTab})
	focused(lsp.all.ID(), "Tab from search enters the chosen scope")
	h.press(tea.KeyPressMsg{Code: tea.KeyLeft})
	focused(lsp.installed.ID(), "Left")
	if !lsp.installed.Checked() || lsp.all.Checked() {
		t.Fatal("Left did not choose the previous scope")
	}
	h.press(tea.KeyPressMsg{Code: tea.KeyRight})
	h.press(tea.KeyPressMsg{Code: tea.KeyRight})
	if !lsp.all.Checked() || lsp.detail != nil {
		t.Fatal("Right past the last scope must hold, not open a tool")
	}
	h.press(tea.KeyPressMsg{Code: tea.KeyTab})
	focused(lsp.table.ID(), "Tab from the scope")
	h.press(tea.KeyPressMsg{Code: tea.KeyRight})
	if lsp.detail != nil {
		t.Fatal("Right in the table opened a tool")
	}
	h.press(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	focused(lsp.all.ID(), "Shift+Tab from the table")
	h.press(tea.KeyPressMsg{Code: tea.KeyUp})
	focused(lsp.filter.ID(), "Up from the scope")
	h.press(tea.KeyPressMsg{Code: tea.KeyDown})
	h.press(tea.KeyPressMsg{Code: tea.KeyEnter})
	if lsp.detail == nil {
		t.Fatal("Enter in the table did not open the selected tool")
	}
}

// The language-tools table shows each tool's live server state, and the
// tool page offers the action that fits it: Restart and Stop for a running
// or failed server, Start for a stopped one. The request names the exact
// instances; the shell's LSP owner performs it.
func TestLanguageToolsShowServerStateAndControlExactInstances(t *testing.T) {
	cfg := setting.DefaultLSP()
	cfg.Languages["fixture"] = setting.LSPLanguage{Enabled: true, Command: "fixture-server", Extensions: []string{".fx"}, LanguageID: "fixture"}
	m := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	m.SelectCategory(catLanguageServers)
	s := NewSurface(theme.DefaultDark(), m)
	m.Update(s.SetCodeTools(&codeToolsStub{})())
	push := func(servers ...statuscenter.LSPServerHealth) {
		m.Update(LanguageServerHealthMsg{Target: m, Servers: servers})
		s.SetModel(m)
	}
	cell := func() string {
		for _, row := range s.lsp.table.Rows() {
			if row.Cells[0].Text == "fixture-server" || strings.Contains(row.ID, "fixture") {
				return row.Cells[len(row.Cells)-1].Text
			}
		}
		return "missing row"
	}
	selectFixture := func() {
		for index, row := range s.lsp.table.Rows() {
			if strings.Contains(row.ID, "fixture") {
				s.lsp.table.SelectIndex(index)
			}
		}
	}
	buttons := func() string {
		return strings.Join(s.lsp.bar.ButtonLabelsForTest(), ",")
	}
	failed := statuscenter.LSPServerHealth{ID: "fx-1", Name: "fixture-server", Command: "fixture-server", Error: "fixture-server stopped unexpectedly."}
	push(failed)
	if got := cell(); got != "Failed" {
		t.Fatalf("failed server state = %q", got)
	}
	selectFixture()
	s.lsp.openTool()
	if got := buttons(); !strings.Contains(got, "Restart,Stop") {
		t.Fatalf("failed tool buttons = %q", got)
	}
	result := s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.server.restart"})
	if result.Cmd == nil {
		t.Fatal("Restart produced no request")
	}
	if msg, ok := result.Cmd().(LanguageServerControlMsg); !ok || msg.Action != "restart" || len(msg.IDs) != 1 || msg.IDs[0] != "fx-1" || msg.All {
		t.Fatalf("restart request = %#v", result.Cmd())
	}
	push(statuscenter.LSPServerHealth{ID: "fx-1", Name: "fixture-server", Command: "fixture-server", Status: "Stopped"})
	if got := buttons(); !strings.HasPrefix(got, "Start") || strings.Contains(got, "Stop") {
		t.Fatalf("stopped tool buttons = %q", got)
	}
	push(statuscenter.LSPServerHealth{ID: "fx-1", Name: "fixture-server", Command: "/opt/bin/fixture-server", Connected: true})
	if msg, ok := s.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.server.stop"}).Cmd().(LanguageServerControlMsg); !ok || msg.Action != "stop" || msg.IDs[0] != "fx-1" {
		t.Fatalf("stop request = %#v", msg)
	}
	// The server's folder reads as a path of this system, not as a URI. On
	// Windows the URI form was /C:/Users/... with forward slashes.
	root := t.TempDir()
	push(statuscenter.LSPServerHealth{ID: "fx-1", Name: "fixture-server", Command: "fixture-server", Connected: true, RootURI: fileuri.FromPath(root)})
	s.lsp.showDetail()
	overview := s.lsp.form.Field("tool-overview").FieldState().Value.String()
	if !strings.Contains(overview, "Server: Running · "+root) || strings.Contains(overview, "file:") {
		t.Fatalf("server folder is not a native path %q:\n%s", root, overview)
	}
	// One server for each project root: the row says how many run, as the
	// Problems footer counts them, instead of hiding the second process.
	nested := filepath.Join(root, "nested")
	push(statuscenter.LSPServerHealth{ID: "fx-1", Name: "fixture-server", Command: "fixture-server", Connected: true, RootURI: fileuri.FromPath(root)},
		statuscenter.LSPServerHealth{ID: "fx-2", Name: "fixture-server", Command: "fixture-server", Connected: true, RootURI: fileuri.FromPath(nested)})
	if got := cell(); got != "2 running" {
		t.Fatalf("two running servers read %q, want \"2 running\"", got)
	}
	s.lsp.showDetail()
	overview = s.lsp.form.Field("tool-overview").FieldState().Value.String()
	if !strings.Contains(overview, "Server: Running · "+root) || !strings.Contains(overview, "Server: Running · "+nested) {
		t.Fatalf("tool page does not list both servers:\n%s", overview)
	}
	push(statuscenter.LSPServerHealth{ID: "fx-1", Command: "fixture-server", Connected: true},
		statuscenter.LSPServerHealth{ID: "fx-2", Command: "fixture-server", Starting: true})
	if got := cell(); got != "1 running · Starting" {
		t.Fatalf("pending start hides or inflates the running count: %q", got)
	}
}

func TestLanguageToolActionsStageOnlyTheExactConfiguration(t *testing.T) {
	m, s, _ := codeToolsFixture(t)
	c := s.lsp
	m.lspLanguages = map[string]setting.LSPLanguage{
		"fixture-one": {Enabled: true, Command: "one-lsp", Extensions: []string{".fixtureone"}},
		"fixture-two": {Enabled: true, Command: "two-lsp", Extensions: []string{".fixturetwo"}},
	}
	c.setScope(c.all)
	var one, two string
	for _, row := range c.table.Rows() {
		switch c.rows[row.ID].command {
		case "one-lsp":
			one = row.ID
		case "two-lsp":
			two = row.ID
		}
	}
	if one == "" || two == "" {
		t.Fatal("fixture rows missing")
	}
	for i, row := range c.table.Rows() {
		if row.ID == two {
			c.table.SelectIndex(i)
			break
		}
	}
	apply := func(ui.EventResult) {}
	choose := func(id, label string) {
		t.Helper()
		menu := s.LanguageToolActions(LanguageToolActionsMsg{Target: m, ToolID: id}, apply)
		if menu == nil {
			t.Fatal("menu missing for ", id)
		}
		for _, section := range menu.Sections {
			for _, action := range section.Items {
				if action.Label == label && !action.Disabled {
					action.Action()
					return
				}
			}
		}
		t.Fatalf("menu did not offer %s", label)
	}
	choose(one, "Disable configuration")
	selected, _ := c.table.Selected()
	if selected.ID != two || m.lspLanguages["fixture-one"].Enabled || !m.lspLanguages["fixture-two"].Enabled {
		t.Fatal("menu acted on the selected row instead of its origin")
	}
	choose(one, "Enable configuration")
	choose(one, "Edit configuration")
	if c.editing != "fixture-one" {
		t.Fatal("Edit did not go directly to the chosen configuration")
	}
	c.back()
	choose(one, "Remove configuration")
	if _, present := m.lspLanguages["fixture-one"]; present || m.lspLanguages["fixture-two"].Command != "two-lsp" {
		t.Fatal("remove draft affected the wrong configuration")
	}
	result := c.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.capacity"})
	if !result.Handled || result.Cmd == nil {
		t.Fatal("Server limit did not request navigation")
	}
	if msg, ok := result.Cmd().(NavigateMsg); !ok || msg.Target != m || msg.Page != "code-intelligence" {
		t.Fatal("Server limit requested the wrong Settings page")
	}
}
