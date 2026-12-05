package gitrepo

import "slices"

// SameSnapshot compares user-visible repository evidence. Read identities
// advance even when that evidence did not change, and must not rebuild readers.
func SameSnapshot(a, b Snapshot) bool {
	if a.RepositoryRoot != b.RepositoryRoot || a.Branch != b.Branch || a.Upstream != b.Upstream ||
		a.Head != b.Head || a.Ahead != b.Ahead || a.Behind != b.Behind ||
		a.Detached != b.Detached || a.Shallow != b.Shallow || a.Operation != b.Operation || a.OperationDetail != b.OperationDetail {
		return false
	}
	return slices.Equal(a.Changes, b.Changes) &&
		slices.Equal(a.Branches, b.Branches) && slices.Equal(a.Remotes, b.Remotes) &&
		slices.EqualFunc(a.RecentCommits, b.RecentCommits, func(x, y CommitSummary) bool {
			return x.Hash == y.Hash && x.ShortHash == y.ShortHash && x.Subject == y.Subject &&
				x.Author == y.Author && x.When.Equal(y.When)
		})
}

// OlderSnapshot fences a late response or publication from the same source.
// A new service has a distinct source identity, including after core restart.
func OlderSnapshot(candidate, current Snapshot) bool {
	return candidate.SourceID != "" && candidate.SourceID == current.SourceID &&
		candidate.Sequence < current.Sequence
}
