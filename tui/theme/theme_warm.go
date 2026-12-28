package theme

// DefaultWarm returns the warm dark theme: charcoal, paper-colored text,
// terracotta and sage. Its surfaces are almost neutral; the warmth is in the ink.
func DefaultWarm() *Theme {
	return named("warm", newTheme(palette{
		bg: "#1b1917", fg: "#ece3d6", muted: "#b0a698", quiet: "#a59b8d",
		accent: "#ec9168", accent2: "#9ccbbd", git: "#d3a9cf",
		success: "#a9c474", failure: "#f27f8c", warning: "#e3bf62",
		border: "#3a3631", popupBorder: "#4b453f", shadow: "#0e0c0b",
		raised: "#24211e", pane: "#282521", gutter: "#1f1d1a", fill: "#2f2b27", hover: "#2a2723",
		selection: "#2c3532", cursor: "#38443f", textSelection: "#4d4a45", textSelectionFg: "#ffffff",
		buttonBg: "#9ccbbd", buttonFg: "#1b1917",
		errorBg: "#42211f", noteBg: "#3a2c1f", addBg: "#232b1b", deleteBg: "#371f1d",
		keyword: "#f27f8c", text: "#a9c474", number: "#d3a9cf", comment: "#a59b8d",
		function: "#e8c27a", typeName: "#9ccbbd", operator: "#d9a988", property: "#9fbfd4", folder: "#9ccbbd",
	}.colors()))
}
