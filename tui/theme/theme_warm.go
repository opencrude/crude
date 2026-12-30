package theme

// DefaultWarm returns the warm dark theme, after the classic dark theme of the
// JetBrains IDEs: neutral charcoal with an amber accent and earthy code colors.
func DefaultWarm() *Theme {
	return named("warm", newTheme(palette{
		bg: "#2b2b2b", fg: "#d5d3cd", muted: "#afada6", quiet: "#a09e97",
		accent: "#ee9b5c", accent2: "#8fb8e6", git: "#c9a0dc",
		success: "#93c078", failure: "#ff8f80", warning: "#e0bf5f",
		border: "#45474a", popupBorder: "#5a5d60", shadow: "#161616",
		frame: "#3c3f41", raised: "#333538", pane: "#2f3032", gutter: "#2b2b2b", fill: "#36383b", hover: "#383a3d",
		selection: "#2c3a4b", cursor: "#365069", textSelection: "#264c94", textSelectionFg: "#ffffff",
		buttonBg: "#8fb8e6", buttonFg: "#2b2b2b",
		errorBg: "#4b302e", noteBg: "#473a2c", addBg: "#30392b", deleteBg: "#432d2b",
		keyword: "#dd9760", text: "#8faf78", number: "#7fb0d8", comment: "#a5a5a5",
		function: "#ffc66d", typeName: "#a9b7c6", operator: "#a9b7c6", property: "#bb97cb", folder: "#9fb0bd",
	}.colors()))
}
