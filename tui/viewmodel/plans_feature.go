package viewmodel

import (
	"crude/tui/editor"
)

// plansFeature is the shell state of plan review: hover, comments, the split
// view, cached plan documents and the epochs that fence decisions.
type plansFeature struct {
	hover *planHoverState
	// planCommentPrints is the plan comment record each editor shows;
	// planSplit moves a plan that is opening beside its chat.
	commentPrints map[*editor.Editor]uint64
	split         *planSplitRequest
	// planDocs caches each plan file's revision for one planReviewEpoch.
	docs        map[string]planDocCache
	reviewEpoch uint64
	// planDecisionEpoch is the epoch the open plan decision last followed.
	decisionEpoch uint64
}
