package turnloop

import (
	"context"
	"encoding/json"
	"fmt"

	"crude/agent/provider"
	"crude/agent/safety"
	"crude/types/conversation"
)

func (a *Agent) canOfferCodexVideo(responses <-chan conversation.BlockResponse) bool {
	return responses != nil && a.Depth == 0 && a.PlanInvestigation == nil && a.Provider.ProtocolID() == "codex" &&
		a.Policy.IsAllowed(safety.OpRead) && a.Policy.IsAllowed(safety.OpCreate) &&
		a.MediaReadPolicy.AllowsCodexVideo() &&
		(a.FilteredTools == nil || findToolDef("read_file", a.FilteredTools) != nil)
}

// Only the human question resolver supplies HumanAnswers. Generic permission
// grants, Auto Review, YOLO and agent/external answers cannot authorize uploads.
func (a *Agent) confirmCodexVideo(ctx context.Context, call provider.ToolCall, clip provider.ContentPart, emit func(AgentEvent), responses <-chan conversation.BlockResponse) bool {
	if !a.canOfferCodexVideo(responses) || ctx.Err() != nil || call.InternalID == "" {
		return false
	}
	const allow = "Upload to OpenAI"
	id := call.InternalID + ":video"
	prompt := fmt.Sprintf("Upload the entire recording %q (%d bytes) to OpenAI for Codex Video Understanding? "+
		"This includes any sound. OpenAI may keep a copy. This choice applies only to this recording in this turn.", clip.Filename, len(clip.Data))
	questions, _ := json.Marshal([]normalizedQuestion{{Header: "Video upload", Question: prompt, Options: []string{"Keep local", allow}}})
	emit(AgentEvent{Type: "blocking", Data: map[string]any{
		"block_id": id, "operation": "questions", "tool": call.Function.Name, "questions_json": string(questions),
	}})
	answer, ok := waitForBlockResponse(ctx, responses, id)
	emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": id}})
	if !ok || ctx.Err() != nil || answer.Outcome != conversation.BlockAnswered || answer.AttributionKind != "" || answer.HumanAnswers[0] != allow {
		emitPermissionDecision(emit, call, "deny")
		return false
	}
	emitPermissionDecision(emit, call, "allow")
	return true
}
