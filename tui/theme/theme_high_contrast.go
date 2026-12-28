package theme

// DefaultHighContrast returns the theme for the strongest text: white on black
// and light signal colors. Lines stay weaker than text, so they do not compete
// with it.
func DefaultHighContrast() *Theme {
	return named("high-contrast", newTheme(palette{
		bg: "#000000", fg: "#ffffff", muted: "#c6d0da", quiet: "#a9b6c3",
		accent: "#ffa04d", accent2: "#8fcaff", git: "#e0b8ff",
		success: "#5cf08a", failure: "#ff8f8a", warning: "#ffdd55",
		border: "#66747f", popupBorder: "#8595a5", shadow: "#000000",
		raised: "#0b0f14", pane: "#0f141a", gutter: "#0b0f14", fill: "#1b2530", hover: "#18202a",
		selection: "#17365c", cursor: "#1f4677", textSelection: "#25659e", textSelectionFg: "#ffffff",
		buttonBg: "#8fcaff", buttonFg: "#000000",
		errorBg: "#4a1418", noteBg: "#3a2a10", addBg: "#0c3a1f", deleteBg: "#4a1418",
		keyword: "#ff9d98", text: "#b5dcff", number: "#8fcaff", comment: "#b9c4cf",
		function: "#e0b8ff", typeName: "#8fcaff", operator: "#ff9d98", property: "#8fcaff", folder: "#8fcaff",
	}.colors()))
}
