package chatprojection

import (
	"strings"
	"testing"

	"crude/tui/rendering"
	"crude/tui/theme"
)

func TestPlainAlphabeticBodyAvoidsMarkdownWithoutChangingRichMarkup(test *testing.T) {
	renderer := rendering.MakeMdRenderer(80, theme.DefaultDark())
	for _, text := range []string{"Plain body", "animated stable body"} {
		if _, markdown := renderMarkdown(text, renderer); markdown {
			test.Fatal("plain words still allocate a Markdown render")
		}
	}
	for _, text := range []string{"# Heading", "**bold**", "`code`", "one\ntwo", "https://example.test", "    indented code"} {
		if _, markdown := renderMarkdown(text, renderer); !markdown {
			test.Fatalf("rich semantics skipped for %q", text)
		}
	}
}

func renderMarkdown(content string, mdRenderer *rendering.MarkdownRenderer) (string, bool) {
	if mdRenderer == nil {
		return "", false
	}
	content = presentPlan(content, true)
	if plainMarkdown(content) {
		return "", false
	}
	r, err := mdRenderer.Render(content)
	if err != nil {
		return "", false
	}
	r = strings.TrimPrefix(r, "\n")
	return strings.TrimRight(r, "\n"), true
}
