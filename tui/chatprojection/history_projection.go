package chatprojection

// KeepHistoryPresentation transfers the user's current presentation choices
// to a detached projection of the same conversation. It runs only after the
// source generation is checked and before the prepared renderer can paint.
func (r *Renderer) KeepHistoryPresentation(previous *Renderer) {
	r.sourceID = previous.sourceID
	r.renderSeq = previous.renderSeq
	r.exportGeneration = previous.exportGeneration
	r.revealMessage = previous.revealMessage
	for id, choice := range previous.expanded {
		if r.sync.MsgByID[id] == nil && r.activityMessages[id] == nil && !r.activityGroupPresent(id) {
			continue
		}
		r.expanded[id] = choice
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
}
