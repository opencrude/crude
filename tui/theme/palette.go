package theme

import "charm.land/lipgloss/v2"

// palette is a theme in the few colors that a designer chooses. The roles of
// Colors come from it, so one color means the same everywhere: accent marks
// what is active, accent2 what can be opened, and surfaces stay almost neutral
// so that only text and signals carry color.
type palette struct {
	bg, fg, muted string
	quiet         string // facts that matter less than muted ones
	// accent marks the active thing, accent2 links and buttons.
	accent, accent2, git      string
	success, failure, warning string

	border, popupBorder, shadow string
	// Surfaces, from the page up: windows, side panes, the editor gutter,
	// fields, and what is under the pointer.
	raised, pane, gutter, fill, hover string
	// The current row, the row with the keyboard, and marked text.
	selection, cursor, textSelection, textSelectionFg string
	buttonBg, buttonFg                                string
	errorBg, noteBg, addBg, deleteBg                  string

	keyword, text, number, comment                 string
	function, typeName, operator, property, folder string
}

func (p palette) colors() Colors {
	c := lipgloss.Color
	return Colors{
		Bg: c(p.bg), Fg: c(p.fg), Muted: c(p.muted), Accent: c(p.accent), Accent2: c(p.accent2),
		StatusGit: c(p.git), Success: c(p.success), Error: c(p.failure), Warning: c(p.warning), Border: c(p.border),
		Selection: c(p.selection), SubPaneBg: c(p.pane), IncompleteBg: c(p.errorBg), Gutter: c(p.gutter),
		TextSelection: c(p.textSelection), TextSelectionFg: c(p.textSelectionFg), ReviewCommentRange: c(p.noteBg),
		Hover: c(p.hover), Shadow: c(p.shadow),
		PopupBg: c(p.raised), PopupBorder: c(p.popupBorder), PopupBorderFocused: c(p.accent2),
		PopupTitle: c(p.muted), PopupTitleFocused: c(p.accent2), PopupDivider: c(p.border), PopupSubtleBg: c(p.fill),
		PopupButtonBg: c(p.buttonBg), PopupButtonFg: c(p.buttonFg),
		Code: CodeColors{
			Keyword: c(p.keyword), String: c(p.text), Number: c(p.number), Comment: c(p.comment),
			Function: c(p.function), Type: c(p.typeName), Operator: c(p.operator), Property: c(p.property),
			Bg: c(p.raised), Border: c(p.border),
		},
		Spinner: SpinnerColors{
			Grounding: c(p.accent), Planning: c(p.accent2), Executing: c(p.success),
			Default: c(p.muted), Done: c(p.success), Error: c(p.failure),
		},
		Diff: DiffColors{
			File: c(p.muted), Hunk: c(p.quiet), Context: c(p.muted),
			Add: c(p.success), Delete: c(p.failure), AddBg: c(p.addBg), DeleteBg: c(p.deleteBg),
		},
		Tree: TreeColors{
			DirFg: c(p.folder), FileFg: c(p.fg), SymlinkFg: c(p.muted),
			SelectedBg: c(p.selection), SelectedFg: c(p.fg), CursorBg: c(p.cursor), CursorFg: c(p.fg),
			Hover: c(p.hover), IndentLine: c(p.border), BorderFg: c(p.border),
			GitModified: c(p.warning), GitAdded: c(p.success), GitDeleted: c(p.failure),
			GitUntracked: c(p.quiet), GitConflicted: c(p.failure),
			IconDir: c(p.accent), IconFile: c(p.muted), IconSymlink: c(p.accent2),
			DiagError: c(p.failure), DiagWarning: c(p.warning), DiagInfo: c(p.accent2),
		},
	}
}
