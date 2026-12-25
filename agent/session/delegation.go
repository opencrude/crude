package session

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
)

type delegationOwnerKey struct{}
type delegationOwner struct {
	id         string
	generation uint64
}

func withDelegationOwner(ctx context.Context, id string, generation uint64) context.Context {
	return context.WithValue(ctx, delegationOwnerKey{}, delegationOwner{id: id, generation: generation})
}

func orchestratorTools(enabled bool) []tools.ToolDef {
	_ = enabled
	return turnloop.ApplyOrchestratorOverrides(turnloop.FilterTools(tools.AgentTools, nil, nil, "", false))
}

func configuredOrchestratorTools(cfg *Config, enabled bool, p *provider.Provider, model string) []tools.ToolDef {
	category := cfg.ActiveDefaultCategory()
	definitions := append(orchestratorTools(enabled), tools.GoalTools...)
	definitions = append(definitions, tools.OpenPlanInvestigationTool)
	definitions = turnloop.FilterToolsForModel(definitions, category.AllowedTools, category.DeniedTools, "", false, p.ToolModel(model))
	return turnloop.WithReply(definitions, cfg.workMessages(), replyModel(p, model), category.DeniedTools)
}

// replyModel is the model whose text can be hidden. An agent program shows
// only a short summary of that text, so its model counts too. An app that
// drives Crude talks to its user in its own window.
func replyModel(p *provider.Provider, model string) string {
	if p != nil && p.StandardName == provider.DrivenProtocolID {
		return ""
	}
	return model
}

func (c *Config) workMessages() string {
	if c == nil {
		return ""
	}
	return c.Agents.WorkMessages
}

// childTools are the tools of a sub-agent for its current model and settings.
func (s *Session) childTools(spec turnloop.SubAgentSpec, p *provider.Provider, model string) []tools.ToolDef {
	toolModel := p.ToolModel(model)
	definitions := tools.ForModel(turnloop.FilterToolsForModel(tools.AgentTools, spec.AllowedTools, spec.DeniedTools, spec.Category, true, toolModel), toolModel)
	s.mu.Lock()
	choice := s.cfg.workMessages()
	s.mu.Unlock()
	return turnloop.WithReply(definitions, choice, replyModel(p, model), spec.DeniedTools)
}

// childCoordinationTools are a child's channel back to its parent: report the
// result, read the artifacts it was handed, and ask when blocked. Narrowing a
// child's task tools never removes them; only an explicit deny does (and
// denying publish_report is rejected at admission). Children once received
// artifact IDs they could not read and reported themselves blocked.
var childCoordinationTools = []string{"publish_report", "artifact_read", "agent_send"}

// keepChildCoordinationTools adds the coordination tools to an explicit
// allow-list unless the parent or profile denied them.
func keepChildCoordinationTools(spec *turnloop.SubAgentSpec) {
	if len(spec.AllowedTools) == 0 {
		return
	}
	for _, name := range childCoordinationTools {
		if !slices.Contains(spec.AllowedTools, name) && !slices.Contains(spec.DeniedTools, name) {
			spec.AllowedTools = append(spec.AllowedTools, name)
		}
	}
}

func constrainConfiguredTools(spec *turnloop.SubAgentSpec, allowed, denied []string) {
	spec.DeniedTools = append(spec.DeniedTools, denied...)
	if len(allowed) > 0 {
		definitions := append(append([]tools.ToolDef(nil), tools.AgentTools...), tools.CollaborationTools...)
		for _, tool := range definitions {
			if slices.Contains(childCoordinationTools, tool.Function.Name) {
				continue
			}
			if !slices.Contains(allowed, tool.Function.Name) {
				spec.DeniedTools = append(spec.DeniedTools, tool.Function.Name)
			}
		}
	}
}

func validateChildReportPermission(spec turnloop.SubAgentSpec) error {
	if slices.Contains(spec.DeniedTools, "publish_report") {
		return fmt.Errorf("child role/profile explicitly denies required publish_report; enable reporting in Agents > Tool Access before launching")
	}
	return nil
}

func agentProfileCatalog(cfg *Config) string {
	if cfg == nil || len(cfg.Agents.AgentProfiles) == 0 {
		return ""
	}
	keys := make([]string, 0, len(cfg.Agents.AgentProfiles))
	for key := range cfg.Agents.AgentProfiles {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var profiles []rootprompt.AgentProfile
	for _, name := range keys {
		p := cfg.Agents.AgentProfiles[name]
		if p.Category != CategoryResearcher && p.Category != CategoryCrafter && p.Category != CategoryErrand {
			continue // Root/background profiles are not child-launch choices.
		}
		if p.Enabled != nil && !*p.Enabled {
			continue
		}
		if role := cfg.CategoryConfig(p.Category); role.Enabled != nil && !*role.Enabled {
			continue
		}
		profiles = append(profiles, rootprompt.AgentProfile{Name: name, Role: p.Category, Description: p.Description})
	}
	return rootprompt.AgentProfileCatalog(profiles)
}

func delegationDisabledResult() tools.ToolResult {
	content, _ := json.Marshal(map[string]string{"status": "disabled_by_user", "reason": "user_disabled_multi_agent", "message": rootprompt.DelegationDisabledNotice()})
	return tools.ToolResult{Content: string(content)}
}

// Settings serialize changes with launch admission. Notices are delivered as
// runtime context at the next model request, never fabricated user messages or
// failed-child results. No idle model request is needed just for a toggle.
func (s *Session) recordDelegationChange(before, after bool) {
	if before == after {
		return
	}
	s.delegationNoticeMu.Lock()
	defer s.delegationNoticeMu.Unlock()
	text := rootprompt.DelegationDisabledNotice()
	if after {
		text = rootprompt.DelegationEnabledNotice()
	}
	notice := provider.NewTextMessage("user", text)
	notice.Origin = provider.OriginRuntimeContext
	notice.Visibility = provider.VisibilityContextOnly
	notice.InternalID = fmt.Sprintf("delegation-setting-%d", time.Now().UnixNano())
	s.delegationNotices = append(s.delegationNotices, notice)
}

func (s *Session) takeDelegationNotices() []provider.ChatMessage {
	s.delegationNoticeMu.Lock()
	defer s.delegationNoticeMu.Unlock()
	notices := s.delegationNotices
	s.delegationNotices = nil
	return notices
}
