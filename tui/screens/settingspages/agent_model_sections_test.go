package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/cell"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestSettingsWindowBackAlignsWithContent(t *testing.T) {
	for _, detail := range []bool{false, true} {
		s := NewSurface(theme.DefaultDark(), New(theme.DefaultDark(), agentBindingFixture(), nil))
		s.SetWindowNavigation(true, true)
		want := "General"
		if detail {
			openAgent(s, "role/memory")
			want = "← Agents"
		} else {
			s.model.SelectPage("general")
			s.syncModel()
		}
		buf := paintAccountSurface(t, s, 110, 30)
		row := settingsRow(buf, 0, buf.Width())
		if s.backButton.Bounds().Empty() == detail {
			t.Fatalf("unexpected Back target for %q: %v", row, s.backButton.Bounds())
		}
		if strings.TrimSpace(settingsRow(buf, 1, buf.Width())) != "" || strings.TrimSpace(settingsRow(buf, 2, buf.Width())) == "" {
			t.Fatalf("expected one empty row below %q:\n%s", row, bufferPlain(buf))
		}
		if detail && (strings.Contains(bufferPlain(buf), "Learning and ranking") || !strings.Contains(s.FieldHint(s.agents.tabs.ID()), "Learning and ranking")) {
			t.Fatal("memory guidance belongs to the shell hint")
		}
		if !strings.HasPrefix(row[s.contentRect.X:], want) || strings.Contains(row, "→") || buf.Get(s.contentRect.X, 0).Attr.Has(cell.AttrUnderline) {
			t.Fatalf("want plain %q at column %d: %q", want, s.contentRect.X, row)
		}
	}
}

func TestMemoryModelSectionControls(t *testing.T) {
	for _, width := range []int{110, 38} {
		th := theme.DefaultDark()
		s := NewSurface(th, New(th, agentBindingFixture(), nil))
		h := ui.NewHost(th, s)
		s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
		h.Resize(width, 24)
		openAgent(s, "role/memory")
		form := s.agents.form
		h.Focus(form.ID())
		paint := func() string {
			h.MarkLayout()
			h.Layout()
			buf := newTestBuffer(width, 24)
			h.Paint(buf)
			return bufferPlain(buf)
		}
		paint()
		if !form.FocusField("advanced") {
			t.Fatalf("Advanced is not interactive:\n%s", paint())
		}
		frame := paint()
		if !accordionClosed(frame, "Advanced") || strings.Contains(frame, "Memory ranking") || strings.Contains(frame, "Rank memories") {
			t.Fatal(frame)
		}
		r, ok := h.ScreenRect(form.ID())
		if !ok {
			t.Fatal("missing model form")
		}
		y := r.Y + form.Field("advanced").Bounds().Y
		if !strings.HasPrefix(strings.Split(frame, "\n")[y][r.X:], "Advanced ─") {
			t.Fatalf("heading is not on the form edge:\n%s", frame)
		}
		controlX := func() int {
			for line := range strings.SplitSeq(frame, "\n") {
				if strings.Contains(line, "Thinking") {
					return strings.Index(line, "Default")
				}
			}
			return -1
		}
		before := controlX()
		h.Handle(tea.MouseClickMsg{X: r.X + r.W - 3, Y: y, Button: tea.MouseLeft})
		frame = paint()
		if width == 110 && (before < 0 || before != controlX()) {
			t.Fatalf("expansion moved Thinking from %d to %d:\n%s", before, controlX(), frame)
		}
		if !accordionOpen(frame, "Advanced") || !strings.Contains(frame, "Rank memories") || form.Field(fieldCtxWindow) == nil {
			t.Fatal(frame)
		}
		for _, id := range []string{"ranking", "capabilities", "context-management", "sampling"} {
			if f := form.Field(id); f == nil || f.FieldState().Type != ui.FieldSeparator {
				t.Fatalf("%s must be a plain separator", id)
			}
		}
		if form.Field("ranking").Bounds().Y != form.Field("advanced").Bounds().Y+2 {
			t.Fatalf("unexpected gap before the first topic:\n%s", frame)
		}
		for _, k := range []rune{tea.KeyRight, tea.KeyLeft, tea.KeyLeft, tea.KeySpace, tea.KeyEnter} {
			h.Handle(tea.KeyPressMsg{Code: k})
			frame = paint()
			if (form.Field(fieldRankerAccount) != nil) != (k == tea.KeyRight || k == tea.KeySpace) {
				t.Fatalf("key %d:\n%s", k, frame)
			}
		}
	}
}

func TestModelSectionsKeepEditsAndExposeErrors(t *testing.T) {
	s := NewSurface(theme.DefaultDark(), New(theme.DefaultDark(), agentBindingFixture(), nil))
	openAgent(s, "role/default")
	c := s.agents
	paint := func() string { return bufferPlain(paintAccountSurface(t, s, 100, 45)) }
	frame := paint()
	if !accordionClosed(frame, "Advanced") {
		t.Fatal(frame)
	}
	for _, title := range []string{"Model limits and attachments", "Context compaction", "Response sampling"} {
		if strings.Contains(frame, title) {
			t.Fatal(frame)
		}
	}
	if strings.Contains(frame, "Temperature") || strings.Contains(frame, "Context window") || strings.Contains(frame, "Compact at") {
		t.Fatal(frame)
	}
	c.form.ToggleSection("advanced")
	if c.form.Field(fieldCtxWindow) == nil || c.form.Field(fieldTemperature) == nil || c.form.Field(fieldContextCompaction) == nil {
		t.Fatal(paint())
	}
	c.draft.SetValue(fieldCtxWindow, ui.StringValue("256000"))
	c.draft.SetValue(fieldTemperature, ui.StringValue("9"))
	c.form.ToggleSection("advanced")
	frame = paint()
	if !strings.Contains(frame, "Temperature: ") || !accordionClosed(frame, "Advanced") || strings.Contains(frame, "256000") {
		t.Fatal(frame)
	}
	c.setPage("instructions")
	c.setPage("model")
	if c.form.Field(fieldCtxWindow) != nil || c.form.Field(fieldTemperature) != nil {
		t.Fatal("switching tabs changed the open sections")
	}
	c.form.ToggleSection("advanced")
	if got := c.form.Field(fieldCtxWindow).FieldState().Value.String(); got != "256000" {
		t.Fatalf("folding lost context window: %q", got)
	}
	if got := c.form.Field(fieldTemperature).FieldState().Value.String(); got != "9" {
		t.Fatalf("folding lost invalid input: %q", got)
	}
}

func TestRankingSwitchErrorRevealsHiddenConnection(t *testing.T) {
	cfg := setting.App{Accounts: map[string]provider.Account{"chosen": {ID: "chosen", ProviderID: "openai", Label: "Decision service"}}}
	m := New(theme.DefaultDark(), cfg, nil)
	s := NewSurface(theme.DefaultDark(), m)
	openAgent(s, "role/memory")
	c := s.agents
	if c.form.Field(fieldRankerAccount) != nil {
		t.Fatal("ranking details started visible")
	}
	c.draft.SetValue("ranker-enabled", ui.StringValue("on"))
	c.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed", Payload: "ranker-enabled"})
	if !c.form.Field("advanced").FieldState().Expanded || c.form.Field(fieldRankerAccount) == nil {
		t.Fatal("failed ranking switch left the missing connection hidden")
	}
	if !c.draft.Field(fieldRankerAccount).HasErrors() {
		t.Fatal("missing ranking connection has no field error")
	}
}

func TestAgentFindFindsCollapsedAdvancedSetting(t *testing.T) {
	cfg := agentBindingFixture()
	m := New(theme.DefaultDark(), cfg, nil)
	s := NewSurface(theme.DefaultDark(), m)
	openAgent(s, "role/crafter")
	c := s.agents
	if c.form.Field(fieldCtxWindow) != nil {
		t.Fatal("context window started visible")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.find"})
	if s.finder == nil {
		t.Fatal("Find did not open")
	}
	for _, r := range "context window" {
		s.finder.query.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: r, Text: string(r)}))
	}
	selected, ok := s.finder.list.Selected()
	if !ok || selected.ID != fieldCtxWindow {
		t.Fatalf("Find did not match the collapsed setting: selected=%+v items=%+v", selected, s.finder.list.Items())
	}
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.find.jump"})
	if !result.Handled || s.finder != nil {
		t.Fatalf("Find jump did not close Find: %+v", result)
	}
	if !c.form.Field("advanced").FieldState().Expanded || c.form.Field(fieldCtxWindow) == nil {
		t.Fatal("Find jump did not open the advanced section that owns the field")
	}
	if result.Action == nil || result.Action.ID != "ui.focus" || result.Action.Payload != c.form.ID() {
		t.Fatalf("Find jump did not focus the form: %+v", result.Action)
	}
}

// accordionLine returns the header row of a form section: its title starts
// at the form's edge and its chevron ends the row.
func accordionLine(frame, title string) string {
	for line := range strings.SplitSeq(frame, "\n") {
		if strings.Contains(line, title+" ─") {
			return line
		}
	}
	return ""
}

func accordionClosed(frame, title string) bool {
	return strings.Contains(accordionLine(frame, title), "▾")
}

func accordionOpen(frame, title string) bool {
	return strings.Contains(accordionLine(frame, title), "▴")
}
