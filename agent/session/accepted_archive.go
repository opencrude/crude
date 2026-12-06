package session

import "crude/agent/sessiondb"

// acceptedArchive is the ordered prefix already sealed by the session's
// context transaction. local holds how many entries of that prefix are still
// resident in msgs. The execution owner owns both, under msgsMu.
type acceptedArchive struct {
	head     sessiondb.ArchiveHead
	local    int
	tailOnly bool
}

// UsesIndexedArchive reports whether the backend opened from a verified cut.
// The shell may then read display pages from the session's database directly.
func (s *Session) UsesIndexedArchive() bool { return s.archive.tailOnly }

func (s *Session) archiveAdvanceLocked() *sessiondb.ArchiveAdvance {
	archive := s.archive
	if archive.local > len(s.msgs) {
		return nil
	}
	if archive.local != 0 && s.msgs[archive.local-1].InternalID != archive.head.LastID {
		return nil
	}
	if archive.local == 0 && archive.head.Count != 0 && !archive.tailOnly {
		// A full historical reload is not a proof of archive membership:
		// display rows omit hidden accepted entries. The indexed reopen
		// reader initializes tailOnly when it has read an exact cut.
		return nil
	}
	if archive.local == len(s.msgs) {
		return nil
	}
	suffix := s.msgs[archive.local:]
	for _, message := range suffix {
		if message.InternalID == "" {
			// Old or in-memory-only history has no stable position to seal.
			return nil
		}
	}
	return &sessiondb.ArchiveAdvance{Expected: archive.head, Append: canonicalContextMessages(suffix)}
}
