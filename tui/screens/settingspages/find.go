package settingspages

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/tui/ui"
)

// CategoriesMsg returns to the shared navigator without closing the page.
type CategoriesMsg struct{ Target *Model }

// pageFinder borrows the page body. It does not replace the retained editors,
// change a value, or index user input. Even a secret field is found by label.
type pageFinder struct {
	query   *ui.FilterField
	list    *ui.List
	scroll  *ui.ScrollbarControl
	form    *ui.Form
	back    *headerLink
	visible func() []*ui.FieldState
}

func (s *WorkspaceSettingsSurface) activeForm() *ui.Form {
	switch {
	case s.formPageOpen():
		return s.form
	case s.agentsOpen() && s.agents.draft != nil:
		return s.agents.form
	case s.lspServersOpen() && s.lsp.inDetail():
		return s.lsp.form
	case s.capabilitiesOpen() && (s.capCatalog.edit != "" || s.capCatalog.detail && !s.capCatalog.detailCollection()):
		return s.capCatalog.form
	}
	return nil
}

func (s *WorkspaceSettingsSurface) beginFind() ui.EventResult {
	form := s.activeForm()
	if form == nil || s.Busy() {
		return ui.EventResult{Handled: true}
	}
	f := &pageFinder{form: form, back: newHeaderLink(ui.NewID(s.ID(), "find-back"), "Back", "settings.find.back"), query: ui.NewFilterField(ui.NewID(s.ID(), "find-query"), s.tokens), list: ui.NewList(ui.NewID(s.ID(), "find-results"), s.tokens)}
	if s.agentsOpen() && s.agents.draft != nil && s.agents.page == "model" {
		// Find searches collapsed Advanced sections too; jumping opens the
		// section that owns the chosen setting.
		f.visible = func() []*ui.FieldState { return s.agents.modelPageFields(true) }
	}
	f.query.SetPlaceholder("Find a setting")
	f.query.SetPrompt(ui.SearchGlyphEnd(s.tokens))
	f.query.SetPromptPlacement(ui.PromptEnd)
	f.query.SetSubmitAction("settings.find.jump")
	f.query.OnChanged(f.search)
	f.list.SetActivateAction("settings.find.jump")
	f.list.SetActivateOnClick(true)
	f.list.SetDefaultRowBackground(pageSurface)
	f.scroll = ui.NewScrollbarControl(ui.NewID(s.ID(), "find-scroll"), f.list.Scroll(), s.tokens)
	f.scroll.SetSurfaceBackground(pageSurface)
	f.back.SetTokens(s.tokens)
	f.search("")
	s.finder = f
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: f.query.ID()}, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
}

func (f *pageFinder) search(query string) {
	words := strings.Fields(strings.ToLower(query))
	items := make([]ui.ListItem, 0)
	section, shown := "", ""
	states := f.form.FieldStates()
	if f.visible != nil {
		states = f.visible()
	}
	for _, field := range states {
		if field.Type == ui.FieldSeparator {
			section = field.Label
			continue
		}
		if !field.CanFocus() || field.Label == "" || field.Target == actionAgentAdvanced {
			// Disclosure rows are section structure, not settings: searching
			// for a field inside their description must reach that field.
			continue
		}
		haystack := strings.ToLower(section + " " + field.Label + " " + field.Description)
		matches := true
		for _, word := range words {
			if !strings.Contains(haystack, word) {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		if section != "" && section != shown {
			items = append(items, ui.ListItem{Label: section, Header: true})
			shown = section
		}
		item := ui.ListItem{ID: field.ID, Label: field.Label, Tooltip: field.Description}
		if field.HasErrors() {
			item.Detail = "Check value"
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		items = append(items, ui.ListItem{Label: "No match. Try another word.", Disabled: true})
	}
	f.list.SetItems(items)
	f.list.Scroll().ScrollTo(0)
}

// layout shows Back only on a phone. A keyboard closes Find with Esc, and
// choosing a result closes it too.
func (f *pageFinder) layout(ctx ui.LayoutContext, r ui.Rect, tokens *ui.TokenSet, phone bool) {
	f.query.SetTokens(tokens)
	f.query.SetPrompt(ui.SearchGlyphEnd(tokens))
	f.list.SetTokens(tokens)
	f.back.SetTokens(tokens)
	f.scroll.SetTokens(tokens)
	query := r
	query.H = 1
	f.back.Layout(ctx, ui.Rect{})
	if phone {
		w := min(5, r.W)
		f.back.Layout(ctx, ui.Rect{X: r.X, Y: r.Y, W: w, H: 1})
		query.X, query.W = r.X+w+1, max(1, r.W-w-1)
	}
	f.query.Layout(ctx, query)
	results := ui.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: max(1, r.H-2)}
	if f.scroll.NeededForViewport(results.H) {
		results.W = max(1, results.W-ui.ScrollbarWidth-1)
		f.scroll.Layout(ctx, ui.Rect{X: r.X + r.W - ui.ScrollbarWidth, Y: results.Y, W: ui.ScrollbarWidth, H: results.H})
	} else {
		f.scroll.Layout(ctx, ui.Rect{})
	}
	f.list.Layout(ctx, results)
}

func (s *WorkspaceSettingsSurface) endFind(jump bool) ui.EventResult {
	f := s.finder
	if f == nil {
		return ui.EventResult{Handled: true}
	}
	if jump {
		item, ok := f.list.Selected()
		if !ok || !item.Selectable() || f.form != s.activeForm() {
			f.search(f.query.Value())
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		if f.form.Field(item.ID) == nil && s.agentsOpen() && s.agents.draft != nil && s.agents.page == "model" && s.agents.expandSectionForField(item.ID) {
			s.agents.setPageWith("model", "", true)
		}
		if !f.form.FocusField(item.ID) {
			f.search(f.query.Value())
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
	}
	s.finder = nil
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: f.form.ID()}, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
}

func (s *WorkspaceSettingsSurface) findKey(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	f := s.finder
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyEsc:
			return s.endFind(false)
		case tea.KeyTab:
			s.focusID(f.query.ID())
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus}
		case tea.KeyDown, tea.KeyUp, tea.KeyPgDown, tea.KeyPgUp:
			return f.list.Handle(ctx, evt)
		case tea.KeyEnter:
			return s.endFind(true)
		}
	}
	return ui.EventResult{}
}

// FieldMenu offers help without toggling a switch or opening a picker. Text
// controls and grids keep their native clipboard menu in the shell.
func (s *WorkspaceSettingsSurface) FieldMenu(host *ui.Host, x, y int, help func(string), apply func(ui.EventResult)) *ui.ContextMenuState {
	form := s.activeForm()
	if host == nil || s.finder != nil || form == nil || s.Busy() {
		return nil
	}
	rect, ok := host.ScreenRect(form.ID())
	if !ok || !rect.Contains(x, y) {
		return nil
	}
	state := form.FieldAt(x-rect.X, y-rect.Y)
	if state == nil || state.Label == "" {
		return nil
	}
	switch state.Type {
	case ui.FieldText, ui.FieldPassword, ui.FieldKeyValues, ui.FieldTextArea:
		return nil
	}
	owner := s.model
	current := func() bool {
		return s.model == owner && s.activeForm() == form && s.finder == nil && !s.Busy() && form.Field(state.ID) != nil && form.Field(state.ID).FieldState() == state
	}
	var items []ui.ContextMenuItem
	if state.CanFocus() {
		items = append(items, ui.ContextMenuItem{Label: "Go to setting", Action: func() {
			if current() && form.FocusField(state.ID) {
				s.focusID(form.ID())
				apply(ui.EventResult{Handled: true})
			}
		}})
	}
	if state.Description != "" {
		items = append(items, ui.ContextMenuItem{Label: "Show help", Action: func() {
			if current() {
				help(state.Description)
			}
		}})
	}
	items = append(items, ui.ContextMenuItem{Label: "Find on page", Action: func() {
		if current() {
			apply(s.beginFind())
		}
	}})
	return &ui.ContextMenuState{Title: state.Label, Sections: []ui.ContextMenuSection{{Items: items}}}
}
