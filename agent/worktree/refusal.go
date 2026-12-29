package worktree

// Refusal is a request that a precondition stopped before it made the change
// that was asked for: the checkout, its archive and its integration are as
// they were, and Next says what to do instead. A cleanup can release pins of
// ended runs before its refusal, as execution.reconcile does; its output names
// them. An error that joins a refusal with a later failure is not a refusal.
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
	nextDiscardSteps  = "execution.review {id, discard:true}, then execution.cleanup {id, discard:true, digest} with the digest of that review"
	nextDiscard       = "Apply the changes with execution.review and execution.apply, or discard them: " + nextDiscardSteps
	nextReviewDiscard = "Run execution.review {id, discard:true} again and use its new digest"
)
