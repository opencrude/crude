package fileicons

import "strings"

// agentLogos are the logos in Crude RTL, in the order of LOGOS in
// scripts/build_rtl_font.py. Each logo is two cells wide: the glyph of a cell
// is crudeLogo + place*2 + cell.
var agentLogos = [...]string{
	"claude", "openai", "codex", "gemini", "antigravity", "kimi", "opencode", "cursor",
	"githubcopilot", "goose", "amp", "qwen", "cline", "junie", "kilocode", "kiro",
	"devin", "mistral", "auggie", "factory-droid", "openrouter", "anthropic", "deepseek",
	"ollama", "xai", "minimax", "groq", "zai", "alibaba", "crude", "crude-half", "chat",
}

const (
	crudeLogo     rune = 0x10D000
	crudeLogoLast      = crudeLogo + rune(len(agentLogos))*2 - 1
	// The same logos with an arrow in the corner, in the same order.
	crudeAway     rune = 0x10D100
	crudeAwayLast      = crudeAway + crudeLogoLast - crudeLogo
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

// AwayLogo returns the variant of a logo that says that its chat began in
// another program: the logo with a tilted arrow in the corner. It is "" when
// icon is not a logo of this package.
func AwayLogo(icon string) string {
	cells := []rune(icon)
	if len(cells) != 2 || cells[0] < crudeLogo || cells[1] > crudeLogoLast {
		return ""
	}
	return string([]rune{cells[0] + crudeAway - crudeLogo, cells[1] + crudeAway - crudeLogo})
}

// modelMakers are the starts of model names and the logo of who makes them.
// A name that starts with a longer entry stands before the shorter one.
var modelMakers = [...]struct{ start, logo string }{
	{"claude", "claude"}, {"gpt", "openai"}, {"chatgpt", "openai"}, {"codex", "codex"}, {"o1", "openai"}, {"o3", "openai"}, {"o4", "openai"},
	{"gemini", "gemini"}, {"gemma", "gemini"}, {"kimi", "kimi"}, {"moonshot", "kimi"}, {"qwen", "qwen"}, {"qwq", "qwen"},
	{"deepseek", "deepseek"}, {"grok", "xai"}, {"mistral", "mistral"}, {"mixtral", "mistral"}, {"codestral", "mistral"}, {"devstral", "mistral"},
	{"magistral", "mistral"}, {"ministral", "mistral"}, {"glm", "zai"}, {"minimax", "minimax"}, {"abab", "minimax"},
}

// ModelLogo returns the logo of the maker of a model, two cells wide, or "". A
// gateway puts its own names before the one of the model, such as
// anthropic/claude-sonnet.
func ModelLogo(model string) string {
	model = strings.ToLower(model[strings.LastIndexByte(model, '/')+1:])
	for _, maker := range modelMakers {
		if strings.HasPrefix(model, maker.start) {
			return AgentLogo(maker.logo)
		}
	}
	return ""
}
