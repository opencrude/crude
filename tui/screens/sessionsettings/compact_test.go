package sessionsettings

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestPhoneModelPickerComparesPricesBeforeDetails(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
			"default": {Provider: "chatgpt", AccountID: "one", Model: "gpt-6.3-astra"},
		}}}
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		s := New(th, st, st, nil)
		s.ConfigureAccounts(map[string]provider.Account{"one": {ID: "one", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"]}})
		req := s.OpenModelPicker("default")().(FetchModelsMsg)
		s.ApplyModelsForAccount("chatgpt", "one", req.Generation, []setting.ModelEntry{
			{ID: "gpt-6.3-astra", InputPrice: 8e-6, OutputPrice: 40e-6, ContextWindow: 1000000, MaxOutput: 128000, Modalities: []string{"image", "pdf", "audio"}, SupportsTools: true},
			{ID: "small-model-with-a-long-name", InputPrice: 0.125e-6, OutputPrice: 0.50e-6, ContextWindow: 32000, Modalities: []string{"image"}},
			{ID: "unknown-price", SupportsTools: true},
			{ID: "large"}, {ID: "another"}, {ID: "last"},
		})
		host := ui.NewHost(th, s)
		host.SetCoarsePointer(true)
		for _, w := range []int{32, 42, 60} {
			host.Resize(w, 15)
			buf := surface.NewCellBuffer(w, 15)
			host.Paint(buf)
			header := rowContaining(buf, "In/1M")
			a, b := rowContaining(buf, "gpt-6.3-astra"), rowContaining(buf, "small")
			if !strings.Contains(header, "Out/1M") || !strings.Contains(a, "$8") || !strings.Contains(a, "$40") ||
				!strings.Contains(b, "$0.125") || !strings.Contains(b, "$0.50") ||
				strings.Contains(rowContaining(buf, "unknown-price"), "$") {
				t.Fatalf("width %d: missing or inaccurate price:\n%s", w, bufferString(buf))
			}
			if colOf(a, "$8")+2 != colOf(b, "$0.125")+6 || colOf(a, "$40")+3 != colOf(b, "$0.50")+5 {
				t.Fatalf("width %d: prices do not align:\n%s", w, bufferString(buf))
			}
			audio, image := "Aud", "Img"
			if nerd {
				audio, image = "\uf001", "\uf03e"
			}
			second := rowContaining(buf, audio)
			if !strings.Contains(second, "1M ctx") || w >= 42 && !strings.Contains(second, "128K out") {
				t.Fatalf("width %d: lost media or limits:\n%s", w, bufferString(buf))
			}
			if other := rowContaining(buf, "32K ctx"); colOf(second, image) < 0 || colOf(second, image) != colOf(other, image) {
				t.Fatalf("width %d: image column moved:\n%s", w, bufferString(buf))
			}
			if bar := s.scrollbar.Bounds(); bar.Empty() || buf.Get(bar.X-1, bar.Y).Char > ' ' || buf.Get(bar.X-1, bar.Y+1).Char > ' ' {
				t.Fatal("the model must keep its scrollbar gap on both lines")
			}
		}
		host.Resize(32, 3)
		buf := surface.NewCellBuffer(32, 3)
		host.Paint(buf)
		if row := rowContaining(buf, "gpt-6.3-astra"); !strings.Contains(row, "$8") || !strings.Contains(row, "$40") {
			t.Fatalf("single-line fallback lost cost:\n%s", bufferString(buf))
		}
		if row := rowContaining(buf, "small"); !strings.Contains(row, "$0.125/$0.50 per 1M") {
			t.Fatalf("a long name clipped the price pair:\n%s", bufferString(buf))
		}
	}
}

func TestPhoneModelPickerCachedRatesPreservePartialPrices(t *testing.T) {
	st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "chatgpt", AccountID: "one", Model: "unpriced"},
	}}}
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	s := New(th, st, st, nil)
	s.ConfigureAccounts(map[string]provider.Account{"one": {ID: "one", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"]}})
	req := s.OpenModelPicker("default")().(FetchModelsMsg)
	s.ApplyModelsForAccount("chatgpt", "one", req.Generation, []setting.ModelEntry{
		{ID: "unpriced"},
		{ID: "studio/large-preview", Name: "Studio Catalog Preview", InputPrice: 1.125e-6, OutputPrice: 20e-6, CacheReadPrice: 0.000125e-6, Modalities: []string{"pdf"}},
		{ID: "cache-only", CacheReadPrice: 0.005e-6},
	})
	host := ui.NewHost(th, s)
	host.SetCoarsePointer(true)
	host.Resize(32, 16)
	buf := surface.NewCellBuffer(32, 16)
	host.Paint(buf)
	text := bufferString(buf)
	for _, want := range []string{"In/1M", "Out/1M", "Cache/1M", "Studio Catalog Preview", "studio/large-preview", "$1.125", "$20", "$0.000125", "$0.005", "PDF"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	rows := strings.Split(text, "\n")
	for i, row := range rows {
		if strings.Contains(row, "unpriced") && strings.Contains(rows[i+1], "$") {
			t.Fatalf("model with no known prices shows a price:\n%s", text)
		}
		if strings.Contains(row, "$0.005") && (strings.Count(row, "$") != 1 || strings.Index(row, "$0.005")+len("$0.005") != strings.Index(rowContaining(buf, "$0.000125"), "$0.000125")+len("$0.000125")) {
			t.Fatalf("partial prices claimed a second rate or shifted the cache column:\n%s", text)
		}
	}
}

func TestPhoneSessionSettingsJourney(t *testing.T) {
	st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "chatgpt", AccountID: "private-account-id", Model: "gpt-6.3-astra"},
	}}}
	th := theme.DefaultDark()
	s := New(th, st, st, nil)
	s.ConfigureAccounts(map[string]provider.Account{"private-account-id": {
		ID: "private-account-id", ProviderID: "chatgpt", Label: "Personal", Connection: provider.DefaultTemplates()["chatgpt"],
	}})
	h := ui.NewHost(th, s)
	h.SetCoarsePointer(true)
	paint := func(w, rows int, want ...string) {
		t.Helper()
		h.Resize(w, rows)
		b := surface.NewCellBuffer(w, rows)
		h.Paint(b)
		text := bufferString(b)
		for _, label := range want {
			if !strings.Contains(text, label) || strings.Contains(text, "private-account-id") {
				t.Fatalf("want %q at %dx%d:\n%s", label, w, rows, text)
			}
		}
	}
	tap := func(x, y int) ui.EventResult {
		t.Helper()
		res := h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		h.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		return res
	}
	field := func(id string) ui.Rect {
		t.Helper()
		f := s.form.Field(id)
		if f == nil {
			t.Fatalf("missing field %s", id)
		}
		r := f.Bounds()
		r.Y += s.form.Bounds().Y
		return r
	}
	paint(38, 17, "Main Agent", "Personal", "gpt-6.3-astra", "Save as workspace", "Cancel", "Reset")
	if field("default").H < 2 {
		t.Fatal("the model must fit under the role")
	}
	tap(3, field("default").Y+1)
	paint(38, 17, "Account", "Personal", "Model", "gpt-6.3-astra", "Apply", "Back", "Reset")
	if s.page != rolePage {
		t.Fatal("tapping the model did not open its role")
	}
	tap(5, field(fieldModel).Y+1)
	if s.page != modelPage {
		t.Fatal("tapping the second line did not open the model picker")
	}
	s.ApplyModelsForAccount("chatgpt", "private-account-id", s.fetchGeneration[sessionModelKey("chatgpt", "private-account-id")], []setting.ModelEntry{
		{ID: "new-model", InputPrice: 2e-6, OutputPrice: 10e-6, Modalities: []string{"image", "audio"}}, {ID: "other"},
	})
	h.MarkLayout()
	paint(38, 10, "new-model", "$10", "Back", "Search models")
	lr := s.modelList.Bounds()
	if fieldHeight := s.modelList.Scroll().Viewport(); fieldHeight != lr.H/2 {
		t.Fatalf("expected two-line touch targets; list=%+v viewport=%d", lr, fieldHeight)
	}
	tap(4, lr.Y+1)
	paint(38, 15, "new-model", "Personal", "Apply")
	s.form.FocusField(fieldContextRetention)
	h.Focus(FormID)
	h.Handle(tea.PasteMsg{Content: "4000"})
	paint(38, 10, "Keep word for word", "4000", "Apply")
	paint(96, 15, "Keep word for word", "4000", "Inherit from workspace")
	paint(38, 13, "Keep word for word", "4000", "Apply")
	tap(3, s.actions.Bounds().Y+s.actions.PreferredHeight()-1)
	paint(38, 14, "new-model", "Save", "Cancel")
	save := tap(3, s.actions.Bounds().Y+s.actions.PreferredHeight()-1)
	if save.Cmd == nil {
		t.Fatal("Save did not issue a request")
	}
	msg := save.Cmd().(SaveMsg)
	pin := msg.Settings.SessionOverrides["default"]
	if pin.Model != "new-model" || pin.ContextRetentionTokens == nil || *pin.ContextRetentionTokens != 4000 {
		t.Fatalf("lost changes after resizing: %+v", pin)
	}
}

func TestPhoneSessionPreferencesScrollAndValidate(t *testing.T) {
	st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Model: "main-model"}, "researcher": {Model: "other-model"},
	}}}
	th := theme.DefaultDark()
	s := New(th, st, st, nil)
	h := ui.NewHost(th, s)
	h.SetCoarsePointer(true)
	h.Resize(32, 12)
	paint := func() string {
		b := surface.NewCellBuffer(32, 12)
		h.Paint(b)
		return bufferString(b)
	}
	tap := func(x, y int) ui.EventResult {
		res := h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		h.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		return res
	}
	reveal := func(id string) int {
		t.Helper()
		for range 24 {
			paint()
			view := s.form.Bounds()
			field := s.form.Field(id).Bounds()
			if field.Y >= 0 && field.Y+field.H <= view.H {
				return view.Y + field.Y
			}
			button := tea.MouseWheelDown
			if field.Y < 0 {
				button = tea.MouseWheelUp
			}
			h.Handle(tea.MouseWheelMsg{X: 4, Y: view.Y, Button: button})
		}
		t.Fatalf("cannot reach %s:\n%s", id, paint())
		return 0
	}
	tap(3, reveal(fieldMainAgent)+1)
	if !strings.Contains(paint(), "Search agents") {
		t.Fatal("no agent picker")
	}
	tap(3, s.modelList.Bounds().Y+3)
	if s.effective.SessionMainAgent != "researcher" {
		t.Fatalf("wrong default agent: %q", s.effective.SessionMainAgent)
	}
	tap(4, reveal(fieldMultiAgent)+1)
	if !s.effective.Agents.Enabled {
		t.Fatal("switch did not respond to a tap")
	}
	tap(3, reveal(fieldMaxSubAgents)+1)
	h.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	h.Handle(tea.PasteMsg{Content: "9999"})
	paint()
	save := tap(3, s.actions.Bounds().Y+s.actions.PreferredHeight()-1)
	if save.Cmd != nil || !strings.Contains(paint(), "Enter 1 to") || !h.FocusAcceptsText() {
		t.Fatalf("invalid value not available to correct:\n%s", paint())
	}
}

// A phone page starts with its content: no title, no Back or Cancel, a search
// bar above the choices and the saved choice marked. A role that follows the
// workspace says nothing about it, and one that this session changed does.
func TestPhonePagesLeaveTitleAndBackToTheAppBar(t *testing.T) {
	st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Model: "main-model"}, "researcher": {Model: "other-model"}, "crafter": {Model: "third-model"},
	}}}
	th := theme.DefaultDark()
	th.Shapes = theme.ShapeCells
	s := New(th, st, st, map[string]setting.Category{"researcher": {Model: "other-model"}})
	deck := ui.NewPanelDeck("deck", ui.NewTokenSet(th))
	deck.Open(ui.PanelEntry{ID: "settings", Title: "Session Settings", Content: s, PhonePage: true})
	deck.SetPhone(true)
	h := ui.NewHost(th, deck)
	h.SetCoarsePointer(true)
	const rows = 56 // the first page fits without a scrollbar
	h.Resize(45, rows)
	paint := func() string {
		h.MarkLayout()
		b := surface.NewCellBuffer(45, rows)
		h.Paint(b)
		return bufferString(b)
	}
	tap := func(id string) {
		t.Helper()
		r := s.form.Field(id).Bounds()
		h.Handle(tea.MouseClickMsg{X: 3, Y: s.form.Bounds().Y + r.Y + 1, Button: tea.MouseLeft})
		h.Handle(tea.MouseReleaseMsg{X: 3, Y: s.form.Bounds().Y + r.Y + 1, Button: tea.MouseLeft})
	}
	text := paint()
	if strings.Contains(text, "Cancel") || strings.Contains(text, "Session Settings") || strings.Contains(text, "inherited") || strings.Count(text, "Changed in this session") != 1 {
		t.Fatalf("the first page repeats the app bar or its sources:\n%s", text)
	}
	if lines := strings.Split(text, "\n"); strings.TrimSpace(lines[0]) != "" || !strings.HasPrefix(lines[1], " \U0010F129Main Agent") || strings.TrimSpace(lines[rows-1]) != "" || strings.TrimSpace(lines[rows-2]) == "" {
		t.Fatalf("want one blank row above the content and one below the commands:\n%s", text)
	}

	tap("researcher")
	if text := paint(); s.PhoneTitle() != "Researcher" || strings.Contains(text, "Back") || !strings.Contains(text, "Apply") {
		t.Fatalf("page %q:\n%s", s.PhoneTitle(), text)
	}
	h.Focus(FormID)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	paint()
	tap(fieldMainAgent)
	text = paint()
	filter, list := s.modelFilter.Bounds(), s.modelList.Bounds()
	if s.PhoneTitle() != "Default agent" || filter.H != ui.PhoneTargetRows || list.Y != filter.Y+filter.H+1 || !s.actions.Bounds().Empty() {
		t.Fatalf("page %q filter %+v list %+v:\n%s", s.PhoneTitle(), filter, list, text)
	}
	if row := rowOf(text, "Main Agent"); !strings.Contains(row, ui.CheckIcon.ForFont(s.tokens.NerdFont())) {
		t.Fatalf("the saved choice has no mark: %q", row)
	}
}

func rowOf(text, want string) string {
	for row := range strings.SplitSeq(text, "\n") {
		if strings.Contains(row, want) {
			return row
		}
	}
	return ""
}
