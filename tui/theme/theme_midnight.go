package theme

// DefaultMidnight returns the deep blue dark theme. Violet marks only what is
// active; selections are blue and links are ice.
func DefaultMidnight() *Theme {
	return named("midnight", newTheme(palette{
		bg: "#0b0e1a", fg: "#e1e6f5", muted: "#9aa4c3", quiet: "#8c96b6",
		accent: "#b6a0ff", accent2: "#74d0ea", git: "#f3a0d2",
		success: "#77dca0", failure: "#ff8296", warning: "#f3bd6d",
		border: "#272e47", popupBorder: "#38425f", shadow: "#04060d",
		raised: "#12172a", pane: "#161c31", gutter: "#0f1322", fill: "#1a2340", hover: "#1a2036",
		selection: "#1b2b4b", cursor: "#24395f", textSelection: "#3a4672", textSelectionFg: "#ffffff",
		buttonBg: "#74d0ea", buttonFg: "#0b0e1a",
		errorBg: "#3d1a2b", noteBg: "#2c2540", addBg: "#10291f", deleteBg: "#331825",
		keyword: "#c5a8ff", text: "#8fe0b4", number: "#ffb88a", comment: "#8c96b6",
		function: "#84c1ff", typeName: "#74d0ea", operator: "#a7b4da", property: "#a9c6ff", folder: "#84c1ff",
	}.colors()))
}
