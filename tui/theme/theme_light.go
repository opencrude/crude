package theme

// DefaultLight returns the light theme, after JetBrains' Islands Light: white
// pages on a cool gray frame. The orange of the dark theme is burnt so that it
// reads on white.
func DefaultLight() *Theme {
	return named("light", newTheme(palette{
		bg: "#ffffff", fg: "#1f2023", muted: "#5a5d6b", quiet: "#6c707e",
		accent: "#a94300", accent2: "#315fbd", git: "#6b2fba",
		success: "#1e7034", failure: "#b42e3c", warning: "#8a5a00",
		border: "#dfe1e5", popupBorder: "#c9ccd6", shadow: "#818594",
		frame: "#ebecf0", raised: "#f7f8fa", pane: "#f2f3f6", gutter: "#ffffff", fill: "#ebecf0", hover: "#eef0f3",
		selection: "#dfe4ee", cursor: "#d2d9e7", textSelection: "#a6d2ff", textSelectionFg: "#000000",
		buttonBg: "#315fbd", buttonFg: "#ffffff",
		errorBg: "#ffebec", noteBg: "#fff1d1", addBg: "#e3f7e7", deleteBg: "#ffebec",
		keyword: "#0f54d6", text: "#775c38", number: "#ab2f6b", comment: "#207300",
		function: "#007151", typeName: "#6b2fba", operator: "#383838", property: "#006e7a", folder: "#5f7ba8",
	}.colors()))
}
