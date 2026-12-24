package chatprojection

import (
	"time"

	"crude/tui/tools"
	"crude/types/conversation"
)

// fold_search.go lets a text search reach what is folded away. The chat's find
// counts painted rows only (shellchat), so text behind a closed line would not
// exist for it. While a search is open, the renderer looks at the source of
// the hidden messages and opens those that match, and only those: their line
// stays closed around them. When the search closes, they close again, except
// the one the person stopped at.

// foldSearch is the state of one search over the retained messages.
type foldSearch struct {
	key   string            // names the query (SearchFolds)
	match func(string) bool // nil without a search
	hits  map[string]foldHit
	// todo are flat rows not looked at yet; the last range is next, from its
	// end, so the newest messages come first.
	todo  []flatRange
	dirty map[string]bool // changed hits that the items do not show yet
	// advanced is when a frame last looked: a chat that is not painted does
	// not hold the frame rate up.
	advanced time.Time
}

type flatRange struct{ from, to int }

// foldHit is where a message matches: in what its closed row shows, or in the
// body, which then opens too.
type foldHit uint8

const (
	foldHitRow foldHit = iota + 1
	foldHitBody
)

func (s *foldSearch) active() bool             { return len(s.hits) > 0 }
func (s *foldSearch) found(id string) bool     { return s.hits[id] != 0 }
func (s *foldSearch) foundBody(id string) bool { return s.hits[id] == foldHitBody }
func (s *foldSearch) forget(id string)         { delete(s.hits, id) }

// moved asks to look at the flat rows from from on again: they changed.
func (s *foldSearch) moved(from, total int) {
	if s.match == nil {
		return
	}
	kept := s.todo[:0]
	for _, r := range s.todo {
		if r.to = min(r.to, from); r.from < r.to {
			kept = append(kept, r)
		}
	}
	s.todo = kept
	if from < total {
		s.todo = append(s.todo, flatRange{from, total})
	}
}

// FoldSearchKey names the search that runs, "" without one.
func (r *Renderer) FoldSearchKey() string { return r.search.key }

// SearchFolds opens the folded messages that match, or ends the search with a
// nil match. key names the query. keep is the message the person stopped at;
// it stays open.
func (r *Renderer) SearchFolds(key string, match func(string) bool, keep string) {
	s := &r.search
	s.key = key
	if match == nil && s.match == nil {
		return
	}
	changed := make(map[string]bool, len(s.hits))
	for id, hit := range s.hits {
		if match == nil && id == keep {
			continue
		}
		if hit == foldHitBody {
			if msg := r.activityMessages[id]; msg != nil {
				msg.CachedLines = nil
			}
		}
		changed[id] = true
		delete(s.hits, id)
	}
	s.match, s.todo, s.dirty = match, nil, nil
	s.advanced = time.Now()
	s.moved(0, len(r.activityFlat))
	if len(changed) > 0 {
		r.holdPlace(keep)
		r.sync.BumpVersion()
		r.deriveActivityItems(0, 0, changed)
	}
}

// SearchingFolds reports whether hidden messages still wait for the search.
func (r *Renderer) SearchingFolds() bool { return r != nil && len(r.search.todo) > 0 }

// advanceFoldSearch looks at hidden messages for a share of the frame. The
// items change once, when every message was looked at.
func (r *Renderer) advanceFoldSearch() {
	s := &r.search
	if s.match == nil || len(s.todo) == 0 {
		return
	}
	now := r.MaterializeClock
	if now == nil {
		now = time.Now
	}
	s.advanced = time.Now()
	budget := r.frameBudget()
	deadline := now().Add(budget)
	for steps := 1; len(s.todo) > 0; steps++ {
		last := &s.todo[len(s.todo)-1]
		last.to--
		if last.to < len(r.activityFlat) {
			r.searchFold(r.activityFlat[last.to])
		}
		if last.to <= last.from {
			s.todo = s.todo[:len(s.todo)-1]
		}
		if budget >= 0 && steps%16 == 0 && now().After(deadline) {
			return
		}
	}
	if len(s.dirty) > 0 {
		changed := s.dirty
		s.dirty = nil
		r.holdPlace("")
		r.sync.BumpVersion()
		r.deriveActivityItems(0, 0, changed)
	}
}

func (r *Renderer) searchFold(msg *conversation.ChatMessage) {
	hit := r.foldHitOf(msg)
	if r.search.hits[msg.InternalID] == hit {
		return
	}
	if hit == 0 {
		delete(r.search.hits, msg.InternalID)
	} else {
		if r.search.hits == nil {
			r.search.hits = make(map[string]foldHit)
		}
		r.search.hits[msg.InternalID] = hit
	}
	if r.search.dirty == nil {
		r.search.dirty = make(map[string]bool)
	}
	r.search.dirty[msg.InternalID] = true
	msg.CachedLines = nil
}

// foldHitOf looks for a match in what the full view shows of a message without
// a click: the text of the agent, the file or command of a call, the changed
// lines of an edit and the words of another agent.
func (r *Renderer) foldHitOf(msg *conversation.ChatMessage) foldHit {
	match := r.search.match
	if msg.Role == conversation.RoleAssistant {
		if r.brief && match(msg.Content) {
			return foldHitRow
		}
		return 0
	}
	if msg.Role == conversation.RoleThinking || !r.activityEligibleCached(msg) {
		return 0
	}
	for _, text := range []string{msg.ToolArgs, msg.ToolCommand, msg.ToolInput} {
		if text != "" && match(text) {
			return foldHitRow
		}
	}
	if !r.brief {
		return 0
	}
	switch {
	case isCommandOutcome(msg):
		if info := msg.Collaboration.Command; info != nil && match(info.Command) {
			return foldHitBody
		}
	case msg.Role == conversation.RoleUser:
		if match(msg.Content) {
			return foldHitBody
		}
	case tools.IsPatchCardTool(msg.ToolName), tools.IsPlanTool(msg.ToolName):
		if match(msg.Content) {
			return foldHitBody
		}
	default:
		if body := tools.SentMessageBody(msg.ToolName, msg.Content); body != "" && match(body) {
			return foldHitBody
		}
	}
	return 0
}
