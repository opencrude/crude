package turnloop

import (
	"errors"
	"slices"

	"crude/agent/provider"
)

// CompactionTriggerHandoff marks the Errand checkpoint written before another
// model or account continues a context. The new route never reads the
// history a different route wrote: Errand summarizes it first.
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
// that another model, account or wire wrote. Such a context gets an Errand
// checkpoint first; the context itself is the durable record of the pending
// change, so a restart or Continue resumes the same handoff.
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
