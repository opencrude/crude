package turnloop

import (
	"context"
	"errors"
	"slices"

	"crude/agent/provider"
	"crude/types/conversation"
	"crude/types/setting"
)

// CompactionTriggerHandoff marks the Errand checkpoint written before another
// model or account continues a context, when the user chose to compact it.
const CompactionTriggerHandoff = "model_change"

// errHandoffNeedsErrand stops a model change that no checkpoint writer may
// complete. The destination must not read the old history, and the previous
// model is no longer the agent's selection.
var errHandoffNeedsErrand = errors.New("errand cannot write the checkpoint the new model needs. Check the account and model in Errand settings, then continue")

// errHandoffWindowUnknown stops a model change whose destination has no known
// context window: no checkpoint can be sized for it.
var errHandoffWindowUnknown = errors.New("the new model's context window is unknown, so its checkpoint cannot be sized. Set the context window in the agent's settings, then continue")

// contextProducer returns the route that wrote the latest model output after
// the latest checkpoint. ok is false before any output, right after a
// checkpoint, and for output saved before routes were recorded.
func contextProducer(msgs []provider.ChatMessage) (scope, account, model string, ok bool) {
	for _, m := range slices.Backward(msgs) {
		if m.Origin == provider.OriginCheckpoint {
			return "", "", "", false
		}
		if m.Role != "assistant" {
			continue
		}
		if m.ReplayScope == "" || m.ReplaySourceModel == "" {
			return "", "", "", false
		}
		return m.ReplayScope, m.ReplayAccount, m.ReplaySourceModel, true
	}
	return "", "", "", false
}

// NeedsHandoff reports whether connection and model would continue a context
// that another model, account or wire wrote. The context itself is the
// durable record, so a restart or Continue detects the handoff again.
func NeedsHandoff(msgs []provider.ChatMessage, connection *provider.Provider, model string) bool {
	if connection == nil {
		return false
	}
	scope, account, producer, ok := contextProducer(msgs)
	if !ok {
		return false
	}
	return scope != connection.ReplayScope() || producer != model || account != "" && account != connection.AccountID
}

var errHandoffPaused = errors.New("model switch paused. Continue to choose how to send the context")
var errHandoffContextTooLarge = errors.New("the context does not fit the new model. Choose a larger model, or select Compact in Application settings > General. Then continue")

// askModelSwitch blocks only this request boundary. A result is accepted only
// for this request, and only from a human decision path.
func (a *Agent) askModelSwitch(ctx context.Context, emit func(AgentEvent), responses <-chan conversation.BlockResponse) setting.ModelSwitchMode {
	if responses == nil {
		return setting.ModelSwitchAsk
	}
	id := provider.NewMessageID()
	drainStaleBlockResponses(responses)
	emit(AgentEvent{Type: "blocking", Data: map[string]string{
		"block_id": id, "operation": conversation.ModelSwitchOperation, "target": a.Model,
	}})
	response, ok := waitForBlockResponse(ctx, responses, id)
	emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": id}})
	if ok && ctx.Err() == nil && response.Outcome == conversation.BlockAnswered && response.AttributionKind != "agent" && response.AttributionKind != "external" {
		switch response.Value {
		case conversation.ModelSwitchCompact:
			return setting.ModelSwitchCompact
		case conversation.ModelSwitchKeep:
			return setting.ModelSwitchKeep
		}
	}
	return setting.ModelSwitchAsk
}
