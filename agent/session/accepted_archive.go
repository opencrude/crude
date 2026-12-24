package session

import (
	"crude/agent/provider"
	"crude/agent/sessiondb"
)

// acceptedArchive is the ordered prefix already sealed by the session's
// context transaction. local holds how many entries of that prefix are still
// resident in msgs. The execution owner owns both, under msgsMu.
type acceptedArchive struct {
	head     sessiondb.ArchiveHead
	local    int
	tailOnly bool
	// sealed remembers admitted messages found in the prefix. An identity
	// never leaves it, so each one is looked up once.
	sealed map[string]bool
}

// UsesIndexedArchive reports whether the backend opened from a verified cut.
// The shell may then read display pages from the session's database directly.
func (s *Session) UsesIndexedArchive() bool { return s.archive.tailOnly }

// unsealedLocked returns the messages that are not part of the sealed prefix.
// The active context keeps an admitted message until a compaction answers it,
// so it can hold messages of earlier turns. Only the messages after the cut
// belong in the archive of a run that starts from it.
func (s *Session) unsealedLocked(messages []provider.ChatMessage) ([]provider.ChatMessage, error) {
	if !s.archive.tailOnly || s.archive.head.Count == 0 {
		return messages, nil
	}
	result := make([]provider.ChatMessage, 0, len(messages))
	for _, message := range messages {
		sealed := s.archive.sealed[message.InternalID]
		if !sealed && message.InternalID != "" {
			var err error
			if sealed, err = sessiondb.ArchiveContains(s.db, s.sessionID, s.archive.head, message.InternalID); err != nil {
				return nil, err
			}
			if sealed {
				if s.archive.sealed == nil {
					s.archive.sealed = make(map[string]bool)
				}
				s.archive.sealed[message.InternalID] = true
			}
		}
		if !sealed {
			result = append(result, message)
		}
	}
	return result, nil
}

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
