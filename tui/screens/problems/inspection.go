package problems

import (
	"crude/text/textsearch"
	"maps"
	"slices"
	"time"
)

// Inspection retains the exact Problems model, filter, and file groups of
// one shell. ModelAt is the time the shell installed the model, not the time
// a producer checked a file.
type Inspection struct {
	ModelAt             time.Time
	Filter              string
	Status              Status
	Checked, Incomplete bool
	Refresh             bool
	groups              []group
	query               textsearch.Filter
	collapsed           map[string]bool
}

// Inspect captures panel state on Update without focusing or rebuilding it.
// The grouped problems are immutable after SetModel installs them. An
// inspection can iterate those groups off Update, even after a new model arrives.
func (s *Screen) Inspect() Inspection {
	out := Inspection{
		ModelAt: s.modelAt, Filter: s.filter.Value(), Status: s.model.Status,
		Checked: s.model.Checked, Incomplete: s.model.Incomplete, Refresh: s.model.Refresh,
		groups: s.groups, query: s.query, collapsed: maps.Clone(s.collapsed),
	}
	out.Status.Progress = slices.Clone(out.Status.Progress)
	return out
}

// Rows visits the diagnostics matched by the captured panel filter in display
// order. Collapsed groups still have diagnostics; the boolean marks that
// their problem rows are hidden. Each diagnostic is visited once, not once
// per wrapped terminal line.
func (s Inspection) Rows(yield func(Problem, bool) bool) {
	for _, file := range s.groups {
		for _, problem := range file.problems {
			if matchesQuery(s.query, file, problem) && !yield(problem, s.collapsed[file.path]) {
				return
			}
		}
	}
}
