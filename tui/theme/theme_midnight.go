package theme

// DefaultMidnight returns the deep blue dark theme. It has the steps of the
// dark theme between frame, page, windows and hover, in blue. Violet marks only
// what is active.
func DefaultMidnight() *Theme {
	return named("midnight", newTheme(palette{
		bg: "#12172a", fg: "#dce2f4", muted: "#a3acca", quiet: "#929cbd",
		accent: "#b6a0ff", accent2: "#74d0ea", git: "#f3a0d2",
		success: "#77dca0", failure: "#ff8f9f", warning: "#f3bd6d",
		border: "#2b3350", popupBorder: "#3f4a6e", shadow: "#090c17",
		frame: "#1f2640", raised: "#1f2640", pane: "#192038", gutter: "#12172a", fill: "#262e4b", hover: "#2a3353",
		selection: "#21326b", cursor: "#2c4590", textSelection: "#465382", textSelectionFg: "#ffffff",
		buttonBg: "#74d0ea", buttonFg: "#12172a",
		errorBg: "#432338", noteBg: "#352e4d", addBg: "#1a3630", deleteBg: "#432338",
		keyword: "#c5a8ff", text: "#8fe0b4", number: "#ffb88a", comment: "#96a0c0",
		function: "#84c1ff", typeName: "#74d0ea", operator: "#a7b4da", property: "#a9c6ff", folder: "#8ba6dd",
	}.colors()))
}
