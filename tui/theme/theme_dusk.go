package theme

// DefaultDusk pairs softer text with a charcoal page. Code, selection and
// controls share the reduced peak brightness, not just the main text.
func DefaultDusk() *Theme {
	return named("dusk", newTheme(palette{
		bg: "#202225", fg: "#b7bbbf", muted: "#a0a5ae", quiet: "#92989f",
		accent: "#e09a68", accent2: "#89b1de", git: "#ba9ad9",
		success: "#83b693", failure: "#e19490", warning: "#ccb063",
		border: "#383c42", popupBorder: "#454a51", shadow: "#121417",
		frame: "#2c2f33", raised: "#292c30", pane: "#25282c", gutter: "#202225", fill: "#303337", hover: "#31363c",
		selection: "#2a3959", cursor: "#3c4452", textSelection: "#38435c", textSelectionFg: "#c5cad2",
		buttonBg: "#89b1de", buttonFg: "#202225",
		errorBg: "#412c32", noteBg: "#3d3228", addBg: "#253830", deleteBg: "#412d31",
		keyword: "#87abd7", text: "#c6a677", number: "#d696b4", comment: "#96ae8a",
		function: "#78b9ad", typeName: "#b39dd6", operator: "#a5aab1", property: "#83b3bd", folder: "#91a8c2",
	}.colors()))
}
