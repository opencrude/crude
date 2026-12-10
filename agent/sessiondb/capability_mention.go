package sessiondb

import (
	"encoding/json"
	"errors"
	"strings"

	"crude/types/capability"
)

const (
	// KindSkillMention names an installed skill; it does not store instructions.
	KindSkillMention Kind = "skill_mention"
	// KindMCPServerMention names a configured server, not a tool or resource.
	KindMCPServerMention Kind = "mcp_server_mention"
)

// IsCapabilityMention separates registration references from captured content.
func (k Kind) IsCapabilityMention() bool {
	return k == KindSkillMention || k == KindMCPServerMention
}

// CapabilityMention decodes the typed payload of a retained reference. The
// reference content column holds only the registration's identity and revision.
func (r Reference) CapabilityMention() (capability.MentionTarget, error) {
	var target capability.MentionTarget
	if !r.Kind.IsCapabilityMention() || len(r.Content) > 2048 ||
		json.Unmarshal([]byte(r.Content), &target) != nil || !target.Valid() ||
		(r.Kind == KindSkillMention) != (target.Kind == capability.KindSkill) {
		return capability.MentionTarget{}, errors.New("invalid capability mention")
	}
	return target, nil
}

// NewCapabilityMention creates an attachment request without loading the target.
func NewCapabilityMention(target capability.MentionTarget, name string) (CreateRequest, error) {
	if !target.Valid() {
		return CreateRequest{}, errors.New("select an exact installed skill or configured MCP server")
	}
	kind, suffix := KindMCPServerMention, "MCP"
	if target.Kind == capability.KindSkill {
		kind, suffix = KindSkillMention, "Skill"
	}
	if strings.TrimSpace(name) == "" {
		name = target.ID
	}
	label := NamedReferenceLabel(strings.NewReplacer("/", "-", "\\", "-").Replace(name) + " · " + suffix)
	raw, err := json.Marshal(target)
	return CreateRequest{Kind: kind, Title: name, Label: label, Content: string(raw), Inline: true}, err
}
