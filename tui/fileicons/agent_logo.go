package fileicons

import "strings"

// agentLogos are the logos in Crude RTL, in the order of LOGOS in
// scripts/build_rtl_font.py. Each logo is two cells wide: the glyph of a cell
// is crudeLogo + place*2 + cell.
var agentLogos = [...]string{
	"claude", "openai", "codex", "gemini", "antigravity", "kimi", "opencode", "cursor",
	"githubcopilot", "goose", "amp", "qwen", "cline", "junie", "kilocode", "kiro",
	"devin", "mistral", "auggie", "factory-droid", "openrouter", "anthropic", "deepseek",
	"ollama", "xai", "minimax", "groq", "zai", "alibaba", "crude", "crude-half",
}

const (
	crudeLogo     rune = 0x10D000
	crudeLogoLast      = crudeLogo + rune(len(agentLogos))*2 - 1
)

// logoNames are the providers and agents whose name is not the one of their
// logo.
var logoNames = map[string]string{
	"chatgpt": "openai", "openai-chat": "openai", "google": "gemini",
	"github-copilot": "githubcopilot", "github-copilot-cli": "githubcopilot",
	"kimi-code": "kimi", "kilo": "kilocode", "qwen-code": "qwen", "mistral-vibe": "mistral",
	"ollama-cloud": "ollama", "grok-build": "xai", "glm-acp-agent": "zai", "minimax-code": "minimax",
}

// AgentLogo returns the logo of a provider or of an agent of the ACP registry,
// two cells wide, or "" when Crude RTL has none for it.
func AgentLogo(name string) string {
	name = strings.TrimPrefix(name, "acp-")
	if other, ok := logoNames[name]; ok {
		name = other
	}
	name = strings.TrimSuffix(name, "-acp")
	for place, logo := range agentLogos {
		if logo == name {
			left := crudeLogo + rune(place)*2
			return string([]rune{left, left + 1})
		}
	}
	return ""
}
