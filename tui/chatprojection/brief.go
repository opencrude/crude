package chatprojection

import (
	"slices"
	"sort"
	"strings"

	toolargs "crude/agent/tools"
	"crude/tui/tools"
	"crude/types/conversation"
)

// brief.go is the compact view of a conversation. It reads the same retained
// messages as the full view and changes only which items show them:
//
//   - The person's messages, questions, errors and recovery stay.
//   - Work between two texts of the agent (calls, edits, thoughts, messages
//     between agents) is one sentence that says what was done. It opens in place.
//   - While the agent works, the newest sentence has a second row: the call that
//     runs, or the one that just ended. The row stays until the agent writes or
//     the turn ends, so the chat does not jump between two calls.
//   - When a turn is finished, everything before its last text folds into one
//     line, so an old turn reads as question, work, answer. What the agent said
//     first to a note of the person stays: it answers them.
//
// The sentence comes from the facts of the calls, never from a model.

// briefRole says what the compact view does with a message.
type briefRole uint8

const (
	briefBoundary briefRole = iota // stays, and ends the work before it
	briefText                      // a row of its own inside the work
	briefWork                      // folds with the work around it
)

func briefRoleOf(msg *conversation.ChatMessage) briefRole {
	switch msg.Role {
	case conversation.RoleAssistant:
		return briefText
	case conversation.RoleThinking:
		if msg.ThinkingActive || msg.Content == "" {
			return briefText // the strip or an open pane shows it
		}
		return briefWork
	case conversation.RoleUser:
		if isCollaborationRow(msg) {
			return briefWork
		}
	case conversation.RoleTool:
		switch {
		case msg.ToolName == "question":
			return briefBoundary // the person took part
		case msg.SubPaneID != "":
			return briefText // another agent, with its own state
		}
		return briefWork
	}
	return briefBoundary
}

// SetBrief chooses between the compact view and the full view. The rows the
// person opened stay open, and the text under the top of the view stays there.
func (r *Renderer) SetBrief(on bool) {
	if r.brief == on {
		return
	}
	r.holdPlace("")
	if r.hold != nil {
		r.hold.row = 0 // the row at the top changes its height
	}
	r.brief, r.foldHeld, r.foldLimit = on, false, 0
	r.eligibility = nil
	r.InvalidateAllMessages()
	r.sync.BumpVersion()
	if len(r.sync.Messages) == 0 {
		return
	}
	r.syncActivityItems(nil)
}

// heldRow keeps an item at its row of the view while the rows around it
// change height: the next export places it with the final heights.
type heldRow struct {
	item    string
	message string // a message that the item shows or hides, for when the item is gone
	row     int
	opened  string // the item was opened: show its rows up to this message, or its own
	closed  bool
	below   []heldItem // to hold instead when the item is gone
}

// heldItem is an item and the row of the view where it starts.
type heldItem struct {
	id  string
	row int
}

// historySeam is how many items can hold the place when earlier messages come
// in. Only those at the start of the chat can join what comes before them.
const historySeam = 16

// HoldForHistory keeps the reader's place while earlier messages come in above
// it. The first item can become a part of a longer one, or lose the space over
// it, so the items below it hold the place.
func (r *Renderer) HoldForHistory() {
	r.hold = nil
	if r.autoScroll() || r.vl.ItemCount() == 0 {
		return
	}
	r.vl.BuildIndex()
	top := r.effectiveScrollY()
	index, _ := r.vl.ItemAtLine(top)
	if !r.holdRow(min(max(index, 1), r.vl.ItemCount()-1)) {
		return
	}
	for i := max(index, 1) + 1; i < min(index+historySeam, r.vl.ItemCount()); i++ {
		r.hold.below = append(r.hold.below, heldItem{r.vl.Item(i).ID, r.vl.LineOfItem(i) - top})
	}
}

// holdItem keeps an item in place while the person opens or closes it.
func (r *Renderer) holdItem(index int, opens bool) {
	if !r.brief || !r.holdRow(index) {
		return
	}
	r.hold.closed = !opens
	if opens {
		r.hold.opened = r.hold.message
	}
}

// holdPlace keeps the reader's place while rows elsewhere open or close: the
// row of the message, or the row at the top of the view. A view that follows
// the newest message goes on following it.
func (r *Renderer) holdPlace(message string) {
	r.hold = nil
	if r.autoScroll() {
		return
	}
	index := r.itemOfMessage(message)
	if index < 0 {
		r.vl.BuildIndex()
		index, _ = r.vl.ItemAtLine(r.effectiveScrollY())
	}
	r.holdRow(index)
}

// holdRow holds an item at the row where it is now.
func (r *Renderer) holdRow(index int) bool {
	start := r.activityItemStart
	if index < 0 || index >= len(start) || start[index] >= len(r.activityFlat) {
		return false
	}
	r.vl.BuildIndex()
	r.hold = &heldRow{item: r.vl.Item(index).ID, message: r.activityFlat[start[index]].InternalID, row: r.vl.LineOfItem(index) - r.effectiveScrollY()}
	return true
}

// placeHeld scrolls to the held item. What was opened comes into view, but its
// first row never leaves it; a view that followed the newest message stops
// there, and follows again when the item closes.
func (r *Renderer) placeHeld() {
	held := r.hold
	if held == nil {
		return
	}
	r.vl.BuildIndex()
	index, ok := r.vl.byID[held.item]
	row := held.row
	for i := 0; !ok && i < len(held.below); i++ {
		index, ok = r.vl.byID[held.below[i].id]
		row = held.below[i].row
	}
	if !ok {
		index, row = r.itemOfMessage(held.message), held.row
	}
	if index < 0 {
		return
	}
	line, view, total := r.vl.LineOfItem(index), r.vl.ViewportHeight(), r.vl.TotalHeight()
	last := max(0, total-view)
	want := line - row
	if held.opened != "" {
		end := line + max(1, r.vl.Item(index).Height)
		if until := r.itemOfMessage(held.opened); until > index {
			end = r.vl.LineOfItem(until)
		}
		if end > want+view {
			want = min(end-view, line)
		}
	}
	want = max(0, min(want, last))
	switch {
	case held.opened != "" && last > 0:
		r.setAutoScroll(false) // new rows must not push away what they read
	case held.closed && want == last:
		r.setAutoScroll(true)
	}
	if scroll := r.authoritativeScroll(); scroll != nil {
		scroll.SetContent(total)
		scroll.ScrollTo(want)
	}
	r.vl.ScrollTo(want)
}

// Brief reports whether the compact view is on.
func (r *Renderer) Brief() bool { return r.brief }

// SetWorking tells the compact view whether the agent runs a turn. A turn
// folds when it ends. While the person reads back in it, it stays open until
// they return to the newest message.
func (r *Renderer) SetWorking(working bool) {
	held := r.brief && !working && (r.working || r.foldHeld) && !r.autoScroll()
	if working == r.working && held == r.foldHeld {
		return
	}
	r.working, r.foldHeld = working, held
	if r.brief {
		// The time and the actions of a reply wait for the end of the turn.
		for _, msg := range r.activityFlat[min(turnStart(r.activityFlat), len(r.activityFlat)):] {
			if msg.Role == conversation.RoleAssistant {
				r.InvalidateItem(msg.InternalID)
			}
		}
		r.sync.BumpVersion()
	}
	if r.brief && r.activityFlat != nil {
		r.deriveActivityItems(len(r.activityFlat), 1, nil)
	}
}

// moveFoldLimit finds how far finished work reaches now. It returns the first
// flat row whose folding may change.
func (r *Renderer) moveFoldLimit() int {
	old := r.foldLimit
	r.foldLimit = len(r.activityFlat)
	if r.working || r.foldHeld {
		r.foldLimit = turnStart(r.activityFlat)
	}
	if old == r.foldLimit {
		return len(r.activityFlat)
	}
	return min(old, r.foldLimit)
}

// turnStart is the first row after the message that started the newest turn.
func turnStart(messages []*conversation.ChatMessage) int {
	generation := uint64(0)
	for i, msg := range slices.Backward(messages) {
		if msg.Role == conversation.RoleUser && !msg.PendingSteering && !isCollaborationRow(msg) {
			return i + 1
		}
		if msg.TurnGeneration == 0 {
			continue
		}
		if generation != 0 && msg.TurnGeneration != generation {
			return i + 1
		}
		generation = msg.TurnGeneration
	}
	return 0
}

// stretchEnd is the end of the work that starts at i: rows of one turn without
// a boundary between them, up to limit.
func stretchEnd(messages []*conversation.ChatMessage, i, limit int) int {
	generation := uint64(0)
	for ; i < limit; i++ {
		msg := messages[i]
		if briefRoleOf(msg) == briefBoundary {
			break
		}
		if msg.TurnGeneration == 0 {
			continue
		}
		if generation != 0 && msg.TurnGeneration != generation {
			break
		}
		generation = msg.TurnGeneration
	}
	return i
}

// stretchStart is the first row of the stretch that holds row i.
func stretchStart(messages []*conversation.ChatMessage, i int) int {
	if i <= 0 || i >= len(messages) || briefRoleOf(messages[i]) == briefBoundary {
		return max(0, i)
	}
	// Rows without a turn number belong to the rows before them, so walk to
	// the boundary and then forward over whole stretches.
	first := i
	for first > 0 && briefRoleOf(messages[first-1]) != briefBoundary {
		first--
	}
	for {
		end := stretchEnd(messages, first, i+1)
		if end > i {
			return first
		}
		first = end
	}
}

// deriveBriefItems adds the items of the compact view from flat row start.
func (r *Renderer) deriveBriefItems(build *itemBuild, start int) {
	messages := r.activityFlat
	for i := start; i < len(messages); {
		if i >= r.foldLimit {
			r.addBriefItems(build, i, len(messages), false)
			return
		}
		end := stretchEnd(messages, i, r.foldLimit)
		if end == i {
			r.addBriefItems(build, i, i+1, false)
			i++
			continue
		}
		if answer := r.noteAnswer(i, end); answer >= i {
			r.addBriefItems(build, i, answer+1, false)
			if i = answer + 1; i == end {
				continue
			}
		}
		if last := r.lastText(i, end); r.foldsTurn(i, last) {
			item := r.turnFoldItem(i, last, build.previous)
			build.add(i, item)
			if r.expanded[item.ID] {
				r.addBriefItems(build, i, last, false)
			} else if r.search.active() || len(r.selected.shown) > 0 {
				r.addBriefItems(build, i, last, true)
			}
			i = last
		}
		r.addBriefItems(build, i, end, false)
		i = end
	}
}

// addBriefItems adds the rows of messages[from:to]. foundOnly adds only the
// rows a search found or with selected text, each on its own, below the closed line of their turn.
func (r *Renderer) addBriefItems(build *itemBuild, from, to int, foundOnly bool) {
	messages := r.activityFlat
	for i := from; i < to; {
		msg := messages[i]
		if r.activityInvisible(msg) || foundOnly && !r.standsApart(msg.InternalID) {
			i++
			continue
		}
		if foundOnly || !r.activityEligibleCached(msg) {
			build.add(i, r.activityMessageItem(msg, build.previous, build.changed))
			i++
			continue
		}
		members, end := r.activityRun(i, to)
		if len(members) == 1 {
			build.add(i, r.activityMessageItem(msg, build.previous, build.changed))
		} else {
			build.add(i, r.activityGroupItem(members, r.callNow(members, end), build.previous, build.changed))
		}
		i = end
	}
}

// callNow is the call to name below the work that ends at flat row end: the
// newest that runs, or else the newest that ended. It is nil for work that the
// agent has left behind.
func (r *Renderer) callNow(members []*conversation.ChatMessage, end int) *conversation.ChatMessage {
	if !r.working {
		return nil
	}
	for _, msg := range r.activityFlat[end:] {
		if !msg.WaitingAtTail() && !r.activityInvisible(msg) {
			return nil
		}
	}
	var last *conversation.ChatMessage
	for _, msg := range slices.Backward(members) {
		if activityRunning(msg) {
			return msg
		}
		if last == nil && msg.Role == conversation.RoleTool {
			last = msg
		}
	}
	return last
}

// lastText is the flat row of the last text of the agent in [from, to), or
// from when there is none.
func (r *Renderer) lastText(from, to int) int {
	for i := to - 1; i > from; i-- {
		if msg := r.activityFlat[i]; msg.Role == conversation.RoleAssistant && !r.activityInvisible(msg) {
			return i
		}
	}
	return from
}

// noteAnswer is the flat row of the first text of the agent in [from, to), when
// a note of the person to the running turn comes before it. Otherwise it is -1.
func (r *Renderer) noteAnswer(from, to int) int {
	if from == 0 || !r.activityFlat[from-1].IsHumanSteering() {
		return -1
	}
	for i := from; i < to; i++ {
		if msg := r.activityFlat[i]; msg.Role == conversation.RoleAssistant && !r.activityInvisible(msg) {
			return i
		}
	}
	return -1
}

// foldsTurn reports whether [from, to) is worth a line of its own: it has work
// and at least one text. Work alone already is one line.
func (r *Renderer) foldsTurn(from, to int) bool {
	text, work := false, false
	for _, msg := range r.activityFlat[from:to] {
		if r.activityInvisible(msg) {
			continue
		}
		if r.activityEligibleCached(msg) {
			work = true
		} else {
			text = true
		}
		if text && work {
			return true
		}
	}
	return false
}

// turnFold is the line of a finished turn. It hides flat rows [start, end).
type turnFold struct {
	id         string
	start, end int
	summary    workSummary
}

const turnFoldPrefix = "turn:"

// turnFoldItem is the line for the flat rows [from, to) before the text at to.
// The text names it: an earlier page of history can add rows at its start.
func (r *Renderer) turnFoldItem(from, to int, previous map[string]*renderItem) renderItem {
	messages := r.activityFlat
	fold := &turnFold{id: turnFoldPrefix + messages[to].InternalID, start: from, end: to}
	fold.summary = r.workSummary(messages[from:to])
	began := messages[from].Time
	if from > 0 && messages[from-1].Role == conversation.RoleUser {
		began = messages[from-1].Time
	}
	if ended := messages[to].Time; !began.IsZero() && ended.After(began) {
		fold.summary.worked = ended.Sub(began)
	}
	before, ok := previous[fold.id]
	if !ok {
		return renderItem{ID: fold.id, Height: 2, Dirty: true, Data: fold}
	}
	item := *before
	old, ok := item.Data.(*turnFold)
	item.Dirty = item.Dirty || !ok || !old.summary.equal(fold.summary)
	item.Data = fold
	return item
}

// toggleTurnFold opens or closes a finished turn.
func (r *Renderer) toggleTurnFold(fold *turnFold) {
	if open := !r.expanded[fold.id]; open && r.hold != nil {
		r.hold.opened = r.activityFlat[fold.end].InternalID // the answer below it
	}
	if r.expanded[fold.id] {
		delete(r.expanded, fold.id)
		r.closeWork(r.activityFlat[fold.start:fold.end])
	} else {
		r.expanded[fold.id] = true
	}
	r.vl.InvalidateItem(fold.id)
	r.deriveActivityItems(fold.start, 1, nil)
}

// closeWork closes what the person or a search opened in messages.
func (r *Renderer) closeWork(messages []*conversation.ChatMessage) {
	for _, msg := range messages {
		if r.expanded[msg.InternalID] || r.search.foundBody(msg.InternalID) {
			msg.CachedLines = nil
		}
		delete(r.expanded, msg.InternalID)
		delete(r.expanded, "activity:"+msg.InternalID)
		r.search.forget(msg.InternalID)
	}
}

// openTurnOf opens the finished turn that hides the message, for a jump to it.
func (r *Renderer) openTurnOf(id string) {
	if index := r.itemOfMessage(id); index >= 0 {
		if fold, ok := r.vl.Item(index).Data.(*turnFold); ok && !r.expanded[fold.id] {
			r.toggleTurnFold(fold)
		}
	}
}

// itemOfMessage is the item that shows or hides a message, or -1.
func (r *Renderer) itemOfMessage(id string) int {
	if id == "" || len(r.activityItemStart) != r.vl.ItemCount() {
		return -1
	}
	flat := slices.IndexFunc(r.activityFlat, func(msg *conversation.ChatMessage) bool { return msg.InternalID == id })
	if flat < 0 {
		return -1
	}
	return sort.SearchInts(r.activityItemStart, flat+1) - 1
}

// briefSuppressesHeader keeps the header of a reply only where it says
// something new: another model wrote it, or it is only a part. A bar marks the
// person's messages.
func (r *Renderer) briefSuppressesHeader(index int) bool {
	current := r.sync.Messages[index]
	if current.Role != conversation.RoleAssistant {
		return current.Role == conversation.RoleUser
	}
	if current.Incomplete {
		return false
	}
	for _, previous := range slices.Backward(r.sync.Messages[:index]) {
		if previous.Role == conversation.RoleAssistant && previous.ModelID != "" {
			return current.ModelID == "" || previous.ModelID == current.ModelID
		}
	}
	return true
}

// briefProgress reports a text of the turn that still runs. The answer is not
// there yet, so the text has no time and no actions of its own.
func (r *Renderer) briefProgress(msg *conversation.ChatMessage) bool {
	if !r.brief || !r.working || msg.Role != conversation.RoleAssistant {
		return false
	}
	for _, current := range slices.Backward(r.activityFlat) {
		if current.InternalID == msg.InternalID {
			return true
		}
		if current.Role == conversation.RoleUser && !current.PendingSteering && !isCollaborationRow(current) {
			return false
		}
	}
	return true // it has just arrived
}

// workOutcome is how a call ended.
type workOutcome uint8

const (
	workDone workOutcome = iota
	workFailed
	workStopped
)

func workOutcomeOf(msg *conversation.ChatMessage) workOutcome {
	if isCommandOutcome(msg) {
		if info := msg.Collaboration.Command; info != nil {
			switch {
			case info.Status == "killed":
				return workStopped
			case info.TimedOut || info.Uncertain || info.Status == "failed" || info.ExitKnown && info.ExitCode != 0:
				return workFailed
			}
		}
		return workDone
	}
	if msg.Role != conversation.RoleTool || activityRunning(msg) {
		return workDone
	}
	switch msg.ToolStatus {
	case conversation.ToolStatusCancelled, "interrupted":
		return workStopped
	case conversation.ToolStatusError:
		return workFailed
	}
	if msg.ToolOutcome.Unsuccessful() {
		return workFailed
	}
	if result, ok := toolargs.ParseCommandResult(msg.ToolName, msg.Content); ok {
		switch {
		case result.Cancelled:
			return workStopped
		case result.Failed() && msg.ToolName != "read_async_output":
			return workFailed
		}
		return workDone
	}
	if strings.HasPrefix(msg.Content, "Error:") || strings.HasPrefix(msg.Content, "Command failed") {
		return workFailed
	}
	if msg.ToolName == "agent_wait" {
		if known, success := tools.CollaborationResultSucceeded(msg.ToolName, msg.Content); known && !success {
			return workFailed
		}
	}
	return workDone
}
