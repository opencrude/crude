package theme

// DefaultDark returns the default theme. Its surfaces and code colors are those
// of Rider's Islands Dark: a dark gray page on a lighter frame. The orange
// accent is Crude's own.
func DefaultDark() *Theme {
	return named("dark", newTheme(palette{
		bg: "#191a1c", fg: "#d1d3d9", muted: "#9da0a8", quiet: "#868a91",
		accent: "#f0883e", accent2: "#83acfc", git: "#b589ec",
		success: "#73bd79", failure: "#e88f89", warning: "#d6ae58",
		border: "#323438", popupBorder: "#43454a", shadow: "#0c0d0e",
		frame: "#26282b", raised: "#26282b", pane: "#222326", gutter: "#191a1c", fill: "#2b2d30", hover: "#2e3034",
		selection: "#2e344a", cursor: "#3a415a", textSelection: "#4a4a4a", textSelectionFg: "#ffffff",
		buttonBg: "#83acfc", buttonFg: "#191a1c",
		errorBg: "#402929", noteBg: "#3a2c26", addBg: "#25361f", deleteBg: "#402929",
		keyword: "#789ded", text: "#c9a26d", number: "#ed94c0", comment: "#85c46c",
		function: "#39cc9b", typeName: "#c191ff", operator: "#bdbdbd", property: "#66c3cc", folder: "#8ea6c8",
	}.colors()))
}
