package sessionsettings

import (
	"slices"

	"crude/tui/ui"
)

// On a phone Session Settings are native pages. Each takes the whole pane, and
// the app bar has its title and Back (PhoneTitle). So a page starts with its
// content: a form of touch rows above its commands, or a search bar above the
// choices.

const (
	// phoneShortRows is the most rows of a page too short for a blank row
	// below its commands and for a search bar of a touch target's height.
	phoneShortRows = 12
	actionBack     = "session-settings.role.back"
	actionCancel   = "session-settings.cancel"
)

// SetPhone gives the pages their phone form (ui.PhoneContent). Changes that
// the person has not saved stay.
func (s *Screen) SetPhone(on bool) {
	if s.phone == on {
		return
	}
	s.phone = on
	s.modelList.ClearRowStride()
	if s.page == rootPage {
		s.applyRootForm()
		s.openRoot()
		return
	}
	s.setActions(s.buttons...)
	if s.pickerPage() {
		s.syncPickerList()
	}
}

// PhoneTitle names the open page in the app bar.
func (s *Screen) PhoneTitle() string {
	parts := s.breadcrumbParts()
	return parts[len(parts)-1]
}

// setActions gives the page its commands. A phone goes back with Back, so its
// pages have no button for that.
func (s *Screen) setActions(buttons ...ui.ActionBarButton) {
	s.buttons = buttons
	if s.phone {
		buttons = slices.DeleteFunc(slices.Clone(buttons), func(b ui.ActionBarButton) bool {
			return b.Action == actionBack || b.Action == actionCancel
		})
	}
	s.actions = ui.NewDockedActionBar(ActionsID, s.tokens, buttons...)
}

// phoneSource marks an agent whose settings this session changed. The others
// follow the workspace, which needs no words on every row.
func phoneSource(field *ui.FieldState) {
	if !field.Inherited {
		field.Description, field.DescriptionImportant = "Changed in this session", true
	}
	field.Inherited, field.InheritedFrom = false, ""
}

func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	s.pickerBreadcrumb.Layout(ctx, ui.Rect{})
	if s.pickerPage() {
		s.layoutPhoneChoices(ctx, r)
		return
	}
	s.shortenActions()
	s.actions.SetWrap(true)
	s.actions.SetShowRule(false)
	below := 1
	if r.H <= phoneShortRows {
		below = 0
	}
	actions := min(s.actions.HeightAt(ctx, r.W, r.H), max(1, r.H-2))
	top := max(0, r.H-below-actions)
	s.actions.Layout(ctx, ui.Rect{Y: top, W: r.W, H: actions})
	s.form.SetCompact(false)
	s.form.SetBreadcrumb(nil, "")
	body := ui.Rect{W: r.W, H: max(0, top-below)}
	s.scrollbar.SetScroll(s.form.Scroll())
	s.form.Layout(ctx, body)
	s.layoutPhoneScrollbar(ctx, body)
}

// layoutPhoneChoices places the search bar, a blank row and the choices as
// touch rows.
func (s *Screen) layoutPhoneChoices(ctx ui.LayoutContext, r ui.Rect) {
	s.actions.Layout(ctx, ui.Rect{})
	search := ui.Rect{Y: 1, W: r.W, H: ui.PhoneTargetRows}
	if r.H <= phoneShortRows {
		search = ui.Rect{W: r.W, H: 1}
	}
	s.modelFilter.Layout(ctx, search)
	list := ui.Rect{Y: search.Y + search.H + 1, W: r.W}
	list.H = max(0, r.H-list.Y)
	s.headingY = -1
	if s.modelList.ModelRows() {
		if _, heading := s.modelList.ModelRowLayout(list.W, list.H, true); heading {
			s.headingY = list.Y
			list.Y++
			list.H--
		}
	} else {
		s.modelList.ClearRowStride()
	}
	scroll := s.modelList.Scroll()
	s.scrollbar.SetScroll(scroll)
	before := scroll.Viewport()
	s.modelList.Layout(ctx, list)
	if before != scroll.Viewport() {
		scroll.EnsureVisible(s.modelList.Selection().Index())
	}
	s.layoutPhoneScrollbar(ctx, list)
}

// layoutPhoneScrollbar lays the scrollbar over the end of the content. The
// deck's margin shows it, so it takes no column of the text.
func (s *Screen) layoutPhoneScrollbar(ctx ui.LayoutContext, content ui.Rect) {
	bar := ui.Rect{}
	if s.scrollbar.Needed() {
		bar = ui.Rect{X: content.W - 1, Y: content.Y, W: 1, H: content.H}
	}
	s.scrollbar.Layout(ctx, bar)
}
