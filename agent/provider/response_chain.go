package provider

import "crude/internal/logger"

// A gateway can accept previous_response_id, answer with success and drop the
// conversation behind it. The model then sees a tool result with no request,
// and Crude sees an ordinary reply. Only the billed input shows the difference:
// a reply that knows the conversation read at least as much as the reply before
// it. Crude sends whole conversations until one such reply proves the scope.

// keptChain and droppedChain are the keys of what a reply showed about its
// scope. They share the store and the lifetime of the scope's learned limits.
func keptChain(scope string) string    { return "kept-chain/" + scope }
func droppedChain(scope string) string { return "dropped-chain/" + scope }

// ProveChain records what a continued reply showed about its scope.
func ProveChain(scope string, kept bool) {
	key := droppedChain(scope)
	if kept {
		key = keptChain(scope)
	}
	err := RecordResponseMediaReplayLimitation(key)
	logIf(func(lg *logger.Logger) {
		if err != nil {
			lg.Warn("RESPONSES", "chain_proof_save_failed", "error", err.Error())
		}
		if !kept {
			lg.Warn("RESPONSES", "chain_dropped", "scope", scope[:min(len(scope), 12)])
		}
	})
}

// watchChain is the floor of a delta that an earlier reply already allows. A
// gateway can change behind its address, so each reply is still checked. It is
// too late to discard this one, but the next request is whole again.
func watchChain(req *ChatRequest) int {
	plan := PlanResponseContinuation(req)
	if plan.PreviousResponseID == "" || plan.Floor > 0 {
		return 0
	}
	return chainFloor(req, plan.Start-1)
}

func toolTokens(req *ChatRequest) int {
	total := 0
	for _, tool := range req.Tools {
		total += EstimateTokens(tool.Function.Name+tool.Function.Description+string(tool.Function.Parameters), req.Model)
	}
	return total
}

// chainFloor is the least input that the reply to a delta reports when the
// service still has the conversation. It is zero when the report would not
// show the difference: the service omits or trims what it counts, the tools
// changed, or the delta alone could be as large.
func chainFloor(req *ChatRequest, anchor int) int {
	previous, tools := req.Messages[anchor].ResponseReference.InputTokens, toolTokens(req)
	if previous <= 0 || tools != req.Messages[anchor].ResponseReference.ToolTokens {
		return 0
	}
	// A new user message lets the service drop the reasoning of the tool calls
	// before it, and the input shrinks although nothing is lost.
	if anchor == 0 || req.Messages[anchor-1].Role != "user" {
		for _, message := range req.Messages[anchor+1:] {
			if message.Role != "tool" {
				return 0
			}
		}
	}
	// The previous report corrects the estimate for this model's tokenizer.
	estimated := max(1, tools+EstimateMessagesTotal(req.Messages[:anchor], req.Model))
	delta := EstimateMessagesTotal(req.Messages[anchor+1:], req.Model)
	alone := (tools*5/4 + delta*2) * previous / estimated
	if alone >= previous || delta*2 >= previous {
		return 0
	}
	return previous
}
