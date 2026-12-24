package rendering

import (
	"testing"
)

func TestDocumentLinkResolvesCoordinatesBesideDocument(t *testing.T) {
	links := MarkdownLinks{Base: "/workspace/notes"}
	for target, want := range map[string]string{
		"main.go:12:3":             "/workspace/notes/main.go:12:3",
		"../a.go#L8":               "/workspace/a.go#L8",
		"javascript:alert(1)":      "javascript:alert(1)",
		"https://example.org/a.go": "https://example.org/a.go",
	} {
		if got := ResolveMarkdownLink(target, links); got != want {
			t.Errorf("%s resolved to %q, want %q", target, got, want)
		}
	}
}

// Plain text links its web addresses and file references, in order, the way
// every text surface shows them.
func TestTextLinksFindAddressesAndFileReferencesInOrder(t *testing.T) {
	text := "See tui/ui/link.go:12:3, then https://example.test/a/b.go?x=1. Mail mailto:team@example.test or read docs/README.md."
	type want struct {
		text, target string
		file         bool
	}
	expected := []want{
		{"tui/ui/link.go:12:3", "tui/ui/link.go:12:3", true},
		{"https://example.test/a/b.go?x=1", "https://example.test/a/b.go?x=1", false},
		{"mailto:team@example.test", "mailto:team@example.test", false},
		{"docs/README.md", "docs/README.md", true},
	}
	links := TextLinks(text)
	if len(links) != len(expected) {
		t.Fatalf("found %d links, want %d: %+v", len(links), len(expected), links)
	}
	for i, l := range links {
		if got := text[l.Start:l.End]; got != expected[i].text || l.Link.Target() != expected[i].target || l.Link.File() != expected[i].file {
			t.Errorf("link %d = %q (target %q, file %t), want %+v", i, got, l.Link.Target(), l.Link.File(), expected[i])
		}
	}
}

// A path inside a web address is part of the address, and addresses that a
// link may not open are plain text.
func TestTextLinksKeepAddressesWholeAndRejectUnsafeSchemes(t *testing.T) {
	for _, text := range []string{"javascript:alert(1)", "file:///etc/passwd", "ftp://example.test/x", "no links here", ""} {
		if links := TextLinks(text); len(links) != 0 {
			t.Errorf("%q linked %+v", text, links)
		}
	}
	links := TextLinks("https://github.com/org/repo/blob/main/tui/ui/link.go#L12")
	if len(links) != 1 || links[0].Link.File() || links[0].Start != 0 {
		t.Fatalf("a path inside an address became its own link: %+v", links)
	}
	if web := WebLinks("see tui/ui/link.go and https://example.test"); len(web) != 1 || web[0].Link.Target() != "https://example.test" {
		t.Fatalf("WebLinks = %+v, want the address only", web)
	}
}

func TestWebLinksAfterLabelAndCoordinates(t *testing.T) {
	for _, target := range []string{"http://example.test/a", "HTTPS://example.test/a", "MaIlTo:team@example.test"} {
		text := "Row0001: file.go:10:2: see " + target
		got := WebLinks(text)
		if len(got) != 1 || got[0].Link.Target() != target || text[got[0].Start:got[0].End] != target {
			t.Errorf("WebLinks(%q) = %+v, want %q", text, got, target)
		}
	}
}

// Brackets that belong to the prose around a reference are not part of it;
// brackets inside a name are.
func TestFileReferencesLeaveProseBracketsOut(t *testing.T) {
	for text, want := range map[string]string{
		"(see tui/ui/link.go:12)":        "tui/ui/link.go:12",
		"(tui/ui/link.go:12 and others)": "tui/ui/link.go:12",
		"[docs/README.md].":              "docs/README.md",
		"in app/(auth)/page.tsx:4 today": "app/(auth)/page.tsx:4",
		"see src/a[b].go)":               "src/a[b].go",
	} {
		links := TextLinks(text)
		if len(links) != 1 || text[links[0].Start:links[0].End] != want {
			t.Errorf("%q linked %+v, want %q", text, links, want)
		}
	}
}
