package shellport

import (
	"context"
	"crude/core/coreprotocol"
)

type QuestionControl interface {
	ResolveQuestionControl(context.Context, coreprotocol.QuestionControlRequest) (coreprotocol.QuestionControlResult, error)
}

// QuestionReceipt is the ordinary human UI acknowledgment path. Its boolean
// reports the backend decision, never local queue admission.
type QuestionReceipt interface {
	ResolveQuestionReceipt(ctx context.Context, agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) (coreprotocol.QuestionControlResult, error)
}
