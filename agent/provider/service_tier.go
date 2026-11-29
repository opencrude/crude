package provider

import (
	"slices"
	"strings"
)

// Role-level service tiers. Each maps to the protocol's own tier names, in
// preference order.
var serviceTierAliases = map[string][]string{
	"standard":  {"default", "standard_only", "standard"},
	"fast":      {"fast", "priority"},
	"ultrafast": {"ultrafast"},
	"flex":      {"flex"},
	// Priority is the earlier name of Fast (OpenAI renamed Priority
	// processing to Fast mode on 2026-07-30; Gemini still calls it
	// priority). A saved Priority choice sends wherever Fast does.
	"priority": {"priority", "fast"},
}

// serviceTierOrder resolves native names: Fast precedes Priority, so both
// native names read as Fast.
var serviceTierOrder = []string{"standard", "fast", "ultrafast", "flex", "priority"}

// ServiceTierChoices are the role-level speeds that settings, commands and
// self control offer as new choices. Priority remains a valid saved value but
// is not offered beside Fast, because it is the same speed.
func ServiceTierChoices() []string {
	return []string{"standard", "fast", "ultrafast", "flex"}
}

// ServiceTierChoicesFor lists the role-level tiers that a protocol offering
// the given native tiers can send, in ServiceTierChoices order.
func ServiceTierChoicesFor(offered []string) []string {
	var out []string
	for _, tier := range ServiceTierChoices() {
		if ServiceTierOffered(offered, tier) {
			out = append(out, tier)
		}
	}
	return out
}

// ServiceTierOffered reports whether a protocol offering the given native
// tiers can send the role-level tier.
func ServiceTierOffered(offered []string, tier string) bool {
	return NativeServiceTier(offered, tier) != ""
}

// SpeedChoices lists the role-level speeds to offer for an account whose
// protocol offers the native tiers; known=false offers every choice. A saved
// tier outside that list is reported by the speed it sends (a saved Priority
// sends Fast), or "" when the account cannot send it.
func SpeedChoices(native []string, known bool, current string) (choices []string, currentSends string) {
	choices = ServiceTierChoices()
	if known {
		choices = ServiceTierChoicesFor(native)
	}
	aliases := serviceTierAliases[current]
	if current == "" || slices.Contains(choices, current) || len(aliases) == 0 || known && !ServiceTierOffered(native, current) {
		return choices, ""
	}
	return choices, RoleServiceTier(aliases[0])
}

// AccountServiceTiers returns the native tiers that the account's protocol
// offers. ok is false when the protocol is unknown, so callers do not guess.
func AccountServiceTiers(account Account) (tiers []string, ok bool) {
	id := account.Connection.APIStandard
	if id == "" {
		id = DefaultStandardID(account.ProviderID)
	}
	protocol, ok := ProtocolByID(id)
	if !ok || protocol == nil {
		return nil, false
	}
	return protocol.Info().Options.ServiceTiers, true
}

// RoleServiceTier names the role-level tier that a protocol-native tier
// serves, using the same alias table as requests: "priority" is Fast and
// "default" is Standard. A tier without a role-level name, such as "auto"
// (the provider project's own default), returns "".
func RoleServiceTier(native string) string {
	native = strings.ToLower(strings.TrimSpace(native))
	if native == "" {
		return ""
	}
	for _, tier := range serviceTierOrder {
		if slices.Contains(serviceTierAliases[tier], native) {
			return tier
		}
	}
	return ""
}

// NativeServiceTier is the protocol-native name that a role-level tier sends
// when the protocol offers the given tiers, or "".
func NativeServiceTier(offered []string, tier string) string {
	for _, candidate := range serviceTierAliases[tier] {
		if slices.Contains(offered, candidate) {
			return candidate
		}
	}
	return ""
}

// serviceTierForRole uses the same protocol mapping for request configuration
// and for projections that explain whether a role's choice can be sent.
func (p *Provider) serviceTierForRole(tier string) string {
	if p == nil || tier == "" {
		return ""
	}
	protocol := p.Protocol()
	if protocol == nil {
		return ""
	}
	return NativeServiceTier(protocol.Info().Options.ServiceTiers, tier)
}

// SupportsServiceTier reports whether a role's tier maps to this protocol.
func (p *Provider) SupportsServiceTier(tier string) bool {
	return p.serviceTierForRole(tier) != ""
}

// SetServiceTier applies a role's processing tier over the account's when the
// connection's protocol offers it. An empty, unknown or unsupported tier
// leaves the account setting in effect, so a role choice never breaks a
// request to a backend without tiers.
func (p *Provider) SetServiceTier(tier string) {
	candidate := p.serviceTierForRole(tier)
	if candidate == "" {
		return
	}
	settings := ProtocolSettings{}
	if p.protocolSettings != nil {
		settings = *cloneProtocolSettings(p.protocolSettings)
	}
	settings.ServiceTier = candidate
	p.protocolSettings = &settings
}
