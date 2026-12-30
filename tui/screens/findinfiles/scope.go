package findinfiles

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

// The scope of Find in Files and Replace in Files is a folder and the names of
// files. A desktop shows both fields below the query. A phone shows them when
// the person asks: its filter chip stays lit while a scope is set, so a short
// list of results never comes without its reason. Go to File has no scope: its
// query already searches in folders.

// folderIcon and filesIcon mark the two scope fields. A plain terminal has
// their placeholders alone.
var (
	folderIcon = ui.ActionIcon{Nerd: "\uf07b"}
	filesIcon  = ui.ActionIcon{Nerd: ui.FilterIcon.Nerd}
)

// scopeField is one of the two fields.
type scopeField struct {
	ui.Base
	field *ui.SearchField
	owner *Screen
	icon  ui.ActionIcon
}

func (s *Screen) newScopeField(id ui.ComponentID, icon ui.ActionIcon, hint string) *scopeField {
	field := ui.NewSearchField(id, s.tokens)
	field.SetPromptPlacement(ui.PromptEnd)
	field.SetPrompt(scopePrompt(icon, s.tokens))
	field.SetPlaceholder(hint)
	field.SetSubmitAction("")
	field.SetFlat()
	return &scopeField{Base: ui.NewBase(id), field: field, owner: s, icon: icon}
}

func scopePrompt(icon ui.ActionIcon, tokens *ui.TokenSet) string {
	if !tokens.NerdFont() {
		return ""
	}
	return " " + icon.Nerd + " "
}

// TextEditor is the text of the field: clipboard commands and the keyboard of a
// phone act on it.
func (f *scopeField) TextEditor() ui.TextClipboardTarget { return ui.TextClipboardTargetIn(f.field) }

func (f *scopeField) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return f.field.Measure(ctx, cs)
}

func (f *scopeField) Layout(ctx ui.LayoutContext, r ui.Rect) {
	f.SetBounds(r)
	f.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}

func (f *scopeField) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	f.field.Paint(buf, ox+f.Bounds().X, oy+f.Bounds().Y, ctx)
}

func (f *scopeField) Semantics() ui.Semantics { return f.field.Semantics() }

// SetTokens updates the theme and the icon of its font.
func (f *scopeField) SetTokens(tokens *ui.TokenSet) {
	f.field.SetTokens(tokens)
	f.field.SetPrompt(scopePrompt(f.icon, tokens))
}

func (f *scopeField) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	s := f.owner
	if evt.IsKey() {
		if result, handled := s.handleSearchKey(ctx, evt.Key); handled {
			return result
		}
		switch evt.Key.Code {
		case tea.KeyEsc:
			if !f.field.Edit().HasSelection() {
				return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{Screen: s} }}
			}
		case tea.KeyEnter, tea.KeyDown:
			return s.focusFirstResult()
		case tea.KeyUp:
			s.focusID(QueryID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		case tea.KeyTab:
			s.focusID(s.beside(f.ID(), !evt.Key.Mod.Contains(tea.ModShift)))
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	before := f.field.Value()
	result := f.field.Handle(ctx, evt)
	if f.field.Value() != before {
		// The query owns the wait and the request, so one search follows the
		// last change of any field.
		f.field.Cancel()
		s.syncScope()
		result.Cmd = combineFindCmd(result.Cmd, s.ScheduleSearch())
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return result
}

// hasScope reports whether this window has the two fields at all.
func (s *Screen) hasScope() bool { return s.mode != ModeFiles }

// scopeOpen reports whether the fields are on the screen.
func (s *Screen) scopeOpen() bool { return s.hasScope() && (!s.phone || s.scopeShown) }

func (s *Screen) scopeSet() bool {
	return s.hasScope() && (s.folderField.field.Value() != "" || s.filesField.field.Value() != "")
}

// SetScope fills the two fields: a folder of the workspace, and file masks.
func (s *Screen) SetScope(folder, files string) {
	s.folderField.field.SetValue(folder)
	s.filesField.field.SetValue(files)
	s.syncScope()
}

func (s *Screen) syncScope() {
	s.scopeToggle.SetLabel(ui.FilterIcon.ForFont(s.tokens.NerdFont()))
	if !s.tokens.NerdFont() {
		s.scopeToggle.SetLabel("in")
	}
	s.scopeToggle.SetChecked(s.scopeShown || s.scopeSet())
}

// scope is the folder and the masks as the search service reads them. A person
// can paste the full path of a folder in the workspace.
func (s *Screen) scope() (folder, files string) {
	if !s.hasScope() {
		return "", ""
	}
	folder = strings.TrimSpace(s.folderField.field.Value())
	root := strings.TrimSuffix(s.rootName(), "/") + "/"
	if slashed := strings.ReplaceAll(folder, `\`, "/") + "/"; len(slashed) >= len(root) && strings.EqualFold(slashed[:len(root)], root) {
		folder = strings.Trim(slashed[len(root):], "/")
	}
	return folder, strings.TrimSpace(s.filesField.field.Value())
}

// beside is the next or previous stop of the Tab key from a scope field.
func (s *Screen) beside(id ui.ComponentID, next bool) ui.ComponentID {
	switch {
	case id == FolderID && next:
		return FilesID
	case id == FilesID && !next:
		return FolderID
	case next && len(s.results) > 0:
		return ListID
	case next:
		return ActionsID
	case s.mode == ModeReplace:
		return ReplaceActionsID
	}
	return QueryID
}
