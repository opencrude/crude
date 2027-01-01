package chatprojection

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/metrics"
	"crude/tui/perf"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/tools"
	"crude/tui/ui"
	"crude/types/conversation"
)

var nextRendererSourceID atomic.Uint64

type SubPaneContentFn func(paneID string, width, maxH, spinFrame int, expanded bool) []SubPaneLine

type Renderer struct {
	actions messageActions // Copy and Read aloud beside the time (message_actions.go)
	// pad is the shell's side padding (SetContentPad), used once padSet.
	pad              int
	padSet           bool
	phone            bool // SetPhone
	lastReply        *conversation.ChatMessage
	lastReplyVersion uint64
	lastReplySource  *MessageSync
	vl               itemList
	extScroll        *ui.ScrollModel
	paneScroll       *ui.ScrollModel
	sync             *MessageSync
	compact          *CompactToolRows // allocated only by a compact child view
	theme            *theme.Theme
	sourceID         uint64
	// renderSeq stamps every item render. It never repeats within this
	// Renderer, so a replaced item cannot reuse the stamp of the one it
	// replaced.
	renderSeq uint64

	chatAreaTop    int
	chatAreaHeight int

	mdRenderers  map[int]*rendering.MarkdownRenderer
	width        int
	height       int
	username     string
	streaming    bool
	spinFrame    int
	activeTyping bool
	phase        string
	lastWork     lastWork
	projectRoot  string
	projectPaths *rendering.ProjectPaths
	// pictures prepares the images that messages name. pictureMessages are
	// the messages that named images, mapped to whether one was still being
	// prepared; only they render again when pictures change.
	pictures        PictureSource
	pictureMessages map[string]pictureMessage

	lastScrollbarW   int
	subPaneContentFn SubPaneContentFn
	paneLineMap      []PaneLineInfo
	paneScrollbarW   int
	nativeCache      map[string][]PaintLine
	tokens           *ui.TokenSet
	// Only the active message retains its streamed Markdown body.
	streamCache streamBodyCache
	// Only the active thought retains its body between frames (thought_body.go).
	thought        thoughtBody
	thoughtWork    *thoughtWork
	markdownReflow markdownReflowCache
	// thinkingBodyOnly is enabled for retained PaneThinking projections. The
	// parent pane owns lifecycle/disclosure chrome; this renderer supplies only
	// wrapped reasoning body rows and cursor/strike styling.
	thinkingBodyOnly bool
	// expanded records user-expanded messages; the absence of an ID means the
	// deterministic default applies (see disclosure.go). Disclosure is TUI
	// presentation state only: never persisted.
	expanded map[string]bool
	// brief is the compact view (brief.go). working says the agent runs a
	// turn, foldHeld that the reader is still in the turn that just ended,
	// and foldLimit is the flat row before which finished work is folded.
	brief, working, foldHeld bool
	foldLimit                int
	hold                     *heldRow   // an item the next export keeps in place
	search                   foldSearch // opens the folds that hold a match (fold_search.go)
	selected                 selectedRows
	activityMessages         map[string]*conversation.ChatMessage   // transient batch children, keyed by stable call ID
	activityParents          map[string]string                      // leaf ID to its retained group
	revealMessage            string                                 // explicit jump, applied with final render geometry
	activityBatches          map[string][]*conversation.ChatMessage // rebuilt only when the canonical batch changes
	// eligibility memoizes activityEligible per retained message. Grouping is
	// rederived on every source sync, but a settled result's payload verdict
	// is immutable, so dense transcripts must not reparse it per event.
	eligibility map[*conversation.ChatMessage]eligibilityMemo
	// plans holds which plan messages a later one of the same plan replaced,
	// derived once per transcript change (see planMessageSuperseded).
	plans planSupersession
	// Retained activity build state (see syncActivityItems): the canonical
	// list it was built from, the flattened rows with each canonical row's
	// start, each item's first flat row, and the recent-round window start.
	activityCanon          []*conversation.ChatMessage
	activityFlat           []*conversation.ChatMessage
	activityFlatStart      []int
	activityItemStart      []int
	activityParallel       map[string]bool
	activityRecentStart    int
	activityRecentRounds   map[string]bool
	activityRoundFirst     map[string]int
	commandOrigins         map[string]commandOrigin
	commandSettlements     map[string]commandSettlement
	commandRefs            map[string][]string
	exportSnapshot         MessageRowsSnapshot
	exportStructureChanged bool // activity identities changed since the last export
	exportRevision         uint64
	exportWidth            int
	exportScrollbarW       int
	exportGeneration       uint64
	exportScrollY          int
	exportViewportH        int
	lazyWidthReflow        bool
	// materializing is set while offscreen items still await their first
	// render at this width; each export advances them within a time budget.
	materializing  bool
	materializedAt time.Time // last export that advanced materialization
	// MaterializeBudget bounds offscreen rendering per export; zero uses
	// DefaultMaterializeBudget and a negative value renders everything in
	// the export that needs it.
	MaterializeBudget time.Duration
	// MaterializeClock reads the time that MaterializeBudget measures; nil
	// uses time.Now. The Windows clock advances only every 0.5 to 15.6 ms,
	// so a test that needs the budget to run out supplies a clock that moves.
	MaterializeClock func() time.Time
	frameSensitive   map[string]struct{}
	// pending items render again on every frame until their budgeted work
	// (a long thought's blocks, a pane's content) is done; pendingAt is the
	// last frame that rendered one.
	pending          map[string]struct{}
	pendingAt        time.Time
	thinkingPanes    map[string]string
	thinkingOriginal map[string]conversation.ChatMessage
}

type MessageRowsSnapshot struct {
	// Rows are borrowed on the UI goroutine and may change on the next export.
	Rows          []MessageRow
	PaneLineMap   []PaneLineInfo
	ContentHeight int
	// SourceID identifies the retained Renderer that produced this snapshot.
	// Generation is renderer-local, so two session projections can both emit
	// generation one and still require the shared shell chat to replace rows.
	SourceID   uint64
	Generation uint64
	// BaseGeneration is the export that ChangedIndices and StructureChanged
	// are relative to. A consumer that did not install exactly that
	// generation (a hidden tab, or a frame that exported twice) missed
	// changes and must rebuild from Rows instead of applying the delta.
	BaseGeneration   uint64
	ChangedIndices   []int
	StructureChanged bool
}

// SetThinkingBodyOnly switches retained thinking-pane projections between
// full chat blocks and body-only rows. It is presentation state owned by TUI.
func (r *Renderer) SetThinkingBodyOnly(v bool) {
	if r.thinkingBodyOnly == v {
		return
	}
	r.thinkingBodyOnly = v
	r.InvalidateAllMessages()
}

func NewRenderer(t *theme.Theme) *Renderer {
	r := &Renderer{
		theme:          t,
		sourceID:       nextRendererSourceID.Add(1),
		vl:             *newItemList(),
		sync:           NewMessageSync(),
		nativeCache:    make(map[string][]PaintLine),
		expanded:       make(map[string]bool),
		frameSensitive: make(map[string]struct{}),
	}
	r.tokens = ui.NewTokenSet(t)
	return r
}

func (r *Renderer) invalidateMessageCache(msg *conversation.ChatMessage) {
	if msg == nil {
		return
	}
	msg.CachedLines = nil
	delete(r.nativeCache, msg.InternalID)
}

// BindScroll attaches the authoritative shellchat ScrollModel for main chat.
func (r *Renderer) BindScroll(scroll *ui.ScrollModel) {
	r.extScroll = scroll
}

// BindPaneScroll attaches the per-subpane ScrollModel for nested gutter geometry.
func (r *Renderer) BindPaneScroll(scroll *ui.ScrollModel) {
	r.paneScroll = scroll
}

// authoritativeScroll is the single scroll model all mutations must target.
// Main-chat export binds extScroll; nested/detached rendering uses paneScroll only.
func (r *Renderer) authoritativeScroll() *ui.ScrollModel {
	if r.extScroll != nil {
		return r.extScroll
	}
	return r.paneScroll
}

func (r *Renderer) autoScroll() bool {
	if scroll := r.authoritativeScroll(); scroll != nil {
		return scroll.AutoScroll()
	}
	return true
}

func (r *Renderer) setAutoScroll(v bool) {
	if scroll := r.authoritativeScroll(); scroll != nil {
		scroll.SetAutoScroll(v)
	}
}

// ScrollToTop initializes a newly hydrated review at its assignment. Live
// projections retain their existing scroll state across minimize/restore.
func (r *Renderer) ScrollToTop() {
	r.setAutoScroll(false)
	if scroll := r.authoritativeScroll(); scroll != nil {
		scroll.ScrollTo(0)
	}
	r.vl.ScrollTo(0)
}

func (r *Renderer) syncScrollToVL() {
	if scroll := r.authoritativeScroll(); scroll != nil {
		r.vl.ScrollTo(scroll.Offset())
	} else {
		r.vl.ClampScroll()
	}
}

func (r *Renderer) syncScrollFromVL() {
	if scroll := r.authoritativeScroll(); scroll != nil {
		scroll.ScrollTo(r.vl.ScrollY())
	}
}

func (r *Renderer) effectiveScrollY() int {
	if scroll := r.authoritativeScroll(); scroll != nil {
		return scroll.Offset()
	}
	return r.vl.ScrollY()
}

func (r *Renderer) nextMsgID() string {
	return r.sync.NextMsgID()
}

func (r *Renderer) bumpVersion() {
	// Direct renderer mutations have no workspace sync result.
	r.compact = nil
	r.sync.BumpVersion()
}

func (r *Renderer) Version() uint64 {
	return r.sync.Version()
}

func (r *Renderer) SetSubPaneContentFn(fn SubPaneContentFn) {
	r.subPaneContentFn = fn
}

func (r *Renderer) PaneLineMap() []PaneLineInfo {
	return r.paneLineMap
}

// SetPaneScrollbarWidth sets the columns a nested pane scrollbar reserves.
// Only pane rows give up those columns, so a thinking pane that starts or
// stops overflowing re-renders itself and never reflows the transcript.
func (r *Renderer) SetPaneScrollbarWidth(w int) bool {
	w = max(0, w)
	if w == r.paneScrollbarW {
		return false
	}
	r.paneScrollbarW = w
	for _, msg := range r.sync.Messages {
		if msg.SubPaneID != "" {
			r.invalidatePaneRow(msg)
		}
	}
	return true
}

func (r *Renderer) PaneScrollbarWidth() int {
	return r.paneScrollbarW
}

func (r *Renderer) SetTheme(t *theme.Theme) {
	if t != nil {
		r.theme = t
		if r.tokens == nil {
			r.tokens = ui.NewTokenSet(t)
		} else {
			r.tokens.Rebuild(t)
		}
		r.InvalidateAllMessages()
		r.mdRenderers = nil
		r.markdownReflow = markdownReflowCache{}
	}
}

// Tokens returns the renderer's resolved TokenSet, rebuilt on theme changes.
// Used by the ANSI bridge to map known colours back to semantic roles.
func (r *Renderer) Tokens() *ui.TokenSet {
	if r == nil {
		return nil
	}
	if r.tokens == nil && r.theme != nil {
		r.tokens = ui.NewTokenSet(r.theme)
	}
	return r.tokens
}

func (r *Renderer) Theme() *theme.Theme {
	if r == nil {
		return nil
	}
	return r.theme
}

func (r *Renderer) SetUsername(name string) {
	if r.username != name {
		r.username = name
		r.InvalidateAllMessages()
	}
}

// SetProjectRoot binds display-only paths and links to this workspace. A root
// change invalidates retained rows; clock ticks and ordinary renders do not.
func (r *Renderer) SetProjectRoot(root string) {
	if r.projectRoot == root {
		return
	}
	r.projectRoot = root
	r.projectPaths = rendering.NewProjectPaths(root)
	r.mdRenderers = nil
	r.markdownReflow = markdownReflowCache{}
	if len(r.sync.Messages) > 0 {
		r.InvalidateAllMessages()
		r.bumpVersion()
	}
}

// SetPictures gives the renderer the pictures of the images that messages
// name. Messages that named images render again.
func (r *Renderer) SetPictures(pictures PictureSource) {
	if r.pictures == pictures {
		return
	}
	r.pictures = pictures
	r.PicturesChanged()
}

// PicturesReady renders again the messages whose images were still being
// prepared. It reports whether any message changed.
func (r *Renderer) PicturesReady() bool { return r.invalidatePictureMessages(true) }

// PicturesChanged renders again every message that named images, after the
// terminal's graphics or the theme changed. It reports whether any changed.
func (r *Renderer) PicturesChanged() bool { return r.invalidatePictureMessages(false) }

func (r *Renderer) invalidatePictureMessages(pendingOnly bool) bool {
	if len(r.pictureMessages) == 0 {
		return false
	}
	changed := false
	for id, state := range r.pictureMessages {
		msg := r.MessageByID(id)
		if msg == nil {
			delete(r.pictureMessages, id)
		} else if state.pending || !pendingOnly {
			if pendingOnly {
				state.pending = false
				r.pictureMessages[id] = state
			} else {
				delete(r.pictureMessages, id)
			}
			if r.streamCache.id == id {
				// Invalidate only the measured prefix. A token can arrive before
				// this wake is painted and must not forget the owning message.
				r.streamCache.prefix, r.streamCache.head = "", messageLines{}
			}
			r.invalidatePaneRow(msg)
			changed = true
		}
	}
	if changed {
		r.bumpVersion()
	}
	return changed
}

// notePictures records a message that named images.
func (r *Renderer) notePictures(id string, state pictureMessage) {
	if r.pictureMessages == nil {
		r.pictureMessages = make(map[string]pictureMessage)
	}
	// A streaming prefix can grow beyond both the raster and parse caches.
	// Keep its measured sizes until the final document takes over.
	if !state.pending && (!r.streaming || r.streamCache.id != id) {
		state.layout = nil
	}
	r.pictureMessages[id] = state
}

func (r *Renderer) SetSize(w, h int) {
	w = max(0, w)
	h = max(0, h)
	if r.width != w {
		r.invalidateGeometry()
	}
	r.width = w
	r.height = h
	r.vl.SetViewport(r.chatAreaHeight)
}

// SetContentPad sets the side padding of the chat, which the shell owns:
// the theme's, or the phone margin on a phone. Text wraps inside it.
func (r *Renderer) SetContentPad(pad int) {
	pad = max(0, pad)
	if r.padSet && r.pad == pad {
		return
	}
	r.pad, r.padSet = pad, true
	r.invalidateGeometry()
}

// SetPhone lays the chat out for a finger on a phone: the scrollbar stands in
// the side margin, so text keeps its width when the chat gets longer than the
// screen, and each opened call has a row of space to be tapped.
func (r *Renderer) SetPhone(phone bool) {
	if r.phone != phone {
		r.phone = phone
		r.invalidateGeometry()
	}
}

// contentPad is the side padding of the chat: SetContentPad's, else the
// theme's.
func (r *Renderer) contentPad() int {
	if r.padSet {
		return r.pad
	}
	return max(0, r.theme.Spacing.PadLR)
}

// invalidateGeometry drops everything laid out for the old text width.
func (r *Renderer) invalidateGeometry() {
	if r.exportSnapshot.Generation != 0 {
		r.lazyWidthReflow = true
	}
	for i := range r.sync.Messages {
		r.sync.Messages[i].CachedLines = nil
	}
	r.streamCache = streamBodyCache{}
	r.thought = thoughtBody{}
	// Renderers are keyed by width. Keep the last few, so that a pane
	// that toggles between two widths does not build them again.
	if len(r.mdRenderers) >= 4 {
		r.mdRenderers = nil
	}
	r.vl.InvalidateHeights()
	r.vl.InvalidateAll()
}

func (r *Renderer) SetChatAreaBounds(top, height int) {
	r.chatAreaTop = top
	r.chatAreaHeight = height
	r.vl.SetViewport(height)
	if r.extScroll == nil && r.paneScroll != nil {
		r.paneScroll.SetViewport(height)
	}
}

// AppendMessage adds a message to the transcript and assigns it an id when it has none.
func (r *Renderer) AppendMessage(msg conversation.ChatMessage) {
	r.invalidateStreamingCursorOwner()
	msgCopy := msg
	if msgCopy.InternalID == "" {
		msgCopy.InternalID = r.nextMsgID()
	}
	r.sync.MsgByID[msgCopy.InternalID] = &msgCopy
	if msgCopy.ToolID != "" {
		r.sync.MsgByID[msgCopy.ToolID] = &msgCopy
	}
	r.sync.Messages = append(r.sync.Messages, &msgCopy)
	r.bumpVersion()
	// Group membership can change when a neighboring thought or tool arrives.
	r.syncActivityItems([]string{msgCopy.InternalID})
}

func (r *Renderer) AppendToken(token string) {
	if len(r.sync.Messages) == 0 {
		return
	}
	last := r.sync.Messages[len(r.sync.Messages)-1]
	if last.Role != conversation.RoleAssistant {
		return
	}
	last.Content += token
	r.sync.BumpVersion() // assistant text has no compact tool rows
	last.CachedLines = nil

	r.vl.InvalidateItem(last.InternalID)
}

func (r *Renderer) AppendThinking(s string) {
	if len(r.sync.Messages) > 0 {
		last := r.sync.Messages[len(r.sync.Messages)-1]
		if last.Role == conversation.RoleThinking && last.ThinkingActive {
			last.Content += s
			r.bumpVersion()
			last.CachedLines = nil
			r.syncActivityItems([]string{last.InternalID})
			return
		}
	}
	for _, msg := range r.sync.Messages {
		if msg.ThinkingActive {
			msg.ThinkingActive = false
			r.bumpVersion()
			msg.CachedLines = nil
		}
	}
	r.invalidateStreamingCursorOwner()
	newMsg := &conversation.ChatMessage{
		InternalID:     r.nextMsgID(),
		Role:           conversation.RoleThinking,
		Content:        s,
		Time:           time.Now(),
		ThinkingActive: true,
	}
	r.sync.MsgByID[newMsg.InternalID] = newMsg
	r.sync.Messages = append(r.sync.Messages, newMsg)
	r.bumpVersion()
	r.syncActivityItems([]string{newMsg.InternalID})
}

func toIntField(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case int64:
		return int(n)
	}
	return 0
}

func (r *Renderer) findToolMsg(internalID, toolID string) *conversation.ChatMessage {
	if internalID != "" {
		if msg, ok := r.sync.MsgByID[internalID]; ok {
			return msg
		}
	}
	if toolID != "" {
		if msg, ok := r.sync.MsgByID[toolID]; ok {
			return msg
		}
	}
	return nil
}

func (r *Renderer) UpdateToolStreaming(toolID, internalID, name string, data map[string]any) {
	target, _ := data["target"].(string)
	estTokens := toIntField(data["tool_est_tokens"])
	contentLines := toIntField(data["content_lines_int"])
	oldLines := toIntField(data["old_lines_int"])
	newLines := toIntField(data["new_lines_int"])

	previewPhase := conversation.ToolPreviewPreparing
	if target != "" || contentLines > 0 || oldLines > 0 || newLines > 0 || estTokens > 0 {
		previewPhase = conversation.ToolPreviewStreaming
	}

	if msg := r.findToolMsg(internalID, toolID); msg != nil {
		if msg.ToolStatus == "success" || msg.ToolStatus == "error" || msg.ToolStatus == conversation.ToolStatusCancelled {
		} else {
			if v, ok := data["content"]; ok {
				if s, ok := v.(string); ok {
					msg.Content = s
				}
			}
			if v, ok := data["tool_est_tokens"]; ok {
				msg.ToolEstTokens = toIntField(v)
			}
			if v, ok := data["lived_added"]; ok {
				msg.ToolLivedAdded = toIntField(v)
			}
			if v, ok := data["lived_removed"]; ok {
				msg.ToolLivedRemoved = toIntField(v)
			}
			if target != "" {
				msg.ToolProgressLabel = target
			}
			if contentLines > 0 {
				msg.ToolLivedAdded = contentLines
			}
			if oldLines > 0 {
				msg.ToolLivedRemoved = oldLines
			}
			if newLines > 0 {
				msg.ToolLivedAdded = newLines
			}
			msg.ToolPreviewPhase = previewPhase
			msg.ToolProgressPhase = "streaming"
			msg.ToolProgressMessage = ""
			r.bumpVersion()
			msg.CachedLines = nil
			if toolID != "" && msg.ToolID == "" {
				if existing, ok := r.sync.MsgByID[toolID]; !ok || existing == msg {
					msg.ToolID = toolID
					r.sync.MsgByID[toolID] = msg
				}
			}
			r.syncActivityItems([]string{msg.InternalID})
			return
		}
	}

	id := internalID
	if id == "" || r.sync.MsgByID[id] != nil {
		id = r.nextMsgID()
	}
	msg := &conversation.ChatMessage{
		InternalID:        id,
		Role:              conversation.RoleTool,
		Time:              time.Now(),
		ToolName:          name,
		ToolID:            toolID,
		ToolArgs:          "",
		ToolStatus:        "streaming",
		ToolIndex:         len(r.sync.Messages),
		ToolProgressPhase: "streaming",
		ToolPreviewPhase:  previewPhase,
		ToolProgressLabel: target,
		ToolEstTokens:     estTokens,
		ToolLivedAdded:    contentLines,
		ToolLivedRemoved:  oldLines,
		ToolStartTime:     time.Now(),
	}
	if newLines > 0 {
		msg.ToolLivedAdded = newLines
	}
	r.invalidateStreamingCursorOwner()
	r.sync.MsgByID[msg.InternalID] = msg
	if toolID != "" {
		r.sync.MsgByID[toolID] = msg
	}
	r.sync.Messages = append(r.sync.Messages, msg)
	r.bumpVersion()
	r.syncActivityItems([]string{msg.InternalID})
}

func (r *Renderer) UpdateToolCall(toolID, internalID, name, argsCompact string) {
	if msg := r.findToolMsg(internalID, toolID); msg != nil {
		if msg.ToolStatus == "success" || msg.ToolStatus == "error" || msg.ToolStatus == conversation.ToolStatusCancelled {
		} else {
			msg.ToolStatus = "calling"
			msg.ToolArgs = argsCompact
			msg.Content = name + " " + argsCompact
			msg.ToolPreviewPhase = conversation.ToolPreviewStreaming
			msg.ToolProgressPhase = ""
			msg.ToolProgressMessage = ""
			if msg.ToolProgressLabel == "" {
				msg.ToolProgressLabel = argsCompact
			}
			r.bumpVersion()
			msg.CachedLines = nil
			if toolID != "" && msg.ToolID == "" {
				if existing, ok := r.sync.MsgByID[toolID]; !ok || existing == msg {
					msg.ToolID = toolID
					r.sync.MsgByID[toolID] = msg
				}
			}
			r.syncActivityItems([]string{msg.InternalID})
			return
		}
	}

	id := internalID
	if id == "" || r.sync.MsgByID[id] != nil {
		id = r.nextMsgID()
	}
	msg := &conversation.ChatMessage{
		InternalID:        id,
		Role:              conversation.RoleTool,
		Content:           name + " " + argsCompact,
		Time:              time.Now(),
		ToolName:          name,
		ToolID:            toolID,
		ToolArgs:          argsCompact,
		ToolStatus:        "calling",
		ToolIndex:         len(r.sync.Messages),
		ToolPreviewPhase:  conversation.ToolPreviewStreaming,
		ToolProgressLabel: argsCompact,
		ToolStartTime:     time.Now(),
	}
	r.invalidateStreamingCursorOwner()
	r.sync.MsgByID[msg.InternalID] = msg
	if toolID != "" {
		r.sync.MsgByID[toolID] = msg
	}
	r.sync.Messages = append(r.sync.Messages, msg)
	r.bumpVersion()
	r.syncActivityItems([]string{msg.InternalID})
}

func (r *Renderer) UpdateToolProgress(toolID, internalID, name, phase, message, path string, linesAdded, linesRemoved, estTokens int) {
	msg := r.findToolMsg(internalID, toolID)
	if msg == nil {
		return
	}
	if msg.ToolStatus != "calling" && msg.ToolStatus != "streaming" && msg.ToolStatus != "success" {
		return
	}
	msg.ToolProgressPhase = phase
	msg.ToolProgressMessage = message
	if path != "" {
		msg.ToolProgressLabel = path
	}
	if toolID != "" && msg.ToolID == "" {
		if existing, ok := r.sync.MsgByID[toolID]; !ok || existing == msg {
			msg.ToolID = toolID
			r.sync.MsgByID[toolID] = msg
		}
	}
	switch phase {
	case "done":
		msg.ToolLivedAdded = linesAdded
		msg.ToolLivedRemoved = linesRemoved
		msg.ToolPreviewPhase = conversation.ToolPreviewDone
		if !msg.ToolStartTime.IsZero() {
			msg.ToolDuration = time.Since(msg.ToolStartTime)
		}
		if estTokens > 0 {
			msg.ToolEstTokens = estTokens
		}
	case "error":
		msg.ToolPreviewPhase = conversation.ToolPreviewError
		if linesAdded > 0 {
			msg.ToolLivedAdded = linesAdded
		}
		if linesRemoved > 0 {
			msg.ToolLivedRemoved = linesRemoved
		}
		if estTokens > 0 {
			msg.ToolEstTokens = estTokens
		}
	}
	r.bumpVersion()
	msg.CachedLines = nil
	r.syncActivityItems([]string{msg.InternalID})
}

func (r *Renderer) UpdateToolResult(toolID, internalID, name, result string, isError bool, estTokens, linesAdded, linesRemoved int) {
	msg := r.findToolMsg(internalID, toolID)
	if msg == nil {
		return
	}
	if msg.ToolStatus != "calling" && msg.ToolStatus != "streaming" {
		return
	}
	if isError {
		msg.ToolStatus = "error"
	} else {
		msg.ToolStatus = "success"
	}
	msg.ToolPreviewPhase = conversation.ToolPreviewDone
	msg.ToolProgressPhase = ""
	msg.ToolProgressMessage = ""
	if !msg.ToolStartTime.IsZero() {
		msg.ToolDuration = time.Since(msg.ToolStartTime)
	}
	if estTokens > 0 {
		msg.ToolEstTokens = estTokens
	}
	if linesAdded > 0 || linesRemoved > 0 {
		msg.ToolLivedAdded = linesAdded
		msg.ToolLivedRemoved = linesRemoved
	}
	msg.CachedLines = nil
	if result != "" {
		msg.Content = result
	} else {
		msg.Content = msg.ToolName + " " + msg.ToolArgs
	}
	r.bumpVersion()
	msg.CachedLines = nil
	r.syncActivityItems([]string{msg.InternalID})
}

// SetToolPermTag sets the PermTag on a tool message matched by toolID.
func (r *Renderer) SetToolPermTag(toolID, internalID, tag string) {
	msg := r.findToolMsg(internalID, toolID)
	if msg == nil {
		return
	}
	msg.PermTag = tag
	r.bumpVersion()
	msg.CachedLines = nil
	r.syncActivityItems([]string{msg.InternalID})
}

func (r *Renderer) MarkStreamingToolsCancelled() {
	var changed []string
	for _, msg := range r.sync.Messages {
		if msg.ToolStatus == "streaming" || msg.ToolStatus == "calling" {
			msg.ToolStatus = conversation.ToolStatusCancelled
			msg.ToolPreviewPhase = conversation.ToolPreviewDone
			msg.ToolProgressPhase = ""
			msg.ToolProgressMessage = ""
			msg.CachedLines = nil
			changed = append(changed, msg.InternalID)
		}
	}
	if len(changed) > 0 {
		r.bumpVersion()
		r.syncActivityItems(changed)
	}
}

func (r *Renderer) MarkAllThinkingDone() {
	var changed []string
	for _, msg := range r.sync.Messages {
		if msg.Role == conversation.RoleThinking {
			msg.ThinkingActive = false
			msg.ThinkingInterrupted = false
			msg.CachedLines = nil
			changed = append(changed, msg.InternalID)
		}
	}
	if len(changed) > 0 {
		r.bumpVersion()
		r.syncActivityItems(changed)
	}
}

func (r *Renderer) MarkAllThinkingInterrupted() {
	var changed []string
	for _, msg := range r.sync.Messages {
		if msg.Role == conversation.RoleThinking && msg.ThinkingActive {
			msg.ThinkingActive = false
			msg.ThinkingInterrupted = true
			msg.CachedLines = nil
			changed = append(changed, msg.InternalID)
		} else if msg.Role == conversation.RoleThinking {
			msg.ThinkingActive = false
			changed = append(changed, msg.InternalID)
		}
	}
	if len(changed) > 0 {
		r.bumpVersion()
		r.syncActivityItems(changed)
	}
}

func (r *Renderer) RemoveActiveThinking() string {
	var content string
	var keep []*conversation.ChatMessage
	for _, msg := range r.sync.Messages {
		if msg.Role == conversation.RoleThinking && msg.ThinkingActive {
			content = msg.Content
			delete(r.sync.MsgByID, msg.InternalID)
			delete(r.pictureMessages, msg.InternalID)
			continue
		}
		keep = append(keep, msg)
	}
	if len(keep) != len(r.sync.Messages) {
		r.sync.Messages = keep
		for _, msg := range r.sync.Messages {
			msg.CachedLines = nil
		}
		r.bumpVersion()
		r.RebuildItems()
	}
	return content
}

func (r *Renderer) InvalidateCache() {
	perf.MarkCacheInvalidation()
	for _, msg := range r.sync.Messages {
		if msg.Role == conversation.RoleTool && (msg.ToolStatus == "streaming" || msg.ToolStatus == "calling") {
			msg.CachedLines = nil
			r.vl.InvalidateItem(msg.InternalID)
			if _, ok := r.vl.byID["activity:"+msg.InternalID]; ok {
				r.vl.InvalidateItem("activity:" + msg.InternalID)
			}
		}
		if msg.Role == conversation.RoleThinking && msg.ThinkingActive {
			msg.CachedLines = nil
			r.vl.InvalidateItem(msg.InternalID)
		}
		if msg.Role == conversation.RoleStatus && lifecycleMessageFrameSensitive(*msg) {
			msg.CachedLines = nil
			r.vl.InvalidateItem(msg.InternalID)
		}
	}
	// The trailing assistant message only needs per-tick invalidation while
	// its stream is live: mid-stream it is the streaming cursor (never cached
	// anyway), but once idle the unconditional drop here forced a full
	// re-render of the session's largest message on every tick, forever.
	// Active thinking rows are already covered by the loop above.
	if r.streaming && len(r.sync.Messages) > 0 {
		last := r.sync.Messages[len(r.sync.Messages)-1]
		if last.Role == conversation.RoleAssistant {
			last.CachedLines = nil
			r.vl.InvalidateItem(last.InternalID)
		}
	}
}

// InvalidateWidthProfile drops every width-derived row, wrap, and virtual-list
// measurement. Unlike InvalidateCache, this includes completed static messages.
func (r *Renderer) InvalidateWidthProfile() {
	r.compact = nil
	r.markdownReflow = markdownReflowCache{}
	r.thought = thoughtBody{}
	for _, msg := range r.sync.Messages {
		msg.CachedLines = nil
		r.vl.InvalidateItem(msg.InternalID)
	}
}

func (r *Renderer) SetStreaming(s bool) {
	if r.streaming == s {
		return
	}
	if s {
		// Live streaming is expected work in the perf sentinel's eyes.
		perf.NoteActivity()
	}
	for _, message := range slices.Backward(r.sync.Messages) {

		if message.WaitingAtTail() {
			continue
		}
		if message.Role == conversation.RoleAssistant {
			message.CachedLines = nil
			r.vl.InvalidateItem(message.InternalID)
		}
		break
	}
	r.streaming = s
	if !s {
		r.streamCache = streamBodyCache{}
	}
}

func (r *Renderer) EndStreamingCursor() {
	r.SetStreaming(false)
}

func (r *Renderer) SetSpinFrame(f int) {
	phaseChanged := ui.ActivityDot(r.spinFrame) != ui.ActivityDot(f)
	if !phaseChanged && r.spinFrame/1000 == f/1000 {
		r.spinFrame = f
		return
	}
	r.spinFrame = f
	for id := range r.frameSensitive {
		message := r.sync.MsgByID[id]
		if !phaseChanged && (message == nil || message.Recovery == nil) {
			continue
		}
		if message != nil {
			if message.Recovery == nil {
				message.CachedLines = nil
			}
		}
		r.vl.InvalidateItem(id)
	}
}

func (r *Renderer) setFrameSensitive(id string, sensitive bool) {
	if sensitive {
		r.frameSensitive[id] = struct{}{}
	} else {
		delete(r.frameSensitive, id)
	}
}

func (r *Renderer) SetActiveTyping(v bool) {
	if r.activeTyping == v {
		return
	}
	r.activeTyping = v
	if id := r.streamingCursorOwnerID(); id != "" {
		if message := r.sync.MsgByID[id]; message != nil {
			message.CachedLines = nil
		}
		r.vl.InvalidateItem(id)
	}
}

func (r *Renderer) SetPhase(p string) {
	if r.phase == p {
		return
	}
	r.phase = p
	for _, message := range r.sync.Messages {
		if message != nil && message.Role == conversation.RoleTool && toolRowFrameSensitive(*message) {
			message.CachedLines = nil
			r.vl.InvalidateItem(message.InternalID)
		}
	}
}

func (r *Renderer) ScrollToBottom() {
	r.setAutoScroll(true)
	r.vl.ScrollToBottom()
	r.syncScrollFromVL()
}

func (r *Renderer) IsAtBottom() bool {
	if scroll := r.authoritativeScroll(); scroll != nil {
		return scroll.NearBottom(0)
	}
	return r.vl.IsAtBottom()
}

// Messages returns the transcript rows in paint order.
func (r *Renderer) Messages() []*conversation.ChatMessage {
	return r.sync.Messages
}

// MessageByID resolves the exact retained row for inline action validation.
func (r *Renderer) MessageByID(id string) *conversation.ChatMessage { return r.sync.MsgByID[id] }

func (r *Renderer) SourceVersion() uint64 {
	return r.sync.SourceVersion()
}

func (r *Renderer) SourceGeneration() uint64 { return r.sync.SourceGeneration() }

// InvalidateSource releases the cursor binding when a pane is rebound to a
// different Conversation. The next sync still diffs stable rows normally.
func (r *Renderer) InvalidateSource() {
	r.compact = nil
	r.sync.sourceSet = false
	r.markdownReflow = markdownReflowCache{}
}

// PresentThinkingPane replaces only a retained frontend row.
func (r *Renderer) PresentThinkingPane(id, paneID string) {
	message := r.sync.MsgByID[id]
	if message == nil || message.SubPaneID == paneID {
		return
	}
	if r.thinkingPanes == nil {
		r.thinkingPanes = make(map[string]string)
		r.thinkingOriginal = make(map[string]conversation.ChatMessage)
	}
	if _, saved := r.thinkingOriginal[id]; !saved {
		r.thinkingOriginal[id] = *message
	}
	r.thinkingPanes[id] = paneID
	message.SubPaneID = paneID
	message.CachedLines = nil
	r.sync.BumpVersion()
	r.syncActivityItems([]string{id})
}

// SetThinkingPanes installs the complete shell-local override set. Removing an
// override restores the retained source row even when its source version did not
// change (for example shell teardown or a changed presentation decision).
func (r *Renderer) SetThinkingPanes(panes map[string]string) {
	var changed []string
	for id := range r.thinkingPanes {
		if _, keep := panes[id]; keep {
			continue
		}
		if message := r.sync.MsgByID[id]; message != nil {
			*message = r.thinkingOriginal[id]
			message.CachedLines = nil
			changed = append(changed, id)
		}
		delete(r.thinkingPanes, id)
		delete(r.thinkingOriginal, id)
	}
	if len(changed) > 0 {
		r.sync.BumpVersion()
		r.syncActivityItems(changed)
	}
	for id, paneID := range panes {
		r.PresentThinkingPane(id, paneID)
	}
}

// RemoveThinkingPane releases one exact pane without affecting other owners
// whose conversations may allocate the same local thought ID.
func (r *Renderer) RemoveThinkingPane(paneID string) {
	panes := make(map[string]string, len(r.thinkingPanes))
	for thought, pane := range r.thinkingPanes {
		if pane != paneID {
			panes[thought] = pane
		}
	}
	r.SetThinkingPanes(panes)
}

// SyncMessages updates the retained TUI projection from workspace-owned
// message data. Stable IDs preserve unchanged render caches and scroll state.
func (r *Renderer) SyncMessages(messages []conversation.ChatMessage, sourceVersion, sourceGeneration uint64) {
	if r.sync.sourceSet && sourceVersion == r.sync.SourceVersion() && sourceGeneration == r.sync.SourceGeneration() {
		return
	}
	cursorOwnerID := r.restoreThinkingOriginals()
	generationChanged := r.sync.SourceGeneration() != sourceGeneration
	result, ok := r.sync.SyncMessages(messages, sourceVersion, sourceGeneration)
	if !ok {
		return
	}
	if generationChanged {
		r.streamCache = streamBodyCache{}
		r.compact = nil
		r.markdownReflow = markdownReflowCache{}
	}
	r.applySyncResult(result, cursorOwnerID)
}

// SyncChanges applies an exact source delta (see MessageSync.ApplyChanges).
// It reports false without changing the projection when the caller must
// perform a complete SyncMessages instead.
func (r *Renderer) SyncChanges(changed []conversation.ChatMessage, removed, order []string, sourceVersion, sourceGeneration uint64) bool {
	if !r.sync.sourceSet || sourceGeneration != r.sync.SourceGeneration() || sourceVersion <= r.sync.SourceVersion() {
		return false
	}
	cursorOwnerID := r.restoreThinkingOriginals()
	result, ok := r.sync.ApplyChanges(changed, removed, order, sourceVersion, sourceGeneration)
	if !ok {
		// Validation precedes every mutation: re-present the pane overrides.
		for id, paneID := range r.thinkingPanes {
			r.PresentThinkingPane(id, paneID)
		}
		return false
	}
	r.applySyncResult(result, cursorOwnerID)
	return true
}

// restoreThinkingOriginals undoes pane-presentation overrides before a source
// diff. The saved values are display projections, never another canonical
// Conversation. It returns the streaming cursor owner before the diff.
func (r *Renderer) restoreThinkingOriginals() string {
	for id, original := range r.thinkingOriginal {
		if message := r.sync.MsgByID[id]; message != nil {
			*message = original
		}
	}
	clear(r.thinkingOriginal)
	return r.streamingCursorOwnerID()
}

func (r *Renderer) applySyncResult(result SyncResult, cursorOwnerID string) {
	for _, id := range result.ChangedIDs {
		delete(r.markdownReflow.entries, id)
		// The completed prefix is still on screen when only the unfinished
		// line changes. Its pending drawing must still wake this message.
		msg := r.sync.MsgByID[id]
		if msg == nil || id != r.streamCache.id || !strings.HasPrefix(msg.Content, r.streamCache.prefix) {
			delete(r.pictureMessages, id)
		}
	}
	if cursorOwnerID != "" && result.PureAppend {
		if previous := r.sync.MsgByID[cursorOwnerID]; previous != nil {
			previous.CachedLines = nil
			result.ChangedIDs = append(result.ChangedIDs, cursorOwnerID)
		}
	}
	r.syncActivityItems(result.ChangedIDs)
	r.pruneExpanded()
	for id, paneID := range r.thinkingPanes {
		if r.sync.MsgByID[id] == nil {
			delete(r.thinkingPanes, id)
			continue
		}
		r.PresentThinkingPane(id, paneID)
	}
	r.syncCompactTools(result)
}

func (r *Renderer) RemoveMessage(idx int) {
	if idx < 0 || idx >= len(r.sync.Messages) {
		return
	}
	msg := r.sync.Messages[idx]
	delete(r.sync.MsgByID, msg.InternalID)
	delete(r.pictureMessages, msg.InternalID)
	delete(r.markdownReflow.entries, msg.InternalID)
	r.sync.Messages = append(r.sync.Messages[:idx], r.sync.Messages[idx+1:]...)
	r.bumpVersion()
	r.RebuildItems()
	r.pruneExpanded()
}

func (r *Renderer) InvalidateItem(id string) {
	msg := r.sync.MsgByID[id]
	if msg == nil {
		msg = r.activityMessages[id]
	}
	if msg != nil {
		msg.CachedLines = nil
	}
	r.vl.InvalidateItem(id)
}

func (r *Renderer) Update(_ tea.Msg) (*Renderer, tea.Cmd) {
	return r, nil
}

// LastReply returns the ID and text of the latest assistant row. Cache the
// lookup, including misses, so a long tail of tool rows is not scanned on
// every paint of the activity strip.
func (r *Renderer) LastReply() (string, string) {
	if r.lastReplySource != r.sync || r.lastReplyVersion != r.Version() {
		r.lastReplySource, r.lastReplyVersion, r.lastReply = r.sync, r.Version(), nil
		for _, msg := range slices.Backward(r.sync.Messages) {
			if msg.Role == conversation.RoleAssistant && msg.Content != "" {
				r.lastReply = msg
				break
			}
		}
	}
	if r.lastReply == nil {
		return "", ""
	}
	return r.lastReply.InternalID, r.lastReply.Content
}

// ReplyAfter returns the next reply after message id that can be read aloud, or
// empty strings. It looks from the end, where a reader waits.
func (r *Renderer) ReplyAfter(id string) (string, string) {
	var next *conversation.ChatMessage
	for _, msg := range slices.Backward(r.sync.Messages) {
		if msg.InternalID == id {
			if next == nil {
				break
			}
			return next.InternalID, next.Content
		}
		if replyReadable(msg) {
			next = msg
		}
	}
	return "", ""
}

// LastAssistantText returns the most recent reply for copy and playback.
func (r *Renderer) LastAssistantText() string { _, text := r.LastReply(); return text }

// Render produces the visible chat lines for subpane projections.
func (r *Renderer) Render(width int) []string {
	lines, _ := r.RenderVisible(width)
	return lines
}

// RenderVisible produces parallel string and native rows for the current
// viewport (same gravity/scroll/pad arithmetic for both slices).
func (r *Renderer) RenderVisible(width int) ([]string, []PaintLine) {
	if r.chatAreaHeight <= 0 {
		return []string{}, nil
	}
	r.advancePending()
	r.prepareRender(width)
	visible := r.vl.ExtractVisible()
	native := r.vl.ExtractVisibleNative()
	if r.extScroll == nil && r.paneScroll != nil {
		contentH := r.vl.TotalHeight()
		r.paneScroll.SetContent(contentH)
		r.paneScroll.SetViewport(r.vl.ViewportHeight())
	}
	r.buildPaneLineMap(visible)
	return visible, native
}

// ExportMessageRows returns the retained message projection for shellchat.
// Source invalidation materializes all required rows; width-only changes reflow
// viewport plus overscan and retain estimated offscreen heights.
func (r *Renderer) ExportMessageRows(width int) ([]MessageRow, []PaneLineInfo, int) {
	snapshot := r.ExportMessageRowsSnapshot(width)
	return snapshot.Rows, snapshot.PaneLineMap, snapshot.ContentHeight
}

// Rows returns the rows the renderer holds now, without rendering. An item
// that has not rendered keeps blank rows at its height, so line numbers match
// the rows RenderVisible shows. A pane window shows a slice of these rows.
func (r *Renderer) Rows() []MessageRow {
	rows := make([]MessageRow, r.vl.ItemCount())
	for i := range rows {
		if item := r.vl.Item(i); item != nil {
			rows[i] = r.messageRow(item)
		}
	}
	return rows
}

func (r *Renderer) ExportMessageRowsSnapshot(width int) MessageRowsSnapshot {
	if r.chatAreaHeight <= 0 {
		return MessageRowsSnapshot{SourceID: r.sourceID}
	}
	r.advancePending()
	r.advanceFoldSearch()
	scrollbarW := r.ScrollbarWidth()
	scrollY, viewportH := r.effectiveScrollY(), r.vl.ViewportHeight()
	if r.revealMessage == "" && r.hold == nil && !r.materializing && r.exportSnapshot.Generation != 0 && r.exportRevision == r.vl.Revision() && r.exportWidth == width && r.exportScrollbarW == scrollbarW && r.exportScrollY == scrollY && r.exportViewportH == viewportH {
		return r.exportSnapshot
	}
	var before ui.ScrollModel
	sameView := r.exportWidth == width && r.exportSnapshot.Generation != 0
	if r.extScroll != nil && r.revealMessage == "" && (sameView || r.hold != nil) {
		before = *r.extScroll
	}
	geometryChanged := r.exportSnapshot.Generation == 0 || r.exportWidth != width || r.exportScrollbarW != scrollbarW
	replaceRows := geometryChanged || r.exportStructureChanged || len(r.exportSnapshot.Rows) != r.vl.ItemCount()
	dirty := make([]int, 0)
	for i := 0; i < r.vl.ItemCount(); i++ {
		item := r.vl.Item(i)
		if item != nil && (item.Dirty || item.Rendered == nil) {
			dirty = append(dirty, i)
		}
	}
	r.prepareRender(width)
	r.applyCommandReveal(width)
	r.placeHeld()
	r.materializeOffscreen(width)
	r.placeHeld()
	r.hold = nil
	// Newly materialized content may reveal a main scrollbar. Settle its width
	// before publishing this snapshot, not on the first idle tick (which would
	// discard a completed heavy diff's cache and repeat all preview work).
	if r.extScroll != nil && r.ScrollbarWidth() != r.lastScrollbarW {
		replaceRows, geometryChanged = true, true
		r.prepareRender(width)
		r.materializeOffscreen(width)
	}
	// Width-only virtualization materializes the visible range plus overscan;
	// offscreen dirty items retain previous/estimated heights until exposed.
	heightChanged := false
	renderedDirty := dirty[:0]
	wasDirty := slices.Clone(dirty)
	for _, i := range wasDirty {
		item := r.vl.Item(i)
		if item == nil {
			continue
		}
		// Compare with the last publication, not an intermediate estimate.
		// Offscreen rows may already have changed before this render pass.
		if !replaceRows && (len(r.exportSnapshot.Rows[i].Lines) != max(1, item.Height) || r.exportSnapshot.Rows[i].ID != item.ID) {
			heightChanged = true
		} else if item.Dirty {
			continue
		}
		renderedDirty = append(renderedDirty, i)
	}
	r.vl.BuildIndex()
	if scroll := r.extScroll; scroll != nil {
		scroll.SetViewport(viewportH)
		scroll.SetContent(r.vl.TotalHeight())
	}
	if r.autoScroll() {
		r.vl.ScrollToBottom()
		r.syncScrollFromVL()
	} else {
		r.vl.ClampScroll()
	}
	if scroll := r.extScroll; scroll != nil {
		scroll.ReflowThumb(before, r.vl.index.waitingRows, r.streaming)
	}
	// Row descriptors do not depend on global offsets. A height-only change
	// updates the same borrowed rows as a same-height change. Consumers still
	// rebuild their offsets and pane line map when the heights change.
	structureChanged := replaceRows || heightChanged
	rows := r.exportSnapshot.Rows
	changedIndices := renderedDirty
	if replaceRows {
		previous := rows
		rows = make([]MessageRow, r.vl.ItemCount())
		changedIndices = make([]int, r.vl.ItemCount())
		for i := range changedIndices {
			changedIndices[i] = i
		}
		next := 0 // the first entry of wasDirty that is not below i
		for i := range rows {
			for next < len(wasDirty) && wasDirty[next] < i {
				next++
			}
			item := r.vl.Item(i)
			if item == nil {
				continue
			}
			dirtyRow := next < len(wasDirty) && wasDirty[next] == i
			if !geometryChanged && !dirtyRow && i < len(previous) && previous[i].ID == item.ID {
				rows[i] = previous[i]
				continue
			}
			rows[i] = r.messageRow(item)
		}
	} else {
		for _, i := range changedIndices {
			if item := r.vl.Item(i); item != nil {
				rows[i] = r.messageRow(item)
			}
		}
	}
	paneMap := r.exportSnapshot.PaneLineMap
	if structureChanged {
		paneMap = r.buildGlobalPaneLineMap()
	} else {
		// Same-height updates retain global geometry. Replace only their exact
		// row ranges; recursive pane animation/scroll must not walk all history.
		for _, i := range changedIndices {
			item := r.vl.Item(i)
			if item == nil {
				continue
			}
			if len(paneMap) == 0 {
				if len(item.PaneLines) == 0 {
					continue
				}
				paneMap = make([]PaneLineInfo, r.vl.TotalHeight())
			}
			start := r.vl.LineOfItem(i)
			end := min(start+item.Height, len(paneMap))
			clear(paneMap[start:end])
			copy(paneMap[start:end], item.PaneLines)
		}
	}
	base := r.exportSnapshot.Generation
	r.exportGeneration++
	r.exportRevision = r.vl.Revision()
	r.exportStructureChanged = false
	r.exportWidth = width
	r.exportScrollbarW = r.ScrollbarWidth()
	r.exportScrollY = r.effectiveScrollY()
	r.exportViewportH = r.vl.ViewportHeight()
	r.exportSnapshot = MessageRowsSnapshot{Rows: rows, PaneLineMap: paneMap, ContentHeight: r.vl.TotalHeight(), SourceID: r.sourceID, Generation: r.exportGeneration, BaseGeneration: base, ChangedIndices: changedIndices, StructureChanged: structureChanged}
	if r.lazyWidthReflow {
		remaining := false
		for i := 0; i < r.vl.ItemCount(); i++ {
			if item := r.vl.Item(i); item != nil && item.Dirty {
				remaining = true
				break
			}
		}
		r.lazyWidthReflow = remaining
	}
	return r.exportSnapshot
}

func (r *Renderer) messageRow(item *renderItem) MessageRow {
	var executionID string
	subPaneID := ""
	contextBoundary := false
	toggleLine := -1
	toggleAny := false
	var leafToggles map[int]string
	var embeddedPanes []string
	if fold, ok := item.Data.(*turnFold); ok {
		toggleLine = 0
		toggleAny = r.expanded[fold.id]
	} else if group, ok := item.Data.(*activityGroup); ok {
		toggleLine = 0
		toggleAny = r.expanded[group.id]
		leafToggles = group.leafRows
		embeddedPanes = group.paneIDs
	} else if msg, ok := item.Data.(*conversation.ChatMessage); ok && msg != nil {
		subPaneID = msg.SubPaneID
		executionID = msg.ExecutionID
		contextBoundary = msg.LifecyclePhase == "history_restored"
		if r.hasDisclosure(msg) {
			toggleLine = 0
			toggleAny = r.disclosureState(msg) == DisclosureExpanded
		}
	}
	lines := item.Rendered
	if len(lines) == 0 {
		// Not yet materialized: blank rows at the estimated height keep rows
		// and the height index in agreement until the item renders.
		lines = make([]string, max(1, item.Height))
	}
	native := item.Native
	if len(native) != len(lines) {
		native = nil
	}
	contextBoundaryStart := 0
	if contextBoundary && len(lines) > 1 && strings.TrimSpace(lines[0]) == "" && strings.TrimSpace(lines[1]) == "" {
		contextBoundaryStart = 1
	}
	if toggleLine >= 0 {
		// The leading spacer occupies row 0 when present; the disclosure
		// affordance lives on the message's first content row.
		if toggleLine < len(lines) && strings.TrimSpace(lines[0]) == "" {
			toggleLine = 1
		}
	}
	version := item.Version
	if len(item.Rendered) == 0 {
		version = 0
	}
	return MessageRow{ExecutionID: executionID,
		ID:                   item.ID,
		Version:              version,
		Lines:                lines,
		Native:               native,
		SubPaneID:            subPaneID,
		EmbeddedPanes:        embeddedPanes,
		ContextBoundary:      contextBoundary,
		ContextBoundaryStart: contextBoundaryStart,
		Toggle:               toggleLine >= 0,
		ToggleAny:            toggleAny,
		LeafToggles:          leafToggles,
		ToggleLine:           toggleLine,
	}
}

func (r *Renderer) measureViewport(width int) {
	shift := r.vl.RenderVisible(r.renderItem, width, r.autoScroll())
	if shift != 0 && r.vl.ScrollY() == r.effectiveScrollY() {
		r.placeMeasuredLine(r.vl.ScrollY() + shift)
	}
}

func (r *Renderer) placeMeasuredLine(line int) {
	if scroll := r.authoritativeScroll(); scroll != nil {
		scroll.SetContent(r.vl.TotalHeight())
	}
	r.vl.ScrollTo(line)
	r.syncScrollFromVL()
}

func (r *Renderer) prepareRender(width int) {
	sbW := r.ScrollbarWidth()
	if sbW != r.lastScrollbarW {
		if r.exportSnapshot.Generation != 0 {
			r.lazyWidthReflow = true
		}
		r.lastScrollbarW = sbW
		for _, msg := range r.sync.Messages {
			msg.CachedLines = nil
		}
		r.vl.InvalidateAll()
	}

	// The shellchat ScrollModel is authoritative. Apply the latest wheel/drag
	// offset before selecting the retained items that need rendering.
	r.syncScrollToVL()
	r.measureViewport(width)

	if r.extScroll == nil && r.paneScroll != nil {
		r.paneScroll.SetContent(r.vl.TotalHeight())
		r.paneScroll.SetViewport(r.vl.ViewportHeight())
	}

	if r.autoScroll() {
		r.vl.BuildIndex()
		r.vl.ScrollToBottom()
		r.syncScrollFromVL()
		if scroll := r.authoritativeScroll(); scroll != nil {
			scroll.ApplyAutoScroll()
		}
	} else if r.extScroll != nil {
		// Bound shellchat ScrollModel owns offset when disarmed; do not
		// mirror vl clamp back or stale vl geometry resets user scroll.
		r.vl.ClampScroll()
	} else {
		r.vl.ClampScroll()
		r.syncScrollFromVL()
	}
}

func (r *Renderer) streamingCursorOwnerID() string {
	for _, message := range slices.Backward(r.sync.Messages) {

		if message.WaitingAtTail() {
			continue
		}
		if r.isStreamingCursor(message) {
			return message.InternalID
		}
		break
	}
	return ""
}

func (r *Renderer) invalidateStreamingCursorOwner() {
	id := r.streamingCursorOwnerID()
	if id == "" {
		return
	}
	if msg := r.sync.MsgByID[id]; msg != nil {
		msg.CachedLines = nil
	}
	r.vl.InvalidateItem(id)
}

func (r *Renderer) buildGlobalPaneLineMap() []PaneLineInfo {
	hasPane := false
	for i := range r.vl.items {
		if len(r.vl.items[i].PaneLines) != 0 {
			hasPane = true
			break
		}
	}
	if !hasPane {
		return nil
	}
	r.vl.BuildIndex()
	total := r.vl.TotalHeight()
	paneMap := make([]PaneLineInfo, total)
	for itemIdx := range r.vl.items {
		item := &r.vl.items[itemIdx]
		if len(item.PaneLines) == 0 {
			continue
		}
		start := r.vl.LineOfItem(itemIdx)
		copy(paneMap[start:], item.PaneLines)
	}
	return paneMap
}

func (r *Renderer) buildPaneLineMap(visible []string) {
	r.paneLineMap = make([]PaneLineInfo, len(visible))
	if len(r.sync.Messages) == 0 {
		return
	}

	r.vl.BuildIndex()
	scrollY := r.effectiveScrollY()
	total := r.vl.TotalHeight()

	for i := range visible {
		var globalLine int
		if total <= r.chatAreaHeight {
			emptyTop := r.chatAreaHeight - total
			if i < emptyTop {
				continue
			}
			globalLine = i - emptyTop
		} else {
			globalLine = scrollY + i
			if globalLine >= total {
				continue
			}
		}

		itemIdx, localLine := r.vl.ItemAtLine(globalLine)
		item := r.vl.Item(itemIdx)
		if item == nil {
			continue
		}
		if localLine >= 0 && localLine < len(item.PaneLines) {
			r.paneLineMap[i] = item.PaneLines[localLine]
		}
	}
}

// ScrollbarWidth returns the columns the main chat scrollbar reserves from
// every row. A nested pane scrollbar is reserved by pane rows alone.
func (r *Renderer) ScrollbarWidth() int {
	if r.phone {
		return 0
	}
	r.vl.BuildIndex()
	w := 0
	// Main content/height belongs to this renderer's indexed rows. extScroll
	// owns user offset, but its metrics are published after export; reading
	// last frame's metrics here causes a second width invalidation next frame.
	if r.extScroll != nil {
		if r.vl.MaxScroll() > 0 {
			w += ui.ScrollbarWidth
		}
	} else if r.paneScroll != nil {
		if r.paneScroll.MaxOffset() > 0 {
			w += ui.ScrollbarWidth
		}
	} else if r.vl.MaxScroll() > 0 {
		w += ui.ScrollbarWidth
	}
	return w
}

func (r *Renderer) renderItem(idx int, item *renderItem, width int) []string {
	r.renderSeq++
	item.Version = r.renderSeq
	item.waitingRows = 0
	item.PaneLines = nil
	if group, ok := item.Data.(*activityGroup); ok {
		return r.renderActivity(item, group, width)
	}
	if fold, ok := item.Data.(*turnFold); ok {
		return r.renderTurnFold(item, fold)
	}
	msg, ok := item.Data.(*conversation.ChatMessage)
	if !ok {
		item.Native = nil
		return []string{""}
	}

	if msg.SubPaneID != "" && r.subPaneContentFn != nil {
		paneLines := r.renderPaneLines(msg, width)
		frameSensitive := false
		result := make([]string, 0, len(paneLines)+1)
		native := make([]PaintLine, 0, len(paneLines)+1)
		paneLinesInfo := make([]PaneLineInfo, 1, len(paneLines)+1)
		result = append(result, "")
		native = append(native, buildPlainBodyLine(""))
		pending := false
		for _, sl := range paneLines {
			frameSensitive = frameSensitive || sl.FrameSensitive
			pending = pending || sl.Pending
			paneLinesInfo = append(paneLinesInfo, sl.PaneInfo)
			pl := r.nativePaneLine(sl)
			result = append(result, pl.PlainText())
			native = append(native, pl)
		}
		item.Native = native
		item.PaneLines = paneLinesInfo
		r.setFrameSensitive(msg.InternalID, frameSensitive)
		r.setPending(msg.InternalID, pending)
		return result
	}

	isStreamingCursor := r.isStreamingCursor(msg)

	if msg.Recovery != nil && msg.CachedLines != nil && len(item.Rendered) == len(msg.CachedLines)+1 &&
		len(item.Native) == len(item.Rendered) && len(item.Native) > 1 {
		// Row snapshots are borrowed owner data. Update just the header;
		// do not allocate/copy an expanded diagnostic's entire row array on
		// every blink/countdown phase.
		header := recoveryHeader(*msg, r.buildRenderContext(msg))
		item.Native[1] = header
		item.Rendered[1] = header.PlainText()
		return item.Rendered
	}

	if r.sync.MsgByID[msg.InternalID] == msg && msg.CachedLines != nil && !isStreamingCursor && !msg.PendingSteering {
		result := make([]string, 0, len(msg.CachedLines)+1)
		native := make([]PaintLine, 0, len(msg.CachedLines)+1)
		result = append(result, "")
		native = append(native, buildPlainBodyLine(""))
		result = append(result, msg.CachedLines...)
		cachedNative := r.nativeCache[msg.InternalID]
		if len(cachedNative) == len(msg.CachedLines) {
			native = append(native, cachedNative...)
			if msg.Recovery != nil && len(native) > 1 {
				// Only the compact header changes on clock phases. Expanded
				// evidence stays cached; no diagnostic wrapping on ticks.
				native[1] = recoveryHeader(*msg, r.buildRenderContext(msg))
				result[1] = native[1].PlainText()
			}
		} else {
			// Cached text without its exact parallel native rows is not a valid
			// cache entry. Drop both halves and rebuild through the normal styled
			// renderer; never synthesize colorless rows from cached text.
			msg.CachedLines = nil
			delete(r.nativeCache, msg.InternalID)
			lines, freshNative := r.renderSingleMessage(msg)
			item.Native = freshNative
			return lines
		}
		item.Native = native
		return result
	}

	lines, native := r.renderSingleMessage(msg)
	if r.pictureMessages[msg.InternalID].pending {
		for i := range native {
			if m := native[i].Media(); m != nil && m.Loading() {
				item.waitingRows++
			}
		}
	}
	item.Native = native
	return lines
}

func (r *Renderer) renderPaneLines(msg *conversation.ChatMessage, width int) []SubPaneLine {
	perf.MarkPaneRendered()
	maxH := max(5, r.chatAreaHeight/3)
	if r.brief && msg.Role == conversation.RoleTool && r.disclosureState(msg) != DisclosureExpanded {
		maxH = 2 // a running agent: its title and its newest step
	}
	paneWidth := max(0, width-ui.ScrollbarFootprint(r.ScrollbarWidth()+r.paneScrollbarW))
	return r.subPaneContentFn(msg.SubPaneID, paneWidth, maxH, r.spinFrame, r.disclosureState(msg) == DisclosureExpanded)
}

func (r *Renderer) nativePaneLine(line SubPaneLine) PaintLine {
	if line.Native != nil {
		paint := *line.Native
		paint.PaneBackground = true
		return paint
	}
	paint := BridgeAnsiLine(line.Text, r.Tokens())
	paint.PaneBackground = true
	return paint
}

func (r *Renderer) isStreamingCursor(msg *conversation.ChatMessage) bool {
	if !r.isLastMessage(msg) {
		return false
	}
	switch {
	case msg.Role == conversation.RoleAssistant && r.streaming:
		return true
	case msg.Role == conversation.RoleThinking && msg.ThinkingActive:
		return true
	}
	return false
}

const messageBodyChromeWidth = 16

// availableMessageWidths derives every chat width from the current renderer
// bounds. Minimum readable widths are presentation policies, not geometry:
// a narrow terminal may yield zero content columns but never synthetic ones.
func (r *Renderer) availableMessageWidths() (contentWidth, innerW int) {
	padLR := r.contentPad()
	if r.thinkingBodyOnly {
		padLR = 0
	}
	_, bodyW := ui.ContentInset(r.width, padLR)
	if r.thinkingBodyOnly {
		// The parent pane owns chrome. Reserve only the body gutter so text
		// reaches one column before its own scrollbar footprint.
		return max(0, bodyW-toolBodyGutterWidth), bodyW
	}
	innerW = max(0, bodyW-ui.ScrollbarFootprint(r.ScrollbarWidth()))
	contentWidth = max(0, innerW-messageBodyChromeWidth)
	return contentWidth, innerW
}

func (r *Renderer) buildRenderContext(msg *conversation.ChatMessage) renderContext {
	contentWidth, innerW := r.availableMessageWidths()
	// Ordinary Markdown owns the full document box; a header timestamp is
	// on another row. Reserve only chrome that is actually beside this body.
	var md *rendering.MarkdownRenderer
	switch msg.Role {
	case conversation.RoleUser, conversation.RoleAssistant, conversation.RoleAssignment:
		if !isCommandOutcome(msg) {
			contentWidth = innerW
			if isCollaborationRow(msg) || r.brief && msg.Role == conversation.RoleUser {
				contentWidth = max(0, innerW-rendering.VisibleWidth(collaborationRail))
			}
			mdWidth := contentWidth
			if msg.PendingSteering {
				mdWidth = waitingBodyWidth(contentWidth, r.spinFrame)
			}
			md = r.markdownAtWidth(mdWidth)
		}
	case conversation.RoleThinking:
		if r.thinkingBodyOnly && r.thoughtWork == nil && msg.ThinkingDisplay.Kind.HasCompactPreview() {
			// Compose at the shared readable minimum; rows wrap to the body.
			md = r.markdownAtWidth(max(20, contentWidth))
		}
	}
	// Tool result bodies (command output, grep, diffs) cap their height against
	// the visible chat viewport, not the full terminal height. When the chat
	// area fills the terminal the two are equal; in a floating/split layout the
	// chat area is the honest size of the scroll window the reader sees.
	chatH := r.chatAreaHeight
	if chatH <= 0 {
		chatH = r.height
	}
	actions := r.actions
	if r.briefProgress(msg) {
		actions = messageActions{}
	}
	return renderContext{
		th:               r.theme,
		tokens:           r.Tokens(),
		contentWidth:     contentWidth,
		innerW:           innerW,
		width:            r.width,
		height:           r.height,
		chatHeight:       chatH,
		spinFrame:        r.spinFrame,
		activeTyping:     r.activeTyping,
		username:         r.username,
		streaming:        r.streaming,
		isLastMsg:        r.isLastMessage(msg),
		phase:            r.phase,
		mdRenderer:       md,
		projectPaths:     r.projectPaths,
		pictures:         r.pictures,
		notePictures:     r.notePictures,
		pictureLayout:    r.pictureMessages[msg.InternalID].layout,
		disclosure:       r.disclosureState(msg),
		thinkingBodyOnly: r.thinkingBodyOnly,
		planSuperseded:   r.planMessageSuperseded(msg),
		brief:            r.brief,
		actions:          actions,
	}
}

// planMessageSuperseded collapses historical snapshots when a newer plan
// mutation/snapshot exists for the same plan id. The underlying transcript
// remains intact and an explicit expansion still reveals the older snapshot.
// Every rendered plan row asks; the answer is derived once per transcript
// change, not by parsing every later plan per row.
func (r *Renderer) planMessageSuperseded(msg *conversation.ChatMessage) bool {
	if !livePlanMessage(msg) {
		return false
	}
	if !r.plans.valid {
		r.derivePlanSupersession()
	}
	return r.plans.superseded[msg] || msg.InternalID != "" && r.plans.supersededIDs[msg.InternalID]
}

func livePlanMessage(msg *conversation.ChatMessage) bool {
	return msg != nil && msg.Role == conversation.RoleTool && tools.IsPlanTool(msg.ToolName) && msg.ToolStatus != "error"
}

// planSupersession is the derived plan chronology of the retained transcript.
// Plan IDs are memoized by content, so a sync parses only changed plans.
type planSupersession struct {
	valid         bool
	ids           map[*conversation.ChatMessage]planIdentity
	superseded    map[*conversation.ChatMessage]bool
	supersededIDs map[string]bool
}

type planIdentity struct{ content, id string }

// derivePlanSupersession walks the transcript from its end: a plan message
// is superseded when a later live message carries the same plan ID.
func (r *Renderer) derivePlanSupersession() {
	messages := r.activityFlat
	if messages == nil {
		messages = r.sync.Messages
	}
	ids := make(map[*conversation.ChatMessage]planIdentity)
	superseded := make(map[*conversation.ChatMessage]bool)
	supersededIDs := make(map[string]bool)
	seen := make(map[string]bool)
	for _, msg := range slices.Backward(messages) {

		if !livePlanMessage(msg) {
			continue
		}
		identity, ok := r.plans.ids[msg]
		if !ok || identity.content != msg.Content {
			identity = planIdentity{content: msg.Content}
			if view, parsed := parsePlanView(msg.Content); parsed {
				identity.id = view.ID
			}
		}
		ids[msg] = identity
		if identity.id == "" {
			continue
		}
		if seen[identity.id] {
			superseded[msg] = true
			if msg.InternalID != "" {
				supersededIDs[msg.InternalID] = true
			}
		}
		seen[identity.id] = true
	}
	r.plans = planSupersession{valid: true, ids: ids, superseded: superseded, supersededIDs: supersededIDs}
}

func (r *Renderer) renderSingleMessage(msg *conversation.ChatMessage) ([]string, []PaintLine) {
	defer observeRender(msg, time.Now())
	origMsg := msg
	// Only a raw reasoning trace renders this sanitized text. A transcript
	// thought row shows no text, and a Markdown thought body renders from its
	// source block by block (plain thought text holds only letters and
	// spaces). Sanitizing a whole thought for them would scan its full length
	// on every frame while it streams.
	bodyThought := r.thinkingBodyOnly && msg.Role == conversation.RoleThinking && msg.ThinkingDisplay.Kind.HasCompactPreview()
	asyncThought := bodyThought && r.thoughtWork != nil
	sanitized := *msg
	if msg.Role != conversation.RoleThinking || r.thinkingBodyOnly && !bodyThought {
		sanitized.Content = rendering.SanitizeForTerminal(msg.Content)
	}
	sanitized.ProviderID = rendering.SanitizeForTerminal(msg.ProviderID)
	sanitized.ModelID = rendering.SanitizeForTerminal(msg.ModelID)
	sanitized.ToolArgs = rendering.SanitizeForTerminal(msg.ToolArgs)
	sanitized.ToolProgressLabel = rendering.SanitizeForTerminal(msg.ToolProgressLabel)
	sanitized.LifecycleProvider = rendering.SanitizeForTerminal(msg.LifecycleProvider)
	msg = &sanitized

	msgIdx := r.messageIndexOf(origMsg)
	suppressHeader := r.shouldSuppressHeader(msgIdx)

	ctx := r.buildRenderContext(origMsg)
	ctx.sourceMessage = origMsg
	if r.sync.MsgByID[origMsg.InternalID] == origMsg {
		ctx.markdownReflow = &r.markdownReflow
	}
	if r.streaming && r.isLastMessage(origMsg) && origMsg.Role == conversation.RoleAssistant {
		ctx.streamBody = &r.streamCache
	}
	if origMsg.Role == conversation.RoleThinking {
		switch {
		case r.thinkingBodyOnly && r.sync.MsgByID[origMsg.InternalID] == origMsg:
			// The active thought, or the one thought a pane shows.
			ctx.thought, ctx.thoughtBudget, ctx.thoughtClock = &r.thought, r.frameBudget(), r.MaterializeClock
			if r.paneScroll != nil && !r.paneScroll.AutoScroll() {
				// A pane read from a row, not following the newest text.
				ctx.thoughtView = thoughtView{fromRow: true, row: r.paneScroll.Offset()}
			}
		case r.thought.id == origMsg.InternalID:
			// The thought ended: its retained rows have no further use.
			r.thought = thoughtBody{}
		}
	}
	// Blocks that still wait render on the next frame; the partial rows are
	// not a cache entry.
	var ml messageLines
	var thoughtPending bool
	if asyncThought {
		ml, thoughtPending = r.thoughtWork.rows(thoughtRequest{
			id: msg.InternalID, source: msg.Content, generation: r.SourceGeneration(), width: ctx.contentWidth,
			theme: r.theme, paths: r.projectPaths, active: msg.ThinkingActive, interrupted: msg.ThinkingInterrupted, view: ctx.thoughtView,
		}, r.frameBudget())
	} else {
		ml = renderMessageContent(*msg, ctx, suppressHeader)
		thoughtPending = ctx.thought != nil && r.thought.pending()
	}
	r.setPending(origMsg.InternalID, thoughtPending)

	cursorIdx := -1
	if ctx.isLastMsg {
		switch {
		case msg.Role == conversation.RoleAssistant && r.streaming:
			cursorIdx = len(ml.lines) - 1
		case msg.Role == conversation.RoleThinking && msg.ThinkingActive && ctx.thinkingBodyOnly && (!asyncThought || r.thoughtWork.visible != nil):
			cursorIdx = len(ml.lines) - 1
		}
	}

	isStreamingCursor := cursorIdx >= 0
	if isStreamingCursor {
		ml = ml.withCursor(cursorIdx, r.spinFrame, r.activeTyping)
	}
	r.setFrameSensitive(origMsg.InternalID, ml.frameSensitive)

	// Every transcript item owns exactly one leading spacer, including panes
	// and activity groups. No geometry-dependent trailing-separator handoff.
	lines := []string{""}
	native := []PaintLine{buildPlainBodyLine("")}
	lines = append(lines, ml.lines...)
	native = append(native, ml.native...)

	// Work accounting lives here (not at the renderItem caller) so the role
	// is known: status rows re-render every tick by design and are counted
	// separately from the glamour-class re-renders the budgets hunt.
	if origMsg.Role == conversation.RoleStatus {
		perf.MarkStatusRerender()
	} else {
		perf.MarkItemRendered(len(lines))
	}

	// Persist the render cache on the retained message (r.sync.Messages), not
	// the sanitized copy: the copy is discarded on return, and writing to it
	// left every message permanently cache-less, so itemList.EnsureHeights
	// re-rendered the whole session every frame. Role/PendingSteering are identical
	// on both, so only the write target changes.
	if r.sync.MsgByID[origMsg.InternalID] == origMsg && !isStreamingCursor && !thoughtPending &&
		(origMsg.Role != conversation.RoleStatus || origMsg.Recovery != nil) && !origMsg.PendingSteering {
		origMsg.CachedLines = make([]string, len(ml.lines))
		copy(origMsg.CachedLines, ml.lines)
		r.nativeCache[origMsg.InternalID] = append([]PaintLine(nil), ml.native...)
	}

	return lines, native
}

func (r *Renderer) isLastMessage(msg *conversation.ChatMessage) bool {
	if len(r.sync.Messages) == 0 {
		return false
	}
	if r.sync.Messages[len(r.sync.Messages)-1] == msg {
		return true
	}
	if !r.streaming || msg.Role != conversation.RoleAssistant {
		return false
	}
	for _, candidate := range slices.Backward(r.sync.Messages) {

		if candidate.WaitingAtTail() {
			continue
		}
		return candidate == msg
	}
	return false
}

func messageParty(role string) string {
	switch role {
	case conversation.RoleUser:
		return "user"
	case conversation.RoleAssistant, conversation.RoleThinking, conversation.RoleStatus:
		return "agent"
	case conversation.RoleAssignment:
		return "assignment"
	default:
		return ""
	}
}

func (r *Renderer) shouldSuppressHeader(msgIdx int) bool {
	if msgIdx < 0 || msgIdx == 0 && !r.brief {
		return false
	}
	current := r.sync.Messages[msgIdx]
	if r.brief {
		return r.briefSuppressesHeader(msgIdx)
	}
	if current.IsHumanSteering() {
		return false // an authored interruption is its own prompt
	}
	currentParty := messageParty(current.Role)
	if currentParty == "" {
		return false
	}
	for i := msgIdx - 1; i >= 0; i-- {
		previous := r.sync.Messages[i]
		// Provider input may use the user role for runtime or peer evidence.
		// Those rows never supply the author header for a human prompt.
		if redundantStopNotice(previous) || currentParty == "user" && isCollaborationRow(previous) {
			continue
		}
		if current.Role == conversation.RoleAssistant {
			switch previous.Role {
			case conversation.RoleThinking, conversation.RoleStatus:
				return false
			case conversation.RoleAssistant:
				if current.TurnGeneration > 0 && previous.TurnGeneration > 0 {
					return current.TurnGeneration == previous.TurnGeneration
				}
			}
		}
		prevParty := messageParty(previous.Role)
		if prevParty == currentParty {
			return true
		}
		if prevParty != "" {
			return false
		}
	}
	return false
}

func (r *Renderer) messageIndexOf(target *conversation.ChatMessage) int {
	for i, m := range r.sync.Messages {
		if m == target {
			return i
		}
	}
	return -1
}

// Layouts at the current shell geometry (ordinary body, collaboration rail,
// and compact summary) share their parser by actual available width. Resize
// or theme replacement drops the set. A narrow body never gains fake cells.
func (r *Renderer) markdownAtWidth(width int) *rendering.MarkdownRenderer {
	if width < 20 {
		return nil
	}
	if md := r.mdRenderers[width]; md != nil {
		return md
	}
	if r.mdRenderers == nil {
		r.mdRenderers = make(map[int]*rendering.MarkdownRenderer)
	}
	md := rendering.MakeProjectMarkdown(width, r.theme, ui.FileLabels{Paths: r.projectPaths, Tokens: r.Tokens()}.LinkLabel)
	r.mdRenderers[width] = md
	return md
}

func (r *Renderer) RebuildItems() {
	r.lazyWidthReflow = false
	// Explicit rebuilds repair missing native halves as well as source changes.
	for _, msg := range r.sync.Messages {
		if msg.CachedLines != nil && len(r.nativeCache[msg.InternalID]) != len(msg.CachedLines) {
			msg.CachedLines = nil
		}
	}
	r.syncActivityItems(nil)
}

func (r *Renderer) InvalidateAllMessages() {
	r.compact = nil
	r.streamCache = streamBodyCache{}
	r.thought = thoughtBody{}
	r.lazyWidthReflow = false
	perf.MarkCacheInvalidation()
	for i := range r.sync.Messages {
		r.invalidateMessageCache(r.sync.Messages[i])
	}
	for _, batch := range r.activityBatches {
		for _, msg := range batch {
			r.invalidateMessageCache(msg)
		}
	}
	r.vl.InvalidateHeights()
	r.vl.InvalidateAll()
}

func (r *Renderer) InvalidateSubPane(paneID string) {
	for _, msg := range r.sync.Messages {
		if msg.SubPaneID == paneID {
			r.invalidatePaneRow(msg)
			return
		}
	}
}

func (r *Renderer) invalidatePaneRow(msg *conversation.ChatMessage) {
	r.invalidateMessageCache(msg)
	id := msg.InternalID
	if parent := r.activityParents[id]; parent != "" {
		id = parent
	}
	r.vl.InvalidateItem(id)
}

func (r *Renderer) HasVisiblePaneScrollbar() bool {
	for _, info := range r.paneLineMap {
		if info.PaneID != "" {
			return true
		}
	}
	return false
}

func (r *Renderer) CanScroll() bool {
	r.vl.BuildIndex()
	return r.vl.MaxScroll() > 0
}

func (r *Renderer) ContentHeight() int {
	r.vl.BuildIndex()
	return r.vl.TotalHeight()
}

// DefaultMaterializeBudget is the per-frame time offscreen history may use.
const DefaultMaterializeBudget = 4 * time.Millisecond

// materializeOffscreen renders dirty items outside the visible range, nearest
// first, within the budget, keeping the line under the viewport top fixed
// when the user is not following the bottom.
func (r *Renderer) materializeOffscreen(width int) {
	if r.MaterializeBudget < 0 {
		r.vl.EnsureHeights(r.renderItem, width)
		r.materializing = false
		return
	}
	budget := r.frameBudget()
	// The visible range is never budgeted: render it at the final scroll
	// position (following the bottom can move it as real heights replace
	// estimates), settling in a few passes.
	for range 4 {
		before, top := r.vl.Revision(), r.vl.ScrollY()
		r.measureViewport(width)
		if r.autoScroll() {
			r.vl.BuildIndex()
			r.vl.ScrollToBottom()
		} else {
			// Newly measured rows can move the estimated end. Revisit the
			// reader's requested offset before publishing the viewport.
			r.syncScrollToVL()
		}
		if r.vl.Revision() == before && !r.vl.indexDirty && r.vl.ScrollY() == top {
			break
		}
		r.vl.BuildIndex()
	}
	r.vl.BuildIndex()
	// A width-only reflow keeps offscreen items at their previous heights
	// until exposed; only source invalidation materializes history.
	if r.lazyWidthReflow {
		r.materializing = false
		return
	}
	anchor, local := r.vl.ItemAtLine(r.vl.ScrollY())
	now := r.MaterializeClock
	if now == nil {
		now = time.Now
	}
	r.materializing = r.vl.MaterializeNear(r.renderItem, width, anchor, now, now().Add(budget))
	r.materializedAt = time.Now()
	if r.autoScroll() {
		return
	}
	r.vl.BuildIndex()
	line := r.vl.LineOfItem(anchor) + local
	if line != r.vl.ScrollY() || line != r.effectiveScrollY() {
		r.placeMeasuredLine(line)
	}
}

// SettleHistory lets every offscreen row render at the current width, nearest
// the view first and within the same per-frame budget as any other history. A
// width-only reflow otherwise leaves rows that were never drawn blank until the
// user scrolls to them, and text find needs their text. It is a no-op once no
// reflow is pending, so a consumer may call it every frame it still waits.
func (r *Renderer) SettleHistory() {
	if r == nil || !r.lazyWidthReflow {
		return
	}
	r.lazyWidthReflow = false
	r.materializing = true
	r.materializedAt = time.Now()
}

// Materializing reports whether offscreen history is still rendering in
// the background of successive frames, or rows wait for background diff
// colors; the shell keeps frames coming. A projection that stopped being
// painted (hidden, minimized) only resumes when it is shown again, so it never
// holds the frame rate up.
func (r *Renderer) Materializing() bool {
	return r != nil && (r.materializing && time.Since(r.materializedAt) < time.Second || len(r.frameSensitive) > 0 && DiffSyntaxBusy() ||
		len(r.search.todo) > 0 && time.Since(r.search.advanced) < time.Second ||
		len(r.pending) > 0 && time.Since(r.pendingAt) < time.Second)
}

func (r *Renderer) setPending(id string, pending bool) {
	if !pending {
		delete(r.pending, id)
		return
	}
	if r.pending == nil {
		r.pending = make(map[string]struct{})
	}
	r.pending[id] = struct{}{}
	r.pendingAt = time.Now()
}

// advancePending lets pending items continue their budgeted work this frame.
func (r *Renderer) advancePending() {
	for id := range r.pending {
		if _, present := r.vl.byID[id]; !present {
			delete(r.pending, id)
			continue
		}
		r.InvalidateItem(id)
	}
}

// frameBudget is the time one frame may spend on deferred rendering
// (MaterializeBudget); a negative budget renders everything at once.
func (r *Renderer) frameBudget() time.Duration {
	if r.MaterializeBudget == 0 {
		return DefaultMaterializeBudget
	}
	return r.MaterializeBudget
}

// messageRenders attributes transcript rendering by message kind so the
// Performance surface names the kinds that make frames slow.
var messageRenders = metrics.NewTable(metrics.Meta{Name: "render.messages", Group: metrics.GroupRender, Title: "Transcript rendering by kind",
	Help: "Rendering one transcript row (markdown, diffs, tool output). One slow row is one slow frame.",
	Warn: 8_000, Crit: 33_000})

func observeRender(msg *conversation.ChatMessage, start time.Time) {
	key := string(msg.Role)
	if msg.ToolName != "" {
		key += " " + msg.ToolName
	}
	messageRenders.Since(key, start)
}
