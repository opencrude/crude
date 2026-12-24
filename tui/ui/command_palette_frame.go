package ui

import (
	"crude/tui/theme"
)

// CommandPaletteFrameIDs are the component IDs inside a command palette frame.
const (
	CPPaletteID    = "command-palette"
	CPSearchField  = "command-palette/search"
	CPSearchBox    = "command-palette/search-box"
	CPList         = "command-palette/list"
	CPActivate     = "command-palette.activate"
	CPSubmitSearch = "command-palette.search"
)

// CommandPaletteSpec configures a WindowFrame-backed command palette.
type CommandPaletteSpec struct {
	Title             string
	SearchPlaceholder string
	Items             []ListItem
	Selected          int
	Width             int
	Height            int
	// Phone builds the palette for a phone sheet: a search bar over touch
	// rows.
	Phone bool
}

// BuildCommandPaletteFrame builds a WindowFrame + TextField + List command palette.
// Replaces the hand-drawn chrome/list in command_palette.go View().
// The viewmodel keeps the filter logic and updates List items via SetItems
// (mutate-in-place pattern, matching how LSP list popups work).
func BuildCommandPaletteFrame(th *theme.Theme, spec CommandPaletteSpec) *ComponentWidget {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := NewTokenSet(th)

	w := min(max(spec.Width, 40), 80)
	h := max(spec.Height, 6)

	search := NewSearchInput(CPSearchField, tokens)
	if spec.SearchPlaceholder == "" {
		spec.SearchPlaceholder = "Search commands"
	}
	search.SetPlaceholder(spec.SearchPlaceholder)
	search.SetSubmitAction(CPSubmitSearch)
	// Opening the palette is input activity: keep the focused cursor visible
	// immediately instead of inheriting an arbitrary wall-clock blink phase.
	search.SetValue("")

	list := NewList(CPList, tokens)
	list.SetActivateAction(CPActivate)
	list.SetActivateOnClick(true)
	list.SetItems(spec.Items)
	if spec.Selected >= 0 {
		list.SelectIndex(spec.Selected)
	}

	// Stack: search field (1 row) + gap (1 row divider) + list (remaining)
	// The Stack lays out vertically; List takes remaining space.
	field, gap, role := Component(search), 1, FramePopover
	if spec.Phone {
		field, gap, role = newFindFieldBox(CPSearchBox, search, "", true, tokens), 0, FrameDialog
	}
	stack := NewStack(NewID(RootID, "command-palette/content"), Vertical, gap, field, list)

	frame := NewWindowFrame(NewID(RootID, "command-palette"), role, tokens)
	title := spec.Title
	if title == "" {
		title = "Command Palette"
	}
	frame.SetTitle(title)
	frame.SetClosable(true)
	frame.SetContent(stack)

	cw := NewComponentWidget(th, frame, w, h)
	// Focus the search field so typing filters the list.
	cw.Focus(CPSearchField)
	return cw
}

// CommandPaletteList returns the list component from a framed command palette.
func CommandPaletteList(cw *ComponentWidget) *List {
	if cw == nil {
		return nil
	}
	return findList(cw.Root(), CPList)
}

// CommandPaletteSearch returns the search field from a framed command palette.
func CommandPaletteSearch(cw *ComponentWidget) *TextField {
	if cw == nil {
		return nil
	}
	return findTextField(cw.Root(), CPSearchField)
}
