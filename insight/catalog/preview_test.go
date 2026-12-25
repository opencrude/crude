package catalog

import "testing"

func TestPreviewInputsAreExplicit(t *testing.T) {
	for name, want := range map[string]PreviewInput{
		"lib.typ": InputSource, "sub/part.TYPST": InputSource,
		"figures/plot.svg": InputPicture, "photo.JPG": InputPicture, "scan.pdf": InputPicture,
		"refs.bib": "", "lib.typ.bak": "", "credentials": "", "private.json": "", "notes.md": "",
	} {
		if got := PreviewTypst.InputForPath(name); got != want {
			t.Errorf("input %q = %q, want %q", name, got, want)
		}
		if PreviewMarkdown.InputForPath(name) != "" {
			t.Fatalf("shared dependency rule for %s", name)
		}
	}
}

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
		"models/scene.glb":      PreviewModel3D,
		"scans/room.PCD":        PreviewModel3D,
		"scans/field.las":       PreviewModel3D,
		"print/part.3mf":        PreviewModel3D,
		"models/scene.GLTF":     PreviewModel3D,
		"models/scene.fbx":      "",
		"notes/analysis.ipynb":  PreviewNotebook,
		"notes/analysis.IPYNB":  PreviewNotebook,
		"papers/thesis.typ":     PreviewTypst,
		"papers/thesis.typst":   PreviewTypst,
		"papers/thesis.pdf":     PreviewPDF,
		"papers/Scan.PDF":       PreviewPDF,
		"papers/thesis.pdf.bak": "",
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
	// The one exception is glTF JSON: .gltf opens in the viewer, and its JSON
	// language stays for diffs and search.
	gltf, gltfOK := c.LanguageForPath("scene.gltf", nil)
	if !gltfOK || gltf.ID != "json" {
		t.Fatalf("the model viewer changed the language of .gltf: %+v", gltf)
	}
	for ext, format := range previewsByExtension {
		valid := validExtension(ext)
		switch format {
		case PreviewSVG, PreviewNotebook:
			valid = valid && len(c.ExtensionOwners(ext)) > 0
		case PreviewModel3D:
			valid = valid && (len(c.ExtensionOwners(ext)) == 0 || ext == ".gltf")
		case PreviewPDF:
			valid = valid && len(c.ExtensionOwners(ext)) == 0
		default:
			valid = false
		}
		if !valid {
			t.Errorf("invalid file preview rule: %q = %q", ext, format)
		}
	}
}
