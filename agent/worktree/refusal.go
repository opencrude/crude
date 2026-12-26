package worktree

// Refusal is a request that a precondition stopped before it changed the
// execution. The checkout and its records are as they were, so the caller
// knows the outcome: nothing happened, and Next says what to do instead.
type Refusal struct {
	Reason string
	Next   string
	// Stale marks a refusal because the reviewed state changed, such as a
	// discard digest that no longer matches.
	Stale bool
}

func (r *Refusal) Error() string {
	if r.Next == "" {
		return r.Reason
	}
	return r.Reason + ". " + r.Next
}

// Next steps that refusals share.
const (
	nextDiscard = "Apply the changes with execution.review and execution.apply, or discard them: " +
		"execution.review {id, discard:true}, then execution.cleanup {id, discard:true, digest: plan.discard_digest}"
	nextReviewDiscard = "Run execution.review {id, discard:true} again and use its new plan.discard_digest"
)
