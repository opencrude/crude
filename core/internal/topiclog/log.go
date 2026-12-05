// Package topiclog retains immutable encoded workspace publications. It does
// not derive state, route subscriptions, or accept application acknowledgements.
package topiclog

import (
	"bytes"
	"sync"
)

// JournalEntries is the maximum number of ordered publications retained.
const JournalEntries = 256

const journalBytes = 8 << 20

// Entry is one publication. The publisher and readers must not modify Body.
type Entry struct {
	Sequence uint64
	Body     []byte
}

// Log retains a bounded history for all subscribers. A latest-state log instead
// retains one snapshot and ignores byte-identical replacements. A zero Log is
// an empty history.
type Log struct {
	mu             sync.Mutex
	seq            uint64
	bytes          int
	entries        []Entry
	evictions      uint64
	wake           chan struct{}
	latestMaxBytes int
}

// At starts an empty history at a real resume boundary, without inventing a
// publication at that sequence.
func At(sequence uint64) Log {
	return Log{seq: sequence}
}

// LatestState retains one state snapshot. maxBytes reports the bound enforced
// by its wire encoder, not a local truncation limit.
func LatestState(maxBytes int) Log {
	return Log{latestMaxBytes: maxBytes}
}

// Publish takes ownership of an encoded immutable publication.
func (l *Log) Publish(body []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	latest := l.latestMaxBytes != 0
	if latest && len(l.entries) > 0 && bytes.Equal(l.entries[0].Body, body) {
		return
	}
	l.seq++
	if l.wake != nil {
		close(l.wake)
	}
	l.wake = make(chan struct{})
	entry := Entry{Sequence: l.seq, Body: body}
	if latest {
		if len(l.entries) == 0 {
			l.entries = append(l.entries, entry)
		} else {
			l.entries[0] = entry
		}
		l.bytes = len(body)
		return
	}
	l.entries = append(l.entries, entry)
	l.bytes += len(body)
	for len(l.entries) > 1 && (len(l.entries) > JournalEntries || l.bytes > journalBytes) {
		l.bytes -= len(l.entries[0].Body)
		l.entries[0] = Entry{}
		l.entries = l.entries[1:]
		l.evictions++
	}
}

func (l *Log) readyLocked() <-chan struct{} {
	if l.wake == nil {
		l.wake = make(chan struct{})
	}
	return l.wake
}

// Next returns the successor to since and the notification for a later write.
// covered is false when a reader must reset instead of skipping a gap.
func (l *Log) Next(since uint64) (entry Entry, ready <-chan struct{}, covered bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ready = l.readyLocked()
	if since > l.seq || len(l.entries) > 0 && since+1 < l.entries[0].Sequence {
		return Entry{}, ready, false
	}
	for _, entry := range l.entries {
		if entry.Sequence > since {
			return entry, ready, true
		}
	}
	return Entry{}, ready, true
}

// Latest returns the newest entry and the notification for a later write.
func (l *Log) Latest() (Entry, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ready := l.readyLocked()
	if len(l.entries) == 0 {
		return Entry{}, ready
	}
	return l.entries[len(l.entries)-1], ready
}

// Sequence is the last issued sequence, even if the history is empty.
func (l *Log) Sequence() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// Observation reports retained bytes and their exact retention policy.
type Observation struct {
	Sequence      uint64 `json:"sequence"`
	Entries       int    `json:"entries"`
	Bytes         int    `json:"bytes"`
	EntryCapacity int    `json:"entry_capacity"`
	ByteCapacity  int    `json:"byte_capacity"`
	Evictions     uint64 `json:"evictions"`
	BytePolicy    string `json:"byte_policy"`
}

// Observe returns an immutable snapshot for diagnostics.
func (l *Log) Observe() Observation {
	l.mu.Lock()
	defer l.mu.Unlock()
	capacity := JournalEntries
	limit := journalBytes
	policy := "evict_old_entries; retain_one_oversize_publication"
	if l.latestMaxBytes != 0 {
		capacity, limit, policy = 1, l.latestMaxBytes, "one_latest_protocol_bounded_publication"
	}
	return Observation{l.seq, len(l.entries), l.bytes, capacity, limit, l.evictions, policy}
}
