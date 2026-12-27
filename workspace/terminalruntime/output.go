package terminalruntime

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"regexp"
	"time"
	"unicode/utf8"

	"crude/types/usertext"
)

const (
	terminalHistoryBytes  = 512 << 10
	terminalHistoryChunks = 1024
	terminalPageBytes     = 8 << 10
	terminalPageChunks    = 32
)

// OutputQuery selects an exact retained range. Sequence and time are both
// available, so continuation over a time interval can keep its upper bound.
type OutputQuery struct {
	ID    string    `json:"id"`
	After *uint64   `json:"after,omitempty"`
	From  time.Time `json:"from,omitzero"`
	Until time.Time `json:"until,omitzero"`
}

// OutputChunk preserves PTY ingress order and time. Text is readable by default;
// Bytes is present only when JSON text cannot preserve the original bytes.
type OutputChunk struct {
	Sequence uint64    `json:"sequence"`
	Time     time.Time `json:"time"`
	Text     string    `json:"text"`
	Bytes    []byte    `json:"bytes,omitempty"`
}

// OutputPage advances through retained chunks without repeating them. Gap means
// part of the requested range was evicted; it does not mean no bytes arrived.
type OutputPage struct {
	ID     string        `json:"id"`
	Oldest uint64        `json:"oldest"`
	Latest uint64        `json:"latest"`
	Next   uint64        `json:"next"`
	Gap    bool          `json:"gap,omitempty"`
	More   bool          `json:"more,omitempty"`
	Chunks []OutputChunk `json:"chunks"`
}

// OutputWait waits once for a match, terminal exit, or a quiet interval. After
// is exclusive and is per terminal; missing entries begin with new output.
type OutputWait struct {
	IDs       []string          `json:"ids"`
	After     map[string]uint64 `json:"after,omitempty"`
	Text      string            `json:"text,omitempty"`
	Pattern   string            `json:"pattern,omitempty"`
	QuietMS   int               `json:"quiet_ms,omitempty"`
	Exit      bool              `json:"exit,omitempty"`
	TimeoutMS int               `json:"timeout_ms"`
}

// OutputEvent identifies the first observed condition. An output match carries
// the chunk containing its last byte. An exit never precedes final PTY bytes.
type OutputEvent struct {
	ID           string       `json:"id,omitempty"`
	Kind         string       `json:"kind"`
	Sequence     uint64       `json:"sequence"`
	Time         time.Time    `json:"time"`
	Match        string       `json:"match,omitempty"`
	ProcessState ProcessState `json:"process_state,omitempty"`
	ExitCode     int          `json:"exit_code"`
	Error        string       `json:"error,omitempty"`
}

type outputEntry struct {
	at   time.Time
	data []byte
}

type outputJournal struct {
	// Entries are immutable ingress slices. Reuse slice slots after bounded
	// eviction; stale waits may retain one bounded snapshot, never the writer.
	entries  []outputEntry
	size     int
	sequence uint64
	evicted  time.Time
	last     time.Time
	exit     *OutputEvent
}

func (j *outputJournal) append(data []byte, at time.Time) {
	if len(data) == 0 {
		return
	}
	j.last = at
	j.sequence++
	j.size += len(data)
	j.entries = append(j.entries, outputEntry{at, data})
	trim := 0
	for j.size > terminalHistoryBytes || len(j.entries)-trim > terminalHistoryChunks {
		j.evicted = j.entries[trim].at
		j.size -= len(j.entries[trim].data)
		trim++
	}
	if trim > 0 {
		clear(j.entries[:trim])
		j.entries = j.entries[trim:]
	}
}

func (j *outputJournal) base() uint64 { return j.sequence - uint64(len(j.entries)) }

func (s *Service) outputResourceLocked(id string, owner Controller) (*terminalResource, error) {
	r := s.items[id]
	if r == nil {
		return nil, usertext.InputError("Terminal no longer exists.")
	}
	if r.command != nil && r.command.owner != owner {
		return nil, ErrControl
	}
	if r.command != nil {
		return nil, usertext.InputError("Use the background command output reader for this terminal.")
	}
	return r, nil
}

// ReadOutput returns an immutable page of the original PTY ingress.
func (s *Service) ReadOutput(owner Controller, query OutputQuery) (OutputPage, error) {
	if !query.From.IsZero() && !query.Until.IsZero() && query.From.After(query.Until) {
		return OutputPage{}, usertext.InputError("The start time must precede the end time.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.outputResourceLocked(query.ID, owner)
	if err != nil {
		return OutputPage{}, err
	}
	j := &r.output
	base := j.base()
	page := OutputPage{ID: query.ID, Oldest: base + 1, Latest: j.sequence, Next: base, Chunks: make([]OutputChunk, 0)}
	if query.After != nil {
		if *query.After > j.sequence {
			return OutputPage{}, usertext.InputError("The output sequence is ahead of this terminal.")
		}
		page.Gap = *query.After < base
		page.Next = max(base, *query.After)
	}
	if base != 0 && !query.From.IsZero() && !query.From.After(j.evicted) {
		page.Gap = true
	}
	used := 0
	for seq := page.Next + 1; seq <= j.sequence; seq++ {
		entry := j.entries[seq-base-1]
		if !query.Until.IsZero() && !entry.at.Before(query.Until) {
			break
		}
		if entry.at.Before(query.From) {
			page.Next = seq
			continue
		}
		if len(page.Chunks) == terminalPageChunks || used > 0 && used+len(entry.data) > terminalPageBytes {
			page.More = true
			break
		}
		chunk := OutputChunk{Sequence: seq, Time: entry.at, Text: string(entry.data)}
		if !utf8.Valid(entry.data) {
			chunk.Bytes = bytes.Clone(entry.data)
		}
		page.Chunks = append(page.Chunks, chunk)
		page.Next = seq
		used += len(entry.data)
	}
	return page, nil
}

// WaitOutput joins one bounded subscription to the PTY resource. Coalesced
// wakes are safe: every scan uses retained sequence numbers, not notices.
func (s *Service) WaitOutput(ctx context.Context, owner Controller, filter OutputWait) (OutputEvent, error) {
	if len(filter.IDs) == 0 || len(filter.IDs) > 16 || filter.TimeoutMS < 1 || filter.TimeoutMS > 60000 || filter.QuietMS < 0 || filter.QuietMS > filter.TimeoutMS ||
		len(filter.Text) > 512 || len(filter.Pattern) > 512 || filter.Text != "" && filter.Pattern != "" ||
		filter.Text == "" && filter.Pattern == "" && filter.QuietMS == 0 && !filter.Exit {
		return OutputEvent{}, usertext.InputError("Choose a match, quiet time, or exit for up to 16 terminals and a wait of 1 to 60000 ms.")
	}
	var pattern *regexp.Regexp
	if filter.Pattern != "" {
		var err error
		pattern, err = regexp.Compile(filter.Pattern)
		if err != nil {
			return OutputEvent{}, usertext.InputError("Use a valid regular expression.")
		}
	}
	s.mu.Lock()
	if s.outputWaiters >= 8 {
		s.mu.Unlock()
		return OutputEvent{}, usertext.InputError("Too many terminal waits. Cancel one before starting another.")
	}
	s.outputWaiters++
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.outputWaiters--; s.mu.Unlock() }()
	watches := make([]outputWatch, 0, len(filter.IDs))
	defer func() {
		for _, watch := range watches {
			watch.release()
		}
	}()
	started := time.Now()
	for _, id := range filter.IDs {
		s.mu.Lock()
		r, err := s.outputResourceLocked(id, owner)
		if err != nil {
			s.mu.Unlock()
			return OutputEvent{}, err
		}
		after, ok := filter.After[id]
		if !ok {
			after = r.output.sequence
		}
		if after > r.output.sequence {
			s.mu.Unlock()
			return OutputEvent{}, usertext.InputError("The output sequence is ahead of this terminal.")
		}
		changed, release := s.subscribeLocked(r)
		s.mu.Unlock()
		watches = append(watches, outputWatch{id, r, after, changed, release})
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(filter.TimeoutMS)*time.Millisecond)
	defer cancel()
	quiet := time.Duration(filter.QuietMS) * time.Millisecond
	for {
		var first OutputEvent
		var nextQuiet time.Time
		for _, watch := range watches {
			event, due, err := s.matchOutput(watch, filter.Text, pattern, filter.Exit, started, quiet)
			if err != nil {
				return OutputEvent{}, err
			}
			if event.Kind != "" && (first.Kind == "" || event.Time.Before(first.Time)) {
				first = event
			}
			if !due.IsZero() && (nextQuiet.IsZero() || due.Before(nextQuiet)) {
				nextQuiet = due
			}
		}
		if first.Kind != "" {
			return first, nil
		}
		cases := make([]reflect.SelectCase, 0, len(watches)+2)
		cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())})
		for _, watch := range watches {
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(watch.changed)})
		}
		var timer *time.Timer
		if !nextQuiet.IsZero() {
			timer = time.NewTimer(time.Until(nextQuiet))
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(timer.C)})
		}
		index, _, _ := reflect.Select(cases)
		if timer != nil {
			timer.Stop()
		}
		if index == 0 {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return OutputEvent{Kind: "timeout", Time: time.Now()}, nil
			}
			return OutputEvent{}, ctx.Err()
		}
	}
}

var errClosedDuringWait = usertext.InputError("Terminal closed before the wait finished.")

type outputWatch struct {
	id       string
	resource *terminalResource
	after    uint64
	changed  <-chan struct{}
	release  func()
}

func (s *Service) matchOutput(w outputWatch, text string, pattern *regexp.Regexp, exit bool, started time.Time, quiet time.Duration) (OutputEvent, time.Time, error) {
	s.mu.Lock()
	r := w.resource
	j := &r.output
	// A terminal can close as soon as its shell ends. A wait that began
	// earlier still gets the output and the exit.
	closed := s.items[w.id] != r
	if closed && j.exit == nil {
		s.mu.Unlock()
		return OutputEvent{}, time.Time{}, errClosedDuringWait
	}
	base, sequence, last, exited := j.base(), j.sequence, j.last, j.exit
	var entries []outputEntry
	if (text != "" || pattern != nil) && w.after < sequence {
		if w.after < base {
			s.mu.Unlock()
			return OutputEvent{}, time.Time{}, usertext.InputError("Terminal output passed the retained range. Read the latest output and wait again.")
		}
		entries = append(entries, j.entries[w.after-base:]...)
	}
	s.mu.Unlock()
	if len(entries) > 0 {
		var data []byte
		for _, entry := range entries {
			data = append(data, entry.data...)
		}
		start, end := -1, 0
		if pattern != nil {
			if loc := pattern.FindIndex(data); loc != nil {
				start, end = loc[0], loc[1]
			}
		} else if pos := bytes.Index(data, []byte(text)); pos >= 0 {
			start, end = pos, pos+len(text)
		}
		if start >= 0 {
			through := max(1, end)
			for i, entry := range entries {
				through -= len(entry.data)
				if through <= 0 {
					return OutputEvent{ID: w.id, Kind: "match", Sequence: w.after + uint64(i) + 1, Time: entry.at, Match: string(data[start:min(end, start+512)])}, time.Time{}, nil
				}
			}
		}
	}
	if exited != nil && exit {
		return *exited, time.Time{}, nil
	}
	if closed {
		return OutputEvent{}, time.Time{}, errClosedDuringWait
	}
	if quiet > 0 {
		if last.Before(started) {
			last = started
		}
		due := last.Add(quiet)
		if !time.Now().Before(due) {
			return OutputEvent{ID: w.id, Kind: "quiet", Sequence: sequence, Time: due}, time.Time{}, nil
		}
		return OutputEvent{}, due, nil
	}
	return OutputEvent{}, time.Time{}, nil
}

// InputSequence validates and encodes the whole intent under one lease and
// sends one writer item. An invalid final part never types the earlier ones.
func (s *Service) InputSequence(lease Lease, parts []Input) error {
	if len(parts) == 0 || len(parts) > 32 {
		return usertext.InputError("Send between 1 and 32 input parts.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	resource, err := s.controlled(lease)
	if err != nil {
		return err
	}
	if resource.command != nil {
		return ErrControl
	}
	var data []byte
	for _, part := range parts {
		var next []byte
		switch part.Kind {
		case "text", "raw":
			next = part.Data
		case "key":
			next = resource.engine.EncodeKey(part.Key)
		default:
			return usertext.InputError("Use text, key, or raw in each input part.")
		}
		if len(data)+len(next) > 32<<10 {
			return usertext.InputError("Send no more than 32 KB in one terminal input.")
		}
		data = append(data, next...)
	}
	resource.kept, resource.typed = nil, false
	return s.manager.Write(lease.TerminalID, data)
}
