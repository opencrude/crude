package ui

// BatchReview collects decisions about a frozen, ordered set. No operation
// starts until review finishes. Dropping the review cancels every decision.
// The caller still owns validation, execution, and handling partial failures.
type BatchReview[T any] struct {
	rows     []T
	next     int
	approved []T
}

// NewBatchReview snapshots the reviewed values. Callers must supply detached
// row identities and preconditions rather than pointers into a live list.
func NewBatchReview[T any](rows []T) *BatchReview[T] {
	return &BatchReview[T]{rows: append([]T(nil), rows...), next: -1}
}

// Position returns a one-based position, or zero on the group overview.
func (r *BatchReview[T]) Position() (int, int) { return r.next + 1, len(r.rows) }

// Current returns the item under review or the first item on the overview.
func (r *BatchReview[T]) Current() T { return r.rows[max(0, r.next)] }

// Start switches the group overview to individual decisions.
func (r *BatchReview[T]) Start() {
	if r.next < 0 {
		r.next = 0
	}
}

// Decide accepts or skips the current item. It reports when review is done.
func (r *BatchReview[T]) Decide(accept bool) bool {
	if r.next < 0 || r.next >= len(r.rows) {
		return false
	}
	if accept {
		r.approved = append(r.approved, r.rows[r.next])
	}
	r.next++
	return r.next == len(r.rows)
}

// Approved returns the group on the overview, or the individually approved
// rows at completion. An incomplete individual review cannot authorize work.
func (r *BatchReview[T]) Approved() []T {
	if r.next < 0 {
		return r.rows
	}
	if r.next == len(r.rows) {
		return r.approved
	}
	return nil
}
