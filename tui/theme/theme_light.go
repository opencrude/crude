package theme

// DefaultLight returns the light theme: cool white paper, graphite text and the
// orange of the dark theme, burnt so that it reads on white.
func DefaultLight() *Theme {
	return named("light", newTheme(palette{
		bg: "#fcfcfd", fg: "#1f2328", muted: "#57606a", quiet: "#5f6771",
		accent: "#b04600", accent2: "#0860c4", git: "#7a45cf",
		success: "#18733a", failure: "#c4222d", warning: "#8a5a00",
		border: "#d3dae1", popupBorder: "#b3bdc8", shadow: "#8c959f",
		raised: "#ffffff", pane: "#f3f5f8", gutter: "#f5f7f9", fill: "#eaeef3", hover: "#eef1f5",
		selection: "#dfeafa", cursor: "#cfe0f7", textSelection: "#b4d4fb", textSelectionFg: "#1f2328",
		buttonBg: "#0860c4", buttonFg: "#ffffff",
		errorBg: "#ffe9e7", noteBg: "#fff1d2", addBg: "#e2f6e8", deleteBg: "#ffe9e7",
		keyword: "#c4222d", text: "#0a4a80", number: "#0860c4", comment: "#5f6771",
		function: "#7a45cf", typeName: "#8f3d00", operator: "#c4222d", property: "#0860c4", folder: "#0860c4",
	}.colors()))
}
