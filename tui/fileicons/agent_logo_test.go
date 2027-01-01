package fileicons

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/image/font/sfnt"
)

// The font, its builder and this table must agree on the place of each logo.
func TestLogosAreInTheFont(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "build_rtl_font.py"))
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?s)\nLOGOS = \((.*?)\n\)`).FindSubmatch(script)
	if list == nil {
		t.Fatal("the builder has no LOGOS")
	}
	var names []string
	for _, name := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(list[1], -1) {
		names = append(names, string(name[1]))
	}
	if got := strings.Join(agentLogos[:], " "); got != strings.Join(names, " ") {
		t.Fatalf("the builder has\n%s\nand this package has\n%s", strings.Join(names, " "), got)
	}
	for _, style := range []string{"Regular", "Bold"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "assets", "fonts", "CrudeRTL-"+style+".ttf"))
		if err != nil {
			t.Fatal(err)
		}
		font, err := sfnt.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		var buf sfnt.Buffer
		for _, name := range names {
			for _, r := range AgentLogo(name) + AwayLogo(AgentLogo(name)) {
				if index, err := font.GlyphIndex(&buf, r); err != nil || index == 0 {
					t.Errorf("%s has no %s at %U: %v", style, name, r, err)
				}
			}
		}
	}
}

func TestLogoOfAProvider(t *testing.T) {
	for name, logo := range map[string]string{
		"acp-claude-acp": "claude", "claude-acp": "claude", "acp-codex-acp": "codex", "chatgpt": "openai",
		"acp-github-copilot-cli": "githubcopilot", "acp-factory-droid": "factory-droid", "openrouter": "openrouter",
	} {
		if got := AgentLogo(name); got == "" || got != AgentLogo(logo) {
			t.Errorf("%s has the logo %q", name, got)
		}
	}
	if got := AgentLogo("custom"); got != "" {
		t.Errorf("an unknown provider has the logo %q", got)
	}
	for _, icon := range []string{"", "x", "\U000f06a9", AwayLogo(AgentLogo("claude"))} {
		if got := AwayLogo(icon); got != "" {
			t.Errorf("%q is not a logo and has the variant %q", icon, got)
		}
	}
}
