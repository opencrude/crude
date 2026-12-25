package chatprojection

import "strings"

// KeepHistoryPresentation transfers the user's current presentation choices
// to a detached projection of the same conversation. It runs only after the
// source generation is checked and before the prepared renderer can paint.
func (r *Renderer) KeepHistoryPresentation(previous *Renderer) {
	r.sourceID = previous.sourceID
	r.renderSeq = previous.renderSeq
	r.exportGeneration = previous.exportGeneration
	r.revealMessage = previous.revealMessage
	folds := false
	for id, choice := range previous.expanded {
		answer, fold := strings.CutPrefix(id, turnFoldPrefix)
		fold = fold && r.brief && r.activityMessages[answer] != nil
		if !fold && r.sync.MsgByID[id] == nil && r.activityMessages[id] == nil && !r.activityGroupPresent(id) {
			continue
		}
		r.expanded[id] = choice
		folds = folds || fold
	}
	r.working, r.foldHeld = previous.working, previous.foldHeld
	if key, match := previous.search.key, previous.search.match; match != nil {
		r.SearchFolds(key, match, "")
	}
	if folds || r.working || r.foldHeld {
		// Turns that are open show their rows: the items change.
		r.deriveActivityItems(0, 0, nil)
	}
	for id := range r.expanded {
		groupID := id
		if parent := r.activityParents[id]; parent != "" {
			groupID = parent
		}
		if index, found := r.vl.byID[groupID]; found {
			if group, ok := r.vl.Item(index).Data.(*activityGroup); ok {
				r.updateActivityVisibility(group)
			}
		}
	}
	r.SetThinkingPanes(previous.thinkingPanes)
	previous.HoldForHistory()
	r.hold, previous.hold = previous.hold, nil
}
