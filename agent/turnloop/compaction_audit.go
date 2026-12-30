package turnloop

import (
	"encoding/json"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/types/accounting"
)

func auditJSON(audit accounting.CompactionAudit) string {
	data, _ := json.Marshal(audit) // Only strings and integers.
	return string(data)
}

// Measure the actual replacement after the last guidance and runtime refresh.
// Use the same canonical accounting as admission, including opaque checkpoints
// and attachments. Only the owner's final handoff contains the command list.
func checkpointAudit(audit accounting.CompactionAudit, system provider.ChatMessage, messages []provider.ChatMessage, tools []provider.ToolDef, model string) accounting.CompactionAudit {
	audit.SystemTokens = provider.EstimateMessageTokens(system, model)
	audit.ToolTokens = estimateCanonicalRequest(nil, tools, model)
	for i, m := range messages {
		n := provider.EstimateMessageTokens(m, model)
		switch {
		case i == 0 || m.Origin == provider.OriginCheckpointNote:
			audit.SummaryTokens += n
		case m.WorkRecord != nil:
			audit.WorkTokens += n
		case len(m.AnsweredRequests) != 0:
			audit.AnsweredTokens += n
		case i == len(messages)-1 && m.Origin == provider.OriginRuntimeContext:
			audit.RuntimeTokens = n
			var state struct {
				Commands json.RawMessage `json:"async_commands"`
				Settled  int             `json:"settled_commands"`
			}
			if json.Unmarshal([]byte(rootprompt.ReadLiveState(m.ContentString())), &state) == nil {
				audit.SettledCommands = state.Settled
				if len(state.Commands) > 2 {
					audit.CommandTokens = provider.EstimateTokens(string(state.Commands), model)
				}
			}
		default:
			// Includes the pending request's captured reference bundles.
			audit.PendingTokens += n
		}
	}
	return audit
}

func standaloneDecision(trigger string, percent, before int) accounting.CompactionAudit {
	reason := "requested with /compact"
	if trigger == CompactionTriggerLoopEnd {
		reason = "Errand finished its work"
	}
	return accounting.CompactionAudit{Reason: reason, ConfiguredPercent: percent, DecisionTokens: before}
}
