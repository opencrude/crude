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
		"models/bunny.OBJ":      PreviewModel3D,
		"models/part.stl":       PreviewModel3D,
		"models/scan.ply":       PreviewModel3D,
		"models/cube.off":       PreviewModel3D,
		"models/scene.glb":      "",
		"notes/analysis.ipynb":  PreviewNotebook,
		"notes/analysis.IPYNB":  PreviewNotebook,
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
	// A source preview keeps the file's language. A model viewer is for a
	// format that has no source language, so the file never opens as text.
	for ext, format := range previewsByExtension {
		valid := validExtension(ext)
		switch format {
		case PreviewSVG, PreviewNotebook:
			valid = valid && len(c.ExtensionOwners(ext)) > 0
		case PreviewModel3D:
			valid = valid && len(c.ExtensionOwners(ext)) == 0
		default:
			valid = false
		}
		if !valid {
			t.Errorf("invalid file preview rule: %q = %q", ext, format)
		}
	}
}
