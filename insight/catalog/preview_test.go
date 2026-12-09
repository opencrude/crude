package catalog

import "testing"

func TestPreviewForPathSelectsFormatWithoutChangingLanguage(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]Preview{
		"examples/guide.md":     PreviewMarkdown,
		"examples/analysis.qmd": PreviewMarkdown,
		"examples/analysis.Rmd": PreviewMarkdown,
		"media/logo.SVG":        PreviewSVG,
		"media/logo.svg.bak":    "",
		"media/photo.png":       "",
		"data/config.xml":       "",
	} {
		if got := c.PreviewForPath(name); got != want {
			t.Errorf("PreviewForPath(%q) = %q, want %q", name, got, want)
		}
	}
	svg, svgOK := c.LanguageForPath("logo.svg", nil)
	xml, xmlOK := c.LanguageForPath("config.xml", nil)
	if !svgOK || !xmlOK || svg.ID != xml.ID {
		t.Fatal("the SVG preview changed the source language")
	}
	for ext, format := range previewsByExtension {
		if !validExtension(ext) || len(c.ExtensionOwners(ext)) == 0 || format != PreviewSVG {
			t.Errorf("invalid file preview rule: %q = %q", ext, format)
		}
	}
}
