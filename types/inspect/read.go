package inspect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	DefaultLimit        = 12
	MaxLimit            = 64
	DefaultBytes        = 16 << 10
	MaxBytes            = 48 << 10 // leave room for the semantic control envelope
	maxObservationBytes = 4 << 20
	maxRetainedBytes    = 32 << 20
	maxSnapshots        = 64
	// An agent asks several questions at once and then reads on in each.
	maxOwnerSnapshots = 16
	maxCollecting     = 4
	// Agents read pages between other work. A short window turned ordinary
	// paging into repeated full re-reads.
	retention = 10 * time.Minute
)

// Request starts a read, or continues an owner-bound observation. A read
// without snapshot_id collects a new observation and may start at any offset.
// View and Filter may be omitted on continuation; if supplied they must match.
type Request struct {
	View       string `json:"view,omitempty"`
	Filter     string `json:"filter,omitempty"`
	SnapshotID string `json:"snapshot_id,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	MaxBytes   int    `json:"max_bytes,omitempty"`
}

func (r Request) Normalize() (Request, error) {
	if r.Offset < 0 || r.Limit < 0 || r.MaxBytes < 0 {
		return r, errors.New("offset, limit and max_bytes cannot be negative; omit limit and max_bytes for defaults")
	}
	if len(r.View) > 64 || len(r.Filter) > 256 || len(r.SnapshotID) > 64 || strings.ContainsAny(r.View+r.Filter+r.SnapshotID, "\x00\r\n") {
		return r, errors.New("inspection selectors exceed their bounds or contain control characters")
	}
	if r.Limit == 0 {
		r.Limit = DefaultLimit
	}
	if r.MaxBytes == 0 {
		r.MaxBytes = DefaultBytes
	}
	// A page holds what fits; the reader continues with next.
	r.Limit, r.MaxBytes = min(r.Limit, MaxLimit), min(max(r.MaxBytes, 1024), MaxBytes)
	return r, nil
}

type Record struct {
	Kind  string          `json:"kind"`
	ID    string          `json:"id"`
	Value json.RawMessage `json:"value"`
}

// Observation is detached evidence collected by the service, not live pointers.
// Source carries identity, units, coverage and collection errors from that owner.
type Observation struct {
	Source  json.RawMessage
	Records []Record
	Notes   []string
}

type Page struct {
	SnapshotID  string          `json:"snapshot_id"`
	View        string          `json:"view"`
	Source      json.RawMessage `json:"source"`
	CollectedAt time.Time       `json:"collected_at"`
	ExpiresAt   time.Time       `json:"expires_at"`
	Offset      int             `json:"offset"`
	Total       int             `json:"total"`
	Returned    int             `json:"returned"`
	Complete    bool            `json:"complete"`
	Records     []Record        `json:"records"`
	Next        *Request        `json:"next,omitempty"`
	Notes       []string        `json:"notes,omitempty"`
	Guidance    string          `json:"guidance"`
}

type saved struct {
	owner       string
	request     Request
	observation Observation
	at          time.Time
	bytes       int
}

// Store retains only bounded, short-lived immutable read evidence. Eviction is
// explicit to the reader (expired snapshot), never a replay of a product effect.
// The zero value is usable. There is no timer, persistence or periodic collection.
type Store struct {
	mu         sync.Mutex
	items      map[string]saved
	bytes      int
	collecting chan struct{}
}

// Retains lets a reader route a continuation to its original store after a
// window connects. Read still checks the owner, expiry and selectors.
func (s *Store) Retains(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.items[id]
	return ok
}

func (s *Store) Read(ctx context.Context, owner string, request Request, collect func(context.Context) (Observation, error)) (Page, error) {
	r, err := request.Normalize()
	if err != nil {
		return Page{}, err
	}
	if owner == "" {
		return Page{}, errors.New("authenticated inspection owner is required")
	}
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	var value saved
	var notes []string
	id := r.SnapshotID
	if id != "" {
		s.mu.Lock()
		var ok bool
		value, ok = s.items[id]
		s.mu.Unlock()
		if ok && value.owner != owner {
			return Page{}, errors.New("inspection snapshot belongs to another owner; start a fresh read without snapshot_id")
		}
		if ok && time.Since(value.at) < retention && (r.View != "" && r.View != value.request.View || r.Filter != "" && r.Filter != value.request.Filter) {
			return Page{}, fmt.Errorf("snapshot_id %s contains view=%q filter=%q, not the requested view/filter. To change views or filters send a NEW read with snapshot_id omitted and offset 0. To continue this observation echo its next object unchanged", id, value.request.View, value.request.Filter)
		}
		if !ok || time.Since(value.at) >= retention {
			// The evidence is gone, not forbidden. Collect a new observation
			// with the echoed selectors instead of forcing the reader to walk
			// every earlier page again, and say plainly that it is new.
			if collect == nil {
				return Page{}, errors.New("inspection snapshot expired; start a fresh read without snapshot_id")
			}
			if r.View == "" {
				return Page{}, errors.New("inspection snapshot expired; echo the complete next object, including view, to collect it again, or start a fresh read without snapshot_id")
			}
			notes = append(notes, fmt.Sprintf("Snapshot %s expired. This page comes from a new observation collected now, so rows before offset %d can differ from the pages you already read. Read from offset 0 for one consistent set.", id, r.Offset))
			r.SnapshotID, id = "", ""
		}
	}
	if id == "" {
		if r.Offset > 0 && len(notes) == 0 {
			notes = append(notes, fmt.Sprintf("This is a new observation that starts at offset %d. Read from offset 0 for one consistent set.", r.Offset))
		}
		if collect == nil {
			return Page{}, errors.New("inspection collector unavailable")
		}
		// A few reads run at a time. The others wait their turn: a refusal would
		// only make the reader send the same request again.
		s.mu.Lock()
		if s.collecting == nil {
			s.collecting = make(chan struct{}, maxCollecting)
		}
		turn := s.collecting
		s.mu.Unlock()
		select {
		case turn <- struct{}{}:
			defer func() { <-turn }()
		case <-ctx.Done():
			return Page{}, ctx.Err()
		}
		observation, err := collect(ctx)
		if err != nil {
			return Page{}, err
		}
		if err := ctx.Err(); err != nil {
			return Page{}, err
		}
		raw, err := json.Marshal(observation)
		if err != nil {
			return Page{}, fmt.Errorf("inspection evidence cannot be encoded: %w", err)
		}
		if len(raw) > maxObservationBytes {
			return Page{}, errors.New("inspection observation exceeds 4 MiB; select a narrower view/filter or fewer history points")
		}
		// Decode the private copy: later owner mutations cannot change any page.
		var detached Observation
		if err := json.Unmarshal(raw, &detached); err != nil {
			return Page{}, err
		}
		if len(detached.Source) == 0 {
			detached.Source = json.RawMessage(`{}`)
		}
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return Page{}, err
		}
		id = hex.EncodeToString(token[:])
		value = saved{owner: owner, request: r, observation: detached, at: time.Now(), bytes: len(raw)}
		s.mu.Lock()
		if s.items == nil {
			s.items = make(map[string]saved)
		}
		for key, item := range s.items {
			if time.Since(item.at) >= retention {
				s.remove(key)
			}
		}
		for {
			ownerCount := 0
			for _, item := range s.items {
				if item.owner == owner {
					ownerCount++
				}
			}
			if len(s.items) < maxSnapshots && s.bytes+value.bytes <= maxRetainedBytes && ownerCount < maxOwnerSnapshots {
				break
			}
			oldest := ""
			for key, item := range s.items {
				if ownerCount >= maxOwnerSnapshots && item.owner != owner {
					continue
				}
				if oldest == "" || item.at.Before(s.items[oldest].at) {
					oldest = key
				}
			}
			if oldest == "" {
				s.mu.Unlock()
				return Page{}, errors.New("inspection retention capacity occupied")
			}
			s.remove(oldest)
		}
		s.items[id] = value
		s.bytes += value.bytes
		s.mu.Unlock()
	}
	if r.Offset > len(value.observation.Records) {
		return Page{}, fmt.Errorf("offset %d exceeds %d records; valid offsets are 0–%d for snapshot_id %s", r.Offset, len(value.observation.Records), len(value.observation.Records), id)
	}
	p := Page{SnapshotID: id, View: value.request.View, Source: value.observation.Source, CollectedAt: value.at, ExpiresAt: value.at.Add(retention), Offset: r.Offset, Total: len(value.observation.Records), Records: []Record{}, Notes: append(notes, value.observation.Notes...),
		Guidance: "For more, send next as arguments.page. For new data, leave out snapshot_id. complete is true when these records have no more pages. source and notes say what is missing."}
	setNext := func() {
		p.Returned = len(p.Records)
		p.Complete = p.Offset+p.Returned == p.Total
		p.Next = nil
		if !p.Complete {
			p.Next = &Request{View: value.request.View, Filter: value.request.Filter, SnapshotID: id, Offset: p.Offset + p.Returned, Limit: r.Limit, MaxBytes: r.MaxBytes}
		}
	}
	setNext()
	for _, record := range value.observation.Records[r.Offset:] {
		if err := ctx.Err(); err != nil {
			return Page{}, err
		}
		if len(p.Records) >= r.Limit {
			break
		}
		p.Records = append(p.Records, record)
		setNext()
		raw, err := json.Marshal(p)
		if err != nil {
			return Page{}, err
		}
		if len(raw) > r.MaxBytes {
			p.Records = p.Records[:len(p.Records)-1]
			setNext()
			if len(p.Records) != 0 {
				break
			}
			// One record is larger than the page that was asked for. Give it
			// alone, and cut it only at the size of the largest page.
			p.Notes = append(slices.Clone(p.Notes), fmt.Sprintf("One record needs more than max_bytes=%d. This page has that record alone.", r.MaxBytes))
			if room := MaxBytes - (len(raw) - len(record.Value)) - 1024; len(record.Value) > room {
				record.Value, err = cutValue(record.Value, room)
				if err != nil {
					return Page{}, err
				}
			}
			p.Records = append(p.Records, record)
			setNext()
			r.MaxBytes = MaxBytes
			break
		}
	}
	setNext()
	raw, err := json.Marshal(p)
	if err != nil {
		return Page{}, err
	}
	if len(raw) > MaxBytes {
		return Page{}, errors.New("this view has too many facts for one page; select a narrower view")
	}
	// Pages are detached too; caller edits cannot corrupt retained evidence.
	var detached Page
	err = json.Unmarshal(raw, &detached)
	return detached, err
}

// cutValue keeps the start of a value as text, because half of a JSON value is
// not JSON.
func cutValue(value json.RawMessage, room int) (json.RawMessage, error) {
	type cut struct {
		Start string `json:"start"`
		Bytes int    `json:"bytes"`
		Cut   bool   `json:"cut"`
	}
	for size := max(0, room); ; size /= 2 {
		raw, err := json.Marshal(cut{Start: strings.ToValidUTF8(string(value[:min(size, len(value))]), ""), Bytes: len(value), Cut: true})
		if err != nil || len(raw) <= room || size == 0 {
			return raw, err
		}
	}
}

func (s *Store) remove(id string) { s.bytes -= s.items[id].bytes; delete(s.items, id) }
