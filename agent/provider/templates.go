package provider

import (
	"crude/types/jsondoc"
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"sort"
	"strings"

	"crude/types/usertext"

	"golang.org/x/net/http/httpguts"
)

//go:embed templates.json
var templateSeedFS embed.FS

// Template describes request transport, not an account, model, or agent.
// Each account owns one complete connection; embedded templates only seed new accounts.
type Template struct {
	Name        string             `json:"name,omitempty"`
	HelpText    string             `json:"help_text,omitempty"`
	ProviderURL string             `json:"provider_url,omitempty"`
	APIStandard string             `json:"api_standard,omitempty"`
	AuthType    string             `json:"auth_type,omitempty"`
	AuthHeader  string             `json:"auth_header,omitempty"`
	Headers     map[string]string  `json:"headers,omitempty"`
	Dialer      *DialSettings      `json:"dialer,omitempty"`
	Protocol    *ProtocolSettings  `json:"protocol,omitempty"`
	OpenRouter  *OpenRouterRouting `json:"openrouter,omitempty"`
	ExtraBody   jsondoc.Object     `json:"extra_body,omitempty"`
}

// CustomAgentTemplateID is the template of an agent account that runs any
// program which speaks ACP. Like the "custom" template, the user enters the
// address.
const CustomAgentTemplateID = "acp-agent"

const (
	AuthProtocol     = "protocol"
	AuthBearer       = "bearer"
	AuthCustomHeader = "custom-header"
	AuthNone         = "none"
	AuthChatGPT      = "chatgpt"
)

type templateSeed struct {
	KeySite  string   `json:"key_site"`
	ID       string   `json:"id"`
	Template Template `json:"template"`
}

var builtinTemplates, builtinTemplateOrder, builtinKeySites = loadBuiltinTemplates()

func loadBuiltinTemplates() (map[string]Template, []string, map[string]string) {
	data, err := templateSeedFS.ReadFile("templates.json")
	if err != nil {
		panic(fmt.Errorf("provider: read embedded templates: %w", err))
	}
	var seeds []templateSeed
	if err := json.Unmarshal(data, &seeds); err != nil {
		panic(fmt.Errorf("provider: decode embedded templates: %w", err))
	}
	templates := make(map[string]Template, len(seeds))
	order := make([]string, 0, len(seeds))
	sites := make(map[string]string)
	for _, seed := range seeds {
		if !validTemplateID(seed.ID) {
			panic(fmt.Sprintf("provider: invalid embedded template ID %q", seed.ID))
		}
		if _, exists := templates[seed.ID]; exists {
			panic(fmt.Sprintf("provider: duplicate embedded template ID %q", seed.ID))
		}
		if seed.KeySite != "" {
			sites[seed.ID] = seed.KeySite
			seed.Template.HelpText = "API keys: " + seed.KeySite
		}
		templates[seed.ID] = CloneTemplate(seed.Template)
		order = append(order, seed.ID)
	}
	return templates, order, sites
}

// DefaultTemplates returns detached copies of the immutable built-in template
// seed data. It does not read or write user configuration.
func DefaultTemplates() map[string]Template {
	return CloneTemplates(builtinTemplates)
}

// CloneTemplates deep-copies a keyed template set.
func CloneTemplates(src map[string]Template) map[string]Template {
	if src == nil {
		return nil
	}
	out := make(map[string]Template, len(src))
	for id, template := range src {
		out[id] = CloneTemplate(template)
	}
	return out
}

// CloneTemplate deep-copies every mutable template field.
func CloneTemplate(template Template) Template {
	if template.Headers != nil {
		headers := make(map[string]string, len(template.Headers))
		maps.Copy(headers, template.Headers)
		template.Headers = headers
	}
	if template.Dialer != nil {
		dialer := *template.Dialer
		template.Dialer = &dialer
	}
	template.Protocol = cloneProtocolSettings(template.Protocol)
	template.OpenRouter = template.OpenRouter.clone()
	template.ExtraBody = cloneAnyMap(template.ExtraBody)
	return template
}

// CloneAccount returns a detached account and complete connection configuration.
func CloneAccount(account Account) Account {
	if account.OAuth != nil {
		oauth := *account.OAuth
		account.OAuth = &oauth
	}
	account.ModelTiers = account.ModelTiers.Clone()
	account.Connection = CloneTemplate(account.Connection)
	return account
}

// CloneAccounts deep-copies a keyed account set.
func CloneAccounts(src map[string]Account) map[string]Account {
	if src == nil {
		return nil
	}
	out := make(map[string]Account, len(src))
	for id, account := range src {
		out[id] = CloneAccount(account)
	}
	return out
}

func (template Template) StandardForModel(_ string, providerID string) string {
	if template.APIStandard != "" {
		return template.APIStandard
	}
	return DefaultStandardID(providerID)
}

func (template Template) Validate() error {
	if template.OpenRouter != nil {
		if err := template.OpenRouter.Validate(); err != nil {
			return err
		}
		for _, field := range []string{"provider", "model", "models"} {
			if _, exists := template.ExtraBody[field]; exists {
				return usertext.InputError(fmt.Sprintf("Extra JSON already sets %q. Use one source for OpenRouter routing.", field))
			}
		}
	}
	if strings.TrimSpace(template.Name) == "" || strings.ContainsAny(template.Name, "\r\n") {
		return fmt.Errorf("template name is required")
	}
	canonical, ok := canonicalProtocolID(template.APIStandard)
	if !ok {
		return fmt.Errorf("select a supported wire protocol")
	}
	switch canonical {
	case AgentProtocolID:
		if _, err := ParseAgentAddress(template.ProviderURL); err != nil {
			return err
		}
		if template.AuthType != AuthNone {
			return fmt.Errorf("an ACP agent signs in by itself: select no authentication")
		}
	case DrivenProtocolID:
		if _, err := ParseDrivenAddress(template.ProviderURL); err != nil {
			return err
		}
		if template.AuthType != AuthNone {
			return fmt.Errorf("an MCP client uses the account's access key: select no other authentication")
		}
	default:
		if err := ValidateProviderURL(template.ProviderURL); err != nil {
			if IsAgentAddress(template.ProviderURL) {
				return usertext.InputError("Select the Agent Client Protocol to use an acp: agent address.")
			}
			if IsDrivenAddress(template.ProviderURL) {
				return usertext.InputError("Select MCP client to use an mcp: server address.")
			}
			return err
		}
	}
	if ps := template.Protocol; ps != nil && ps.Compaction != "" && ps.Compaction != CompactionProviderFirst && ps.Compaction != CompactionProviderOnly && ps.Compaction != CompactionErrandOnly {
		return fmt.Errorf("select a supported compaction method")
	}
	switch template.AuthType {
	case AuthProtocol, AuthBearer, AuthNone:
	case AuthCustomHeader:
		if !httpguts.ValidHeaderFieldName(template.AuthHeader) {
			return fmt.Errorf("enter a valid API-key header name")
		}
	case AuthChatGPT:
		if template.APIStandard != "codex" {
			return fmt.Errorf("ChatGPT authentication requires the Codex wire protocol")
		}
	default:
		return fmt.Errorf("select a supported authentication type")
	}
	names := make([]string, 0, len(template.Headers))
	for name := range template.Headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if problem := headerSendProblem(name, template.Headers[name], template.AuthType, template.AuthHeader); problem != "" {
			return fmt.Errorf("%s", problem)
		}
	}
	if template.Dialer != nil {
		if err := template.Dialer.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// ValidateProviderURL is the endpoint rule for both the form and the connection.
// Its messages never echo a URL that might contain credentials.
func ValidateProviderURL(value string) error {
	parsed, err := url.Parse(value)
	switch {
	case err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "":
		return usertext.InputError("Enter a full URL that starts with https:// or http://.")
	case parsed.User != nil:
		return usertext.InputError("Remove the user name and password from the URL.")
	case parsed.Fragment != "":
		return usertext.InputError("Remove the part of the URL that starts with #.")
	}
	return nil
}

// transportHeaders are set by Crude's HTTP client for every request; an extra
// header with one of these names would corrupt the request.
var transportHeaders = []string{"Connection", "Content-Length", "Content-Type", "Host", "Transfer-Encoding"}

// ExtraHeaderProblem reports, in one sentence for the user, why an extra
// request header cannot be sent, or "" when it can. authType and authHeader
// name the account's own credential header, which an extra header must not
// replace. Settings validation and Template.Validate share this rule, so the
// editor never accepts a header that the request would reject.
func ExtraHeaderProblem(name, value, authType, authHeader string) string {
	switch {
	case name == "":
		return "Enter a name for each header."
	case httpguts.ValidHeaderFieldName(name) && strings.TrimSpace(value) == "":
		return fmt.Sprintf("Enter a value for %s.", name)
	}
	if problem := headerSendProblem(name, value, authType, authHeader); problem != "" {
		return problem
	}
	for _, reserved := range transportHeaders {
		if strings.EqualFold(name, reserved) {
			return fmt.Sprintf("Crude sets %s itself. Remove this header.", reserved)
		}
	}
	return ""
}

// headerSendProblem is the part of the rule that a saved account must also
// pass before Crude sends a request: a name or value that HTTP cannot carry,
// or a credential outside the account's credentials. Stricter editor checks
// never stop an account that was already saved.
func headerSendProblem(name, value, authType, authHeader string) string {
	if problem := HeaderNameProblem(name); problem != "" {
		return problem
	}
	switch {
	case !httpguts.ValidHeaderFieldValue(value):
		return fmt.Sprintf("The value of %s contains a character that a header cannot carry.", name)
	case strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "x-api-key") ||
		authType == AuthCustomHeader && strings.EqualFold(name, authHeader):
		return fmt.Sprintf("Put credentials in API key, not in %s.", name)
	}
	return ""
}

// ExtraHeadersProblem checks an ordered header list, as typed, with the same
// rule as ExtraHeaderProblem, and also finds a name entered twice: request
// header names ignore case, so only one of them could be sent.
func ExtraHeadersProblem(names, values []string, authType, authHeader string) string {
	seen := make(map[string]bool, len(names))
	for i, name := range names {
		if problem := ExtraHeaderProblem(name, values[i], authType, authHeader); problem != "" {
			return problem
		}
		if seen[strings.ToLower(name)] {
			return duplicateHeaderProblem(name)
		}
		seen[strings.ToLower(name)] = true
	}
	return ""
}

// HeaderNameProblem reports why name cannot be an HTTP request header name,
// or "" when it can.
func HeaderNameProblem(name string) string {
	if !httpguts.ValidHeaderFieldName(name) {
		return fmt.Sprintf("%q is not a valid header name. Use letters, digits and hyphens.", name)
	}
	return ""
}

func duplicateHeaderProblem(name string) string {
	return fmt.Sprintf("%s is in the list twice. Keep one.", name)
}

func (template Template) Apply(provider *Provider) error {
	if err := template.Validate(); err != nil {
		return err
	}
	return template.apply(provider)
}

func (template Template) apply(provider *Provider) error {
	if provider == nil {
		return fmt.Errorf("provider: cannot apply a template to nil")
	}
	canonical, ok := canonicalProtocolID(template.APIStandard)
	if !ok {
		return fmt.Errorf("provider: unknown wire protocol %q", template.APIStandard)
	}
	provider.BaseURL, provider.Name = template.ProviderURL, template.Name
	provider.StandardName = canonical
	provider.authType = template.AuthType
	provider.authHeader = template.AuthHeader
	provider.headers = maps.Clone(template.Headers)
	provider.openRouter = template.OpenRouter.clone()
	if template.Dialer != nil {
		provider.SetDialSettings(*template.Dialer)
	} else {
		provider.SetDialSettings(DialSettings{})
	}
	provider.SetProtocolSettings(template.Protocol)
	provider.SetExtraBody(template.ExtraBody)
	return nil
}

func validTemplateID(id string) bool {
	if id == "" || strings.TrimSpace(id) != id {
		return false
	}
	for i, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (i > 0 && (r == '-' || r == '_')) {
			continue
		}
		return false
	}
	return true
}

// Preset remains a presentation adapter for existing callers. Its values are
// derived exclusively from the embedded editable-template seed.
type Preset struct {
	KeySite    string // Credential portal for an API-key wizard choice.
	ID         string
	Name       string
	BaseURL    string
	HelpText   string
	StandardID string
	ExtraBody  map[string]any
}

func PresetList() []Preset {
	presets := make([]Preset, 0, len(builtinTemplateOrder))
	for _, id := range builtinTemplateOrder {
		preset := LookupPreset(id)
		presets = append(presets, *preset)
	}
	return presets
}

// LookupPreset returns a built-in provider preset by id, or nil when the id is unknown.
func LookupPreset(id string) *Preset {
	template, ok := builtinTemplates[id]
	if !ok {
		return nil
	}
	return &Preset{
		ID: id, Name: template.Name, BaseURL: template.ProviderURL, KeySite: builtinKeySites[id],
		HelpText: template.HelpText, StandardID: template.APIStandard,
		ExtraBody: cloneAnyMap(template.ExtraBody),
	}
}

func PresetNames() []string {
	names := make([]string, 0, len(builtinTemplateOrder))
	for _, id := range builtinTemplateOrder {
		names = append(names, builtinTemplates[id].Name)
	}
	return names
}

func PresetIDs() []string {
	return append([]string(nil), builtinTemplateOrder...)
}

// TemplateIDs returns all configured IDs in stable sorted order.
func TemplateIDs(templates map[string]Template) []string {
	ids := make([]string, 0, len(templates))
	for id := range templates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
