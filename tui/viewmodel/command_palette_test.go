package viewmodel

import (
	"slices"
	"strings"
	"testing"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/uitest"
)

func testTheme() *theme.Theme {
	return theme.DefaultDark()
}

func TestNewCommandPaletteModelShowsAllCommandsByDefault(t *testing.T) {
	reg := ui.DefaultRegistry()
	entries := paletteEntriesFromRegistry(reg)
	m := newCommandPaletteModel(testTheme(), nil, reg)
	if len(m.filtered) != len(entries) {
		t.Errorf("expected %d filtered items, got %d", len(entries), len(m.filtered))
	}
}

func TestCommandPaletteFilterReducesItems(t *testing.T) {
	reg := ui.DefaultRegistry()
	m := newCommandPaletteModel(testTheme(), nil, reg)
	allCount := len(m.filtered)
	m.setFilter("sett")
	m.applyFilter()
	if len(m.filtered) == 0 {
		t.Fatal("expected some filtered results")
	}
	if len(m.filtered) >= allCount {
		t.Errorf("filter should reduce items: %d >= %d", len(m.filtered), allCount)
	}
}

func TestCommandPalettePrefersTypedCase(t *testing.T) {
	m := newCommandPaletteModel(testTheme(), nil, ui.DefaultRegistry())
	m.items = []cmdEntry{{Label: "AGENT"}, {Label: "Agent"}, {Label: "agent"}}
	for query, want := range map[string]string{"agent": "agent", "Agent": "Agent", "^Ag.nt$": "Agent"} {
		m.setFilter(query)
		m.applyFilter()
		if len(m.filtered) != 3 || m.filtered[0].Label != want {
			t.Fatalf("query %q: got %v", query, m.filtered)
		}
	}
}

func TestCommandPaletteFuzzyMatch(t *testing.T) {
	reg := ui.DefaultRegistry()
	m := newCommandPaletteModel(testTheme(), nil, reg)
	m.setFilter("atf")
	m.applyFilter()
	if len(m.filtered) == 0 {
		t.Fatal("fuzzy filter 'atf' should match 'Attach File'")
	}
	found := false
	for _, item := range m.filtered {
		if item.ID == "file.attach" {
			found = true
			break
		}
	}
	if !found {
		t.Error("fuzzy filter 'atf' should match 'file.attach'")
	}
}

func TestCommandPaletteEmptyFilterShowsAll(t *testing.T) {
	reg := ui.DefaultRegistry()
	entries := paletteEntriesFromRegistry(reg)
	m := newCommandPaletteModel(testTheme(), nil, reg)
	m.setFilter("")
	m.applyFilter()
	if len(m.filtered) != len(entries) {
		t.Errorf("empty filter should show all %d items, got %d", len(entries), len(m.filtered))
	}
}

func TestPaintGoldenCellBufferContract(t *testing.T) {
	th := testTheme()
	th.Tree.Config.UseNerdFont = new(true)
	m := newCommandPaletteModel(th, nil, ui.DefaultRegistry())
	// The default context: no editor tab, so no Editor group.
	m.showIn(true, func(id string) bool { return !slices.Contains(paletteEditorCommands, id) })
	cw := ui.BuildCommandPaletteFrame(th, ui.CommandPaletteSpec{
		Items:    m.listItems(),
		Selected: 0,
		Width:    60,
		Height:   14,
	})
	host := cw.Host()
	host.Resize(60, 14)
	host.Layout()
	buf := surface.NewCellBuffer(60, 14)
	host.Paint(buf)

	if nonEmpty := countNonEmptyCells(buf); nonEmpty == 0 {
		t.Fatal("command palette paint produced no non-empty cells")
	}
	painted := bufferPlain(buf)
	for _, label := range []string{"Search commands", "New Chat"} {
		if !strings.Contains(painted, label) {
			t.Fatalf("missing palette label %q:\n%s", label, painted)
		}
	}
	if !bufferHasNonDefaultFG(buf) {
		t.Fatal("command palette paint missing themed foreground")
	}

	// Byte-identical regression. Deterministic: fixed registry items, no
	// time-dependent content in the palette frame.
	uitest.CheckGolden(t, "command_palette_dark_60x14", buf)
}

func countNonEmptyCells(buf *surface.CellBuffer) int {
	n := 0
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Char != 0 && c.Width != 0 {
				n++
			}
		}
	}
	return n
}

func bufferHasNonDefaultFG(buf *surface.CellBuffer) bool {
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			if fg := buf.Get(x, y).FG; !fg.IsDefault() {
				return true
			}
		}
	}
	return false
}

func bufferPlain(buf *surface.CellBuffer) string {
	var rows []string
	for y := 0; y < buf.Height(); y++ {
		var b strings.Builder
		for x := 0; x < buf.Width(); x++ {
			ch := buf.Get(x, y).Char
			if ch == 0 {
				ch = ' '
			}
			b.WriteRune(ch)
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(rows, "\n")
}

// ── Frame-based tests ─────────────────────────────────────────────────────

func TestBuildCommandPaletteFrame_ListHasAllItems(t *testing.T) {
	m := newCommandPaletteModel(testTheme(), nil, ui.DefaultRegistry())
	cw := ui.BuildCommandPaletteFrame(testTheme(), ui.CommandPaletteSpec{
		Items: m.listItems(),
		Width: 60, Height: 14,
	})
	list := ui.CommandPaletteList(cw)
	if list == nil {
		t.Fatal("expected list component in frame")
	}
	if len(list.Items()) == 0 {
		t.Error("expected non-empty list items")
	}
}

func TestBuildCommandPaletteFrame_SearchFieldPresent(t *testing.T) {
	cw := ui.BuildCommandPaletteFrame(testTheme(), ui.CommandPaletteSpec{
		Items: []ui.ListItem{{ID: "x", Label: "X"}},
		Width: 60, Height: 14,
	})
	search := ui.CommandPaletteSearch(cw)
	if search == nil {
		t.Fatal("expected search field in frame")
	}
}

func TestCommandPaletteFrame_WidthConsistent(t *testing.T) {
	cw := ui.BuildCommandPaletteFrame(testTheme(), ui.CommandPaletteSpec{
		Items: []ui.ListItem{{ID: "x", Label: "X"}},
		Width: 50, Height: 14,
	})
	w, _ := cw.Measure(80, 24)
	if w > 80 {
		t.Errorf("frame width %d exceeds available 80", w)
	}
}

func TestCommandPaletteListItemsHasHeaders(t *testing.T) {
	m := newCommandPaletteModel(testTheme(), nil, ui.DefaultRegistry())
	items := m.listItems()
	hasHeader := false
	hasSeparator := false
	for _, it := range items {
		if it.Header {
			hasHeader = true
		}
		if it.Separator {
			hasSeparator = true
		}
	}
	if !hasHeader {
		t.Error("expected category headers in list items")
	}
	// Separators appear between groups
	if !hasSeparator {
		t.Error("expected separators between groups")
	}
}

func TestCommandPaletteListItemsFilterReduces(t *testing.T) {
	m := newCommandPaletteModel(testTheme(), nil, ui.DefaultRegistry())
	m.setFilter("sett")
	m.applyFilter()
	items := m.listItems()
	if len(items) == 0 {
		t.Fatal("expected filtered list items")
	}
	// All selectable items should have "Settings" or related label
	found := false
	for _, it := range items {
		if !it.Selectable() {
			continue
		}
		if strings.Contains(it.Label, "Settings") || strings.Contains(it.Label, "settings") {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected 'Settings' in filtered list items")
	}
}

func TestCommandPaletteViewWidthDoesNotExceed(t *testing.T) {
	// Verify the frame's measured width doesn't exceed constraints
	cw := ui.BuildCommandPaletteFrame(testTheme(), ui.CommandPaletteSpec{
		Items: []ui.ListItem{{ID: "x", Label: "X"}},
		Width: 50, Height: 6,
	})
	w, h := cw.Measure(80, 24)
	if w > 80 {
		t.Errorf("width %d exceeds 80", w)
	}
	if h > 24 {
		t.Errorf("height %d exceeds 24", h)
	}
	_ = rendering.VisibleWidth("") // keep import
}

// TestPaletteEntriesSkipDisplayOnly verifies the dead "hint fragment"
// entries that exist only for the status bar (Close, Next, Navigate,
// etc.) are NOT shown in the palette.
func TestPaletteEntriesSkipDisplayOnly(t *testing.T) {
	reg := ui.DefaultRegistry()
	entries := paletteEntriesFromRegistry(reg)

	// No display-only status-bar fragment may appear in the palette.
	hidden := []string{
		"editor.close", "focus.tab.next", "focus.tab.previous",
		"panel.previous", "panel.next", "panel.close",
		"tabbar.previous", "tabbar.next", "tabbar.select", "tabbar.unfocus",
		"list.open", "list.navigate", "list.preview.navigate", "list.open.mouse",
		"overlay.close", "search.regex.toggle",
		"launcher.filter", "launcher.filter.clear",
		"input.history", "input.cancel",
	}
	byID := make(map[string]bool, len(entries))
	for _, e := range entries {
		byID[e.ID] = true
	}
	for _, id := range hidden {
		if byID[id] {
			t.Errorf("palette includes display-only entry %q", id)
		}
	}
}

// TestPaletteSelfReferenceHidden asserts the "Command Palette" entry
// that opens the palette is excluded, because selecting it from the palette
// is meaningless and visually noisy.
func TestPaletteSelfReferenceHidden(t *testing.T) {
	reg := ui.DefaultRegistry()
	entries := paletteEntriesFromRegistry(reg)
	for _, e := range entries {
		if e.ID == "palette.open" {
			t.Fatal("palette.open must not appear in its own menu")
		}
	}
}

// Unrelated commands must not collide, but a shared semantic operation keeps
// its established glyph instead of introducing a one-off icon dialect.
func TestDistinctIconsPerCommand(t *testing.T) {
	reg := ui.DefaultRegistry()
	entries := paletteEntriesFromRegistry(reg)
	seen := make(map[string]string, len(entries))
	sameOperation := map[string]map[string]bool{}
	for _, e := range entries {
		// Only consider non-empty icons; blank " " placeholders are fine to repeat.
		if e.Icon == "" || e.Icon == " " {
			continue
		}
		if prev, ok := seen[e.Icon]; ok {
			family := sameOperation[e.Icon]
			if !family[prev] || !family[e.ID] {
				t.Errorf("icon %q reused by unrelated %q and %q", e.Icon, prev, e.ID)
			}
		}
		seen[e.Icon] = e.ID
	}
}

// TestDisplayOnlyPreservedForFeedback ensures DisplayOnly entries
// still appear in the registry so HintFor / HintLabelFor work
// unchanged for the status bar.
func TestDisplayOnlyPreservedForFeedback(t *testing.T) {
	reg := ui.DefaultRegistry()
	required := []string{
		"editor.close", "focus.tab.next", "focus.tab.previous",
		"panel.previous", "panel.next", "panel.close",
		"tabbar.previous", "tabbar.next", "tabbar.select", "tabbar.unfocus",
		"list.open", "list.navigate", "list.preview.navigate", "list.open.mouse",
		"overlay.close", "search.regex.toggle",
		"launcher.filter", "launcher.filter.clear",
	}
	for _, id := range required {
		a := reg.Get(ui.ActionID(id))
		if a == nil {
			t.Errorf("registry missing display-only entry %q (status bar will break)", id)
			continue
		}
		if !a.DisplayOnly {
			t.Errorf("entry %q should be DisplayOnly=true", id)
		}
		if reg.HintFor(ui.ActionID(id)) == "" {
			t.Errorf("display-only entry %q has no HintKey for status bar", id)
		}
	}
}

// TestExecutePaletteCommandRoutesCycleTheme confirms pressing Enter on
// the Toggle Theme command advances the active theme preset.
func TestExecutePaletteCommandRoutesCycleTheme(t *testing.T) {
	app := newFullTestApp(t)
	startPreset := theme.PresetName(app.Theme)

	runAppCommand(t, app, app.executePaletteCommand("app.toggleTheme"))

	// If we were on the last preset, the cycle should wrap to the
	// first. Otherwise we should be on the next preset.
	presets := theme.AllPresetNames
	expected := presets[0]
	for i, n := range presets {
		if n == startPreset {
			expected = presets[(i+1)%len(presets)]
			break
		}
	}
	got := theme.PresetName(app.Theme)
	if got != expected {
		t.Errorf("after ToggleTheme: got preset %q, want %q", got, expected)
	}
}

// TestPaletteExcludesSendAndNewLineHints verifies the two chat-input
// hint fragments ("Send", "New line") are DisplayOnly and therefore
// absent from the palette. Before the fix they appeared as inert dead
// entries: selecting them did nothing because executePaletteCommand
// has no case for them (they fire through dispatchChatKey, not the
// palette).
func TestPaletteExcludesSendAndNewLineHints(t *testing.T) {
	reg := ui.DefaultRegistry()
	entries := paletteEntriesFromRegistry(reg)
	byID := make(map[string]bool, len(entries))
	for _, e := range entries {
		byID[e.ID] = true
	}
	for _, id := range []string{"input.submit", "input.newline"} {
		if byID[id] {
			t.Errorf("chat-input hint %q must be DisplayOnly and hidden from palette", id)
		}
	}
	// The registry still owns them so HintLabelFor can render the
	// status-bar "Enter send" / "Alt+Enter new line" hints.
	for _, id := range []string{"input.submit", "input.newline"} {
		a := reg.Get(ui.ActionID(id))
		if a == nil || !a.DisplayOnly {
			t.Errorf("registry entry %q must exist and be DisplayOnly", id)
		}
		if reg.HintFor(ui.ActionID(id)) == "" {
			t.Errorf("DisplayOnly entry %q must keep a HintKey for the status bar", id)
		}
	}
}

// The palette lists only commands that work from anywhere; surface-bound
// actions keep their keys and menus but never crowd the palette.
func TestPaletteListsGlobalCommandsOnly(t *testing.T) {
	entries := paletteEntriesFromRegistry(ui.DefaultRegistry())
	byID := make(map[string]cmdEntry, len(entries))
	for _, e := range entries {
		byID[e.ID] = e
	}
	want := []string{
		"agent.newIncognito",
		"agent.newSession",
		"agent.newWith",
		"agent.options",
		"agent.restore",
		"agents.previous",
		"ai.ask",
		"ai.suggest",
		"app.copyLastAssistant",
		"app.quit",
		"app.reportBug",
		"app.toggleTheme",
		"board.browse",
		"capabilities.pick",
		"capabilities.pick.mcp",
		"chat.compact",
		"chat.full",
		"diagnostics.report",
		"edit.actions",
		"edit.blame",
		"edit.find",
		"edit.format",
		"edit.formatProject",
		"edit.gotoLine",
		"edit.replace",
		"editor.privateRecovery",
		"file.attach",
		"file.close",
		"file.encoding",
		"file.language",
		"file.new",
		"file.newBuffer",
		"file.revealInTree",
		"file.save",
		"git.conflicts",
		"git.history",
		"git.lfs.install",
		"git.lfs.pull",
		"git.review",
		"history.open",
		"history.snapshot",
		"lsp.codeActions",
		"lsp.definition",
		"lsp.implementation",
		"lsp.inlayHide",
		"lsp.inlayRefresh",
		"lsp.inlayShow",
		"lsp.outline",
		"lsp.problems",
		"lsp.references",
		"lsp.restart",
		"lsp.typeDefinition",
		"markdown.preview",
		"markdown.source",
		"markdown.split",
		"memory.browse",
		"notifications.test",
		"pane.open-file",
		"performance.open",
		"plan.addComment",
		"plan.evidence",
		"plan.implement",
		"plan.nextComment",
		"plan.previousComment",
		"plan.review",
		"plan.send",
		"prompt.history",
		"remote.add",
		"remote.connect",
		"remote.health",
		"remote.pair",
		"remote.switch",
		"search.file.open",
		"search.project.open",
		"search.project.replace",
		"settings.accounts",
		"settings.languageServers",
		"settings.mcp",
		"settings.open",
		"settings.proxy",
		"settings.skills",
		"settings.workspace",
		"status.overview",
		"terminal.menu",
		"terminal.new",
		"terminal.picker",
		"terminal.toggle",
		"update.check",
		"update.restart",
		"view.activity.git",
		"view.activity.workspaces",
		"view.details",
		"view.jobs",
		"view.toggle.sidebar",
		"voice.choose",
		"voice.dictate",
		"voice.read",
		"voice.settings",
		"voice.stop",
		"voice.talk",
		"workspace.cost",
		"workspace.storage",
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Label == "" {
			t.Errorf("palette command %q has no label", entry.ID)
		}
		got = append(got, entry.ID)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("global command inventory changed:\n got %q\nwant %q", got, want)
	}
	for _, id := range []string{
		"edit.undo", "edit.moveLineUp", "lsp.hover", "tabs.next", "view.focus.sidebar",
		"view.activity.skills", "view.activity.mcp",
		"pane.split-right", "pane.move-left", "workspace.panel.tab", "help.show", "safety.yolo.toggle", "system.undo",
	} {
		if _, ok := byID[id]; ok {
			t.Errorf("palette lists surface-bound or removed command %q", id)
		}
	}
}

func TestInlayViewActionsAreActuallyDiscoverableInThePalette(t *testing.T) {
	palette := newCommandPaletteModel(testTheme(), nil, ui.DefaultRegistry())
	for _, expected := range []struct{ label, id string }{
		{"Show Inlay Hints", "lsp.inlayShow"},
		{"Hide Inlay Hints", "lsp.inlayHide"},
		{"Refresh Inlay Hints", "lsp.inlayRefresh"},
	} {
		palette.setFilter(expected.label)
		palette.applyFilter()
		if len(palette.filtered) != 1 || palette.filtered[0].ID != expected.id {
			t.Fatalf("literal view action %q is not a selectable palette row: %+v", expected.label, palette.filtered)
		}
	}
}

func TestPaletteGroupsFollowCategoryOrder(t *testing.T) {
	order := map[string]int{}
	for i, category := range paletteCategories {
		order[category] = i
	}
	prev := -1
	for _, e := range paletteEntriesFromRegistry(ui.DefaultRegistry()) {
		ord, ok := order[e.Category]
		if !ok {
			t.Fatalf("entry %q has unknown category %q", e.ID, e.Category)
		}
		if ord < prev {
			t.Fatalf("category %q appeared out of order", e.Category)
		}
		prev = ord
	}
}

func TestPaletteRowsShowLiveShortcuts(t *testing.T) {
	reg := overrideHintKey(t, "search.project.open", "Ctrl+Alt+F2")
	m := newCommandPaletteModel(testTheme(), nil, reg)
	want := ui.FormatShortcut(reg.HintFor("search.project.open"))
	for _, item := range m.listItems() {
		if item.ID == "search.project.open" {
			if item.Detail != want {
				t.Fatalf("Find in Files shortcut = %q, want %q", item.Detail, want)
			}
			return
		}
	}
	t.Fatal("Find in Files missing from palette rows")
}

// A query ranks label matches ahead of loose ones, ignores descriptions and
// drops group headers so the obvious command is the first selectable row.
func TestPaletteFilterRanksLabelMatches(t *testing.T) {
	m := newCommandPaletteModel(testTheme(), nil, ui.DefaultRegistry())
	for _, test := range []struct{ query, first string }{
		{"git h", "git.history"},
		{"settings", "settings.open"},
		{"new term", "terminal.new"},
		{"fif", "search.project.open"},
		{"quit", "app.quit"},
	} {
		m.setFilter(test.query)
		m.applyFilter()
		items := m.listItems()
		if len(items) == 0 || items[0].Header || items[0].ID != test.first {
			got := ""
			if len(items) > 0 {
				got = items[0].ID
			}
			t.Fatalf("query %q: first row %q, want %q", test.query, got, test.first)
		}
	}
	m.setFilter("retention") // only in a removed command's description
	m.applyFilter()
	if len(m.filtered) != 0 {
		t.Fatalf("descriptions must not match: %+v", m.filtered)
	}
}

// setFilter replaces the filter query (tests and programmatic open).
func (m *commandPaletteModel) setFilter(s string) {
	if m.filterEd == nil {
		m.filterEd = ui.NewTextEdit()
	}
	m.filterEd.SetValue(s)
}

// The palette shows one Nerd Font icon per meaning, or labels only.
func TestPaletteIconsUseOneCompleteSetPerFontMode(t *testing.T) {
	shared := map[string][]string{
		ui.HistoryIcon.Nerd: {"agent.restore", "agents.previous", "prompt.history", "history.open"},
		ui.BranchIcon.Nerd:  {"edit.blame", "view.activity.git"},
		ui.SkillsIcon.Nerd:  {"capabilities.pick", "settings.skills"},
		ui.PersonIcon.Nerd:  {"agent.newWith", "settings.accounts"},
		ui.MCPIcon.Nerd:     {"capabilities.pick.mcp", "settings.mcp"},
	}
	entries := paletteEntriesFromRegistry(ui.DefaultRegistry())
	for _, nerd := range []bool{false, true} {
		m := newCommandPaletteModel(testTheme(), nil, ui.DefaultRegistry())
		m.showIn(nerd, nil)
		if len(m.items) != len(entries) {
			t.Fatalf("nerd=%t: showing all commands kept %d of %d", nerd, len(m.items), len(entries))
		}
		seen := map[string]string{}
		for _, e := range m.items {
			if !nerd {
				if e.Icon != "" {
					t.Fatalf("unexpected icon on %s", e.ID)
				}
				continue
			}
			runes := []rune(e.Icon)
			if len(runes) != 1 {
				t.Fatalf("nerd=%t: %q has icon %q, want one character", nerd, e.ID, e.Icon)
			}
			r := runes[0]
			if (r < 0xe000 || r > 0xf8ff) && (r < 0xf0000 || r > 0xf1fff) {
				t.Errorf("%q uses %U, not a Nerd Font glyph", e.ID, r)
			}

			if other, ok := seen[e.Icon]; ok {
				group := shared[e.Icon]
				if !slices.Contains(group, other) || !slices.Contains(group, e.ID) {
					t.Errorf("nerd=%t: %q and %q share icon %q", nerd, other, e.ID, e.Icon)
				}
			}
			seen[e.Icon] = e.ID
		}
	}
}

// Commands keep a deliberate order within each group: the two ways to make
// a file stay distinct, and the unnamed buffer comes first.
func TestPaletteKeepsDeliberateOrderAndDistinctFileCommands(t *testing.T) {
	entries := paletteEntriesFromRegistry(ui.DefaultRegistry())
	index := map[string]int{}
	labels := map[string]string{}
	for i, e := range entries {
		index[e.ID], labels[e.ID] = i, e.Label
		if !slices.Contains(paletteOrder, e.ID) {
			t.Errorf("%q has no place in paletteOrder", e.ID)
		}
	}
	if labels["file.newBuffer"] != "New File" || labels["file.new"] == "New File" || labels["file.new"] == "" {
		t.Fatalf("file commands are %q and %q", labels["file.newBuffer"], labels["file.new"])
	}
	for _, pair := range [][2]string{{"search.file.open", "file.newBuffer"}, {"file.newBuffer", "file.new"}, {"agent.newSession", "plan.review"}, {"settings.open", "app.quit"}} {
		if index[pair[0]] > index[pair[1]] {
			t.Errorf("%q comes after %q", pair[0], pair[1])
		}
	}
}

// The palette lists only commands that can act: without an editor there is
// nothing to change the language or encoding of, and without a proposed plan
// there is nothing to review. Opening a file brings its commands back.
func TestPaletteHidesCommandsThatCannotAct(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.width, app.height = 120, 40
	shown := func() map[string]bool {
		t.Helper()
		app.overlayHost.Close(ui.OverlayCommandPalette)
		app.toggleCommandPalette()
		if app.palette.model == nil {
			t.Fatal("the palette did not open")
		}
		out := map[string]bool{}
		for _, e := range app.palette.model.items {
			if (e.Icon != "") != app.rootHost.Tokens().NerdFont() {
				t.Fatalf("%q ignored the font mode", e.ID)
			}
			out[e.ID] = true
		}
		return out
	}
	ids := shown()
	for _, id := range []string{"plan.review", "plan.send", "plan.implement", "plan.evidence", "file.language", "file.encoding",
		"markdown.preview", "lsp.inlayShow", "lsp.inlayHide", "update.restart",
		// Without a selected agent there is no prompt to attach to or write.
		"file.attach", "app.copyLastAssistant", "capabilities.pick",
		// Editor commands need an editor in the active tab.
		"file.save", "edit.find", "edit.gotoLine",
		// Nothing to restore, and this window does not use a remote core.
		"agent.restore", "remote.switch"} {
		if ids[id] {
			t.Errorf("the palette offers %q, which cannot act here", id)
		}
	}
	for _, id := range []string{"agent.newSession", "agent.newWith", "file.newBuffer", "search.file.open", "settings.open", "app.quit", "remote.connect"} {
		if !ids[id] {
			t.Errorf("the palette lost %q", id)
		}
	}
	openEditorTabs(t, app, "notes.txt")
	ids = shown()
	if !ids["file.language"] || !ids["file.close"] {
		t.Fatal("an open file did not bring back its commands")
	}
	for _, id := range []string{"file.save", "edit.find", "edit.replace", "edit.gotoLine", "edit.actions"} {
		if !ids[id] {
			t.Errorf("the active editor does not offer %q", id)
		}
	}
	// The language server is not connected and this is not a plan document.
	for _, id := range []string{"lsp.definition", "lsp.references", "plan.addComment"} {
		if ids[id] {
			t.Errorf("the palette offers %q, which cannot act here", id)
		}
	}
	items := app.palette.model.listItems()
	if len(items) < 2 || !items[0].Header || items[0].Label != "Editor" || items[1].ID != "file.save" {
		t.Fatalf("the active editor's commands do not come first: %+v", items[:min(3, len(items))])
	}
}

// Commands run from the palette come first next time, under Recently used,
// and are not repeated in their own group. A query ranks equal matches by
// the same recent order.
func TestPaletteShowsRecentlyUsedCommandsFirst(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.width, app.height = 120, 40
	run := func(id string) {
		t.Helper()
		app.overlayHost.Close(ui.OverlayCommandPalette)
		app.toggleCommandPalette()
		app.palette.model.callback(id)
	}
	run("settings.open")
	run("view.toggle.sidebar")
	app.overlayHost.Close(ui.OverlayCommandPalette)
	app.toggleCommandPalette()
	items := app.palette.model.listItems()
	if len(items) < 3 || !items[0].Header || items[0].Label != "Recently used" || items[1].ID != "view.toggle.sidebar" || items[2].ID != "settings.open" {
		t.Fatalf("recent commands = %+v", items[:min(4, len(items))])
	}
	seen := map[string]int{}
	for _, item := range items {
		if !item.Header && !item.Separator {
			seen[item.ID]++
		}
	}
	if seen["settings.open"] != 1 {
		t.Fatalf("a recent command is listed %d times", seen["settings.open"])
	}
	app.palette.model.setFilter("settings")
	app.palette.model.applyFilter()
	if first := app.palette.model.listItems()[0]; first.ID != "settings.open" {
		t.Fatalf("the recent exact match is not first: %q", first.ID)
	}
}
