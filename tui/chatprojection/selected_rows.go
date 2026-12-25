package chatprojection

import (
	"slices"
	"strings"

	"crude/types/conversation"
)

// selected_rows.go keeps the rows that hold a text selection on the screen. A
// finished call goes into a group, an older call of a group is hidden, output
// closes when its command ends, and a finished turn folds into one line. Text
// that a person just selected must not go away with them.

// selectedRows are the messages that a selection holds.
type selectedRows struct {
	rows  []string        // the rows as the screen names them
	shown map[string]bool // messages that stay on their own line
	open  map[string]bool // the ones whose body stays open
}

// KeepSelected names the rows with selected text, none without a selection.
// They stay as they are until the selection ends; what is folded after that
// folds at its next change, not under the click that ended the selection.
func (r *Renderer) KeepSelected(rows []string) {
	kept := &r.selected
	if slices.Equal(rows, kept.rows) {
		return
	}
	before := kept.open
	kept.rows = slices.Clone(rows)
	kept.shown, kept.open = nil, nil
	for _, id := range rows {
		index, ok := r.vl.byID[id]
		if !ok {
			continue
		}
		switch data := r.vl.Item(index).Data.(type) {
		case *activityGroup:
			for _, member := range data.visible {
				r.keepSelected(member, before)
			}
		case *conversation.ChatMessage:
			r.keepSelected(data, before)
		}
	}
	for id := range before {
		// A body that would close now stays open, as one that the person opened.
		if msg := r.activityMessages[id]; msg != nil && !kept.open[id] && r.disclosureState(msg) != DisclosureExpanded {
			if _, chosen := r.expanded[id]; !chosen {
				r.expanded[id] = true
			}
		}
	}
}

func (r *Renderer) keepSelected(msg *conversation.ChatMessage, before map[string]bool) {
	if msg == nil {
		return
	}
	kept, id := &r.selected, msg.InternalID
	if kept.shown == nil {
		kept.shown = make(map[string]bool)
	}
	kept.shown[id] = true
	if before[id] || activityRunning(msg) && strings.TrimSpace(msg.Content) != "" || msg.ThinkingActive || r.disclosureState(msg) == DisclosureExpanded {
		if kept.open == nil {
			kept.open = make(map[string]bool)
		}
		kept.open[id] = true
	}
}

// standsApart reports a message that shows although its group or turn is
// closed: a search found it, or it has selected text.
func (r *Renderer) standsApart(id string) bool { return r.search.found(id) || r.selected.shown[id] }
