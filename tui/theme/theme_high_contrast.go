package theme

// DefaultHighContrast returns the theme for the strongest text, after the
// JetBrains High contrast theme: white on almost black and light signal colors.
// Its windows have a brighter edge and its controls a stronger fill than those of
// the other themes. Lines stay weaker than text, so they do not compete with it.
func DefaultHighContrast() *Theme {
	return named("high-contrast", newTheme(palette{
		bg: "#131314", fg: "#ffffff", muted: "#d2d6dc", quiet: "#b8bec7",
		accent: "#ffa04d", accent2: "#5ce1ff", git: "#ed94ff",
		success: "#62cc47", failure: "#ff8f8a", warning: "#ffcf40",
		border: "#6a6173", popupBorder: "#9a96a3", shadow: "#000000",
		frame: "#000000", raised: "#26262b", pane: "#1c1c1f", gutter: "#131314", fill: "#33333b", hover: "#383842",
		selection: "#1c3a78", cursor: "#274ca3", textSelection: "#8fd3ff", textSelectionFg: "#000000",
		buttonBg: "#5ce1ff", buttonFg: "#000000",
		errorBg: "#5a1414", noteBg: "#4d3208", addBg: "#0c3f16", deleteBg: "#5a1414",
		keyword: "#ef9058", text: "#68bc54", number: "#33ccff", comment: "#7ec3e6",
		function: "#ffcf40", typeName: "#ffffff", operator: "#ffffff", property: "#ed94ff", folder: "#9fd0ff",
	}.colors()))
}
