package theme

import "charm.land/lipgloss/v2"

// DefaultHighContrast returns the high-contrast reference theme. It keeps the
// same semantic roles, metrics, glyphs, and derived-style factory as dark and
// light so controls cannot grow theme-specific layout or behavior. Colors are
// chosen for maximum terminal contrast (near-black background, near-white
// foreground, saturated accents).
func DefaultHighContrast() *Theme {
	c := Colors{
		StatusGit:          lipgloss.Color("#ff95df"),
		Bg:                 lipgloss.Color("#000000"),
		Fg:                 lipgloss.Color("#ffffff"),
		Muted:              lipgloss.Color("#d2e2f2"),
		Accent:             lipgloss.Color("#ffe75a"),
		Accent2:            lipgloss.Color("#65f0ff"),
		Success:            lipgloss.Color("#6aff9a"),
		Error:              lipgloss.Color("#ff7388"),
		Warning:            lipgloss.Color("#ffd78a"),
		Border:             lipgloss.Color("#ffffff"),
		Selection:          lipgloss.Color("#203e80"),
		TextSelection:      lipgloss.Color("#25749a"),
		TextSelectionFg:    lipgloss.Color("#ffffff"),
		ReviewCommentRange: lipgloss.Color("#3a3520"),
		Hover:              lipgloss.Color("#26313e"),
		Shadow:             lipgloss.Color("#000000"),
		SubPaneBg:          lipgloss.Color("#101720"),
		Gutter:             lipgloss.Color("#111c29"),
		IncompleteBg:       lipgloss.Color("#4c1824"),
		PopupBg:            lipgloss.Color("#000000"),
		PopupBorder:        lipgloss.Color("#ffffff"),
		PopupBorderFocused: lipgloss.Color("#ffe75a"),
		PopupTitle:         lipgloss.Color("#d2e2f2"),
		PopupTitleFocused:  lipgloss.Color("#ffe75a"),
		PopupDivider:       lipgloss.Color("#a5bad2"),
		PopupSubtleBg:      lipgloss.Color("#172331"),
		PopupButtonBg:      lipgloss.Color("#65f0ff"),
		PopupButtonFg:      lipgloss.Color("#000000"),
		Code: CodeColors{
			Keyword:  lipgloss.Color("#ff9ea9"),
			String:   lipgloss.Color("#a1ffbe"),
			Number:   lipgloss.Color("#99ebff"),
			Comment:  lipgloss.Color("#d2e2f2"),
			Function: lipgloss.Color("#fff37c"),
			Type:     lipgloss.Color("#ffabfc"),
			Operator: lipgloss.Color("#ffffff"),
			Bg:       lipgloss.Color("#000000"),
			Border:   lipgloss.Color("#ffffff"),
			Property: lipgloss.Color("#99ebff"),
		},
		Spinner: SpinnerColors{
			Grounding: lipgloss.Color("#ffe75a"),
			Planning:  lipgloss.Color("#65f0ff"),
			Executing: lipgloss.Color("#6aff9a"),
			Default:   lipgloss.Color("#d2e2f2"),
			Done:      lipgloss.Color("#6aff9a"),
			Error:     lipgloss.Color("#ff7388"),
		},
		Diff: DiffColors{
			File:     lipgloss.Color("#d2e2f2"),
			Hunk:     lipgloss.Color("#ffabfc"),
			Context:  lipgloss.Color("#d2e2f2"),
			Add:      lipgloss.Color("#6aff9a"),
			Delete:   lipgloss.Color("#ff7388"),
			AddBg:    lipgloss.Color("#103523"),
			DeleteBg: lipgloss.Color("#431728"),
		},
		Tree: TreeColors{
			DirFg:         lipgloss.Color("#65f0ff"),
			FileFg:        lipgloss.Color("#ffffff"),
			SymlinkFg:     lipgloss.Color("#d2e2f2"),
			SelectedBg:    lipgloss.Color("#203e80"),
			SelectedFg:    lipgloss.Color("#ffffff"),
			CursorBg:      lipgloss.Color("#284c91"),
			CursorFg:      lipgloss.Color("#ffffff"),
			Hover:         lipgloss.Color("#26313e"),
			IndentLine:    lipgloss.Color("#a5bad2"),
			GitModified:   lipgloss.Color("#ffd78a"),
			GitAdded:      lipgloss.Color("#6aff9a"),
			GitDeleted:    lipgloss.Color("#ff7388"),
			GitUntracked:  lipgloss.Color("#d2e2f2"),
			GitConflicted: lipgloss.Color("#ff7388"),
			IconDir:       lipgloss.Color("#ffe75a"),
			IconFile:      lipgloss.Color("#d2e2f2"),
			IconSymlink:   lipgloss.Color("#65f0ff"),
			BorderFg:      lipgloss.Color("#ffffff"),
			DiagError:     lipgloss.Color("#ff7388"),
			DiagWarning:   lipgloss.Color("#ffd78a"),
			DiagInfo:      lipgloss.Color("#65f0ff"),
		},
	}
	return named("high-contrast", newTheme(c))
}
