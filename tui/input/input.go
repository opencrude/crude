package input

import (
	tea "charm.land/bubbletea/v2"
	"sort"
	"strings"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/attachment"
)

const slashPageSize = 8

// ActionSlashCommand carries the event of a chosen command from the mounted
// composer to
// the shell's existing input-event handler, just like keyboard activation.
const ActionSlashCommand = "input.slash-command"

type Event interface{ event() }

type SubmitEvent struct {
	Text          string
	ReferenceIDs  []string
	DraftRevision uint64
}

func (SubmitEvent) event() {}

type SteeringSubmitEvent struct {
	Text          string
	ReferenceIDs  []string
	DraftRevision uint64
}

func (SteeringSubmitEvent) event() {}

// SubmitHeldEvent is Enter while a pending decision holds the session. The
// draft stays as typed; the shell moves focus to that decision.
type SubmitHeldEvent struct{}

func (SubmitHeldEvent) event() {}

type SlashCommandEvent struct {
	Command      string
	ReferenceIDs []string
}

func (SlashCommandEvent) event() {}

// UnknownCommandEvent reports a draft that is only a mistyped command. The
// draft stays so the user can correct it.
type UnknownCommandEvent struct{ Name string }

func (UnknownCommandEvent) event() {}

type SettingsOpenEvent struct{}

func (SettingsOpenEvent) event() {}

type AttachFilesEvent struct{}

func (AttachFilesEvent) event() {}

// AnswerNextEvent is Enter in a question write-in: the deck goes to the next
// step. The newline chord still breaks the line.
type AnswerNextEvent struct{}

func (AnswerNextEvent) event() {}

// AnswerLeaveEvent moves from the first or last visual line to its neighbor.
type AnswerLeaveEvent struct{ Down bool }

func (AnswerLeaveEvent) event() {}

type CmdInfo struct {
	Name  string
	Label string
	Desc  string
	Icon  string
	// Args marks a command that reads the rest of its line (/plan <prompt>).
	// Every other command runs alone and leaves the text after it as the draft.
	Args bool
	// Hint says what an agent's command takes after its name.
	Hint string
}

var availableCmds = []CmdInfo{
	{Name: "plan", Label: "plan", Desc: "Plan mode: investigate and review a plan before implementation", Args: true},
	{Name: "goal", Label: "goal", Desc: "Set or view a goal the agent pursues until a verifier confirms it", Args: true},
	{Name: "persistent", Label: "persistent", Desc: "Keep working through feedback and waits"},
	{Name: "loop", Label: "loop", Desc: "Schedule and manage recurring session prompts in the core", Args: true},
	{Name: "history", Label: "history", Desc: "Search and reuse prompts with their attachments"},
	{Name: "compact", Label: "compact", Desc: "Summarize older conversation history to free context"},
	{Name: "fork", Label: "fork", Desc: "Continue this conversation in a new session; this one stays as it is"},
	{Name: "memory", Label: "memory", Desc: "Browse durable workspace memory"},
	{Name: "import", Label: "import", Desc: "Go on with an earlier agent, also from Claude Code, Codex and others"},
	{Name: "skills", Label: "skills", Desc: "Search and activate or deactivate skills", Args: true},
	{Name: "mcps", Label: "mcps", Desc: "Search and activate or deactivate MCPs", Args: true},
	{Name: "settings", Label: "settings", Desc: "Open session AI settings (models and multi-agent)"},
	{Name: "retry", Label: "retry", Desc: "Continue this agent's pending recovery without replaying completed work"},
	{Name: "undo", Label: "undo", Desc: "Revert this agent's files; retain conversation history"},
	{Name: "incognito", Label: "incognito", Desc: "Turn Incognito on or off before the first message"},
	{Name: "fast", Label: "fast", Desc: "Toggle the provider's fast tier for this session's main agent"},
	{Name: "ultrafast", Label: "ultrafast", Desc: "Toggle the provider's fastest tier for this session's main agent"},
	{Name: "flex", Label: "flex", Desc: "Toggle the slower, cheaper flex tier (slow mode) for this session's main agent"},
	{Name: "elevate", Label: "elevate", Desc: "Request or revoke administrator or root access for this agent"},
	{Name: "yolo", Label: "yolo", Desc: "Skip approval prompts for permitted actions. Blocked actions stay blocked."},
	{Name: "clear", Label: "clear", Desc: "Review and remove this conversation, then start a new chat"},
}

// hiddenCmds are commands the shell runs but does not list.
var hiddenCmds = []CmdInfo{{Name: "debug-lsp"}, {Name: "undo-n"}, {Name: "undo-all"}}

// slashCommand returns the command a draft line names, if any. Text that
// starts with an unknown "/word" (a path, for example) is not a command.
func slashCommand(name string) (CmdInfo, bool) {
	name = strings.ToLower(strings.TrimPrefix(name, "/"))
	for _, list := range [][]CmdInfo{availableCmds, hiddenCmds} {
		for _, c := range list {
			if c.Name == name {
				return c, true
			}
		}
	}
	return CmdInfo{}, false
}

func AvailableCmds() []CmdInfo {
	return availableCmds
}

func cmdsToItems(cmds []CmdInfo) []ui.ListItem {
	items := make([]ui.ListItem, len(cmds))
	for i, c := range cmds {
		items[i] = ui.ListItem{
			ID:     c.Name,
			Label:  c.Label,
			Detail: c.Desc,
			Icon:   c.Icon,
		}
	}
	return items
}

type Model struct {
	theme  *theme.Theme
	tokens *ui.TokenSet
	// surface is the fill role the composer sits on: the shell background
	// in the chat column and session decks, the popup fill in a dialog.
	surface ui.SemanticColor
	phone   bool // framed shell draft with an inline trailing action
	// padded reports a phone field laid out with its top padding row
	// (LayoutShell); the chips and the text sit below it.
	padded                bool
	inlineSend            bool
	input                 *ui.TextArea
	history               []prompthistory.Entry
	histIdx               int
	histDraft, histPrefix string
	historyGeneration     uint64
	historyLoading        bool
	draftEpoch            uint64
	draftRevision         uint64
	// sendingRevision is the draft revision submitted and awaiting its
	// durable receipt; zero when nothing is in flight.
	sendingRevision    uint64
	pasteSequence      uint64
	pendingPastes      map[uint64]bool
	attachmentOffset   int
	promptReferenceIDs map[string]bool
	histDraftTargets   []attachment.Target

	slashActive bool
	slashList   *ui.List
	// slash is the command token at the caret. A token that is the whole
	// draft is the command line itself; any other token was typed inside a
	// prompt and runs without consuming the rest of the draft.
	slash   slashToken
	agent   agentCommands
	mention mentionState

	showHint  bool
	width     int
	textWidth int
	thinking  bool
	blocking  bool
	spinFrame int
	refStore  ReferenceStore
	// clipboard is shared by every composer copy of one shell.
	clipboard *PromptClipboard
	copyText  func(string) tea.Cmd

	actionRegistry ActionRegistry
	// answer makes this the write-in of a question deck: Enter goes to the
	// next step, Up on the first line returns to the choices, and prompt
	// history, slash commands and the composer's top rule are absent. Every
	// editing, paste, attachment and chip behavior stays the composer's own.
	answer bool
	bare   bool // no rule above the text: one row is all there is
}

// ActionRegistry is the interface the input model needs to derive
// shortcut labels. Pointer so the value-type Model can carry it.
type ActionRegistry interface {
	HintFor(id string) string
	HintLabelFor(id string) string
}

// ActionRegistryAdapter bridges a concrete action registry (whose
// methods take a typed ActionID parameter) to the input model's
// string-based interface. Use it in the app layer where the concrete
// type is already known.
type ActionRegistryAdapter struct {
	HintForFn      func(id string) string
	HintLabelForFn func(id string) string
}

func (a ActionRegistryAdapter) HintFor(id string) string {
	if a.HintForFn != nil {
		return a.HintForFn(id)
	}
	return ""
}

func (a ActionRegistryAdapter) HintLabelFor(id string) string {
	if a.HintLabelForFn != nil {
		return a.HintLabelForFn(id)
	}
	return ""
}

// SetActionRegistry sets the action registry for shortcut derivation.
func (m *Model) SetActionRegistry(r ActionRegistry) {
	m.actionRegistry = r
}

func NewModel(t *theme.Theme) Model {
	tokens := ui.NewTokenSet(t)
	slashList := ui.NewList("input/slash", tokens)
	slashList.SetFlushRows(true)
	slashList.SetDetailColumn(true)
	slashList.SetActivateAction("slash.select")
	slashList.SetActivateOnClick(true)
	slashList.SetItems(cmdsToItems(availableCmds))
	mentionList := ui.NewList("input/mentions", tokens)
	mentionList.SetActivateAction(ActionMention)
	mentionList.SetActivateOnClick(true)
	mentionList.SetRowPainter(paintMentionRow)

	m := Model{
		theme:     t,
		tokens:    tokens,
		input:     ui.NewTextArea("input/chat", tokens, true),
		slashList: slashList,
		mention:   mentionState{list: mentionList},
		histIdx:   -1,
		showHint:  true,
		clipboard: NewPromptClipboard(),
		surface:   ui.ColorBg,
	}
	m.syncShellChrome()
	return m
}

// NewDraft creates a separate editor with the same shell configuration. Draft
// text, undo, history navigation and attachment identities remain session-owned.
func (m Model) NewDraft() Model {
	next := NewModel(m.theme)
	next.SetActionRegistry(m.actionRegistry)
	next.SetHistory(m.history)
	if m.width > 0 {
		next.SetWidth(m.width)
	}
	next.SetSpinFrame(m.spinFrame)
	next.showHint = m.showHint
	next.clipboard = m.clipboard // one copy memory per shell, across sessions
	if m.copyText != nil {
		next.SetClipboardCopy(m.copyText)
	}
	return next
}

// NewAnswerDraft creates a question write-in with this composer's shell
// configuration: the same editor, attachments, chips, paste promotion and
// copy memory, without commands. It has no prompt history until its owner
// sets one (SetHistory).
func (m Model) NewAnswerDraft() Model {
	next := NewModel(m.theme)
	next.answer = true
	next.showHint = false
	next.SetActionRegistry(m.actionRegistry)
	if m.clipboard != nil {
		next.clipboard = m.clipboard
	}
	if m.copyText != nil {
		next.SetClipboardCopy(m.copyText)
	}
	if m.refStore != nil {
		next.SetReferenceStore(m.refStore)
	}
	return next
}

// Answer reports whether this composer is a question write-in.
func (m Model) Answer() bool { return m.answer }

// SetPlaceholder sets the text shown while the draft is empty.
func (m *Model) SetPlaceholder(text string) { m.input.SetPlaceholder(text) }

// CursorVisualLine is the caret's visual row in the draft.
func (m Model) CursorVisualLine() int { return m.input.CursorVisualLine() }

// TextEditor exposes the draft editor to clipboard targets and context menus.
func (m Model) TextEditor() *ui.TextArea { return m.input }

// SuspendDraft fences asynchronous recall/paste/admission from an earlier
// activation without discarding the retained editor and its undo/history state.
func (m *Model) SuspendDraft() {
	m.DismissMentions()
	m.CancelPointerCapture()
	m.invalidatePendingPastes()
	m.historyGeneration++
	m.historyLoading = false
}

// SetTokens updates theme tokens on the TextArea and slash list.
func (m *Model) SetTokens(ts *ui.TokenSet) {
	m.tokens = ts
	if m.input != nil {
		m.input.SetTokens(ts)
	}
	if m.slashList != nil {
		m.slashList.SetTokens(ts)
	}
	if m.mention.list != nil {
		m.mention.list.SetTokens(ts)
	}
	m.syncShellChrome()
}

// SetSurfaceBackground places the composer on a surface: ui.ColorBg in the
// chat column and session decks, ui.ColorPopupBg inside a dialog window.
func (m *Model) SetSurfaceBackground(role ui.SemanticColor) {
	m.surface = role
	m.syncShellChrome()
}

// syncShellChrome keeps the editor and slash list on the composer's surface
// color. InputColors defaults to popup fill, which would paint a raised box
// under the agents prompt.
func (m *Model) syncShellChrome() {
	if m.mention.list != nil {
		m.mention.list.SetDefaultRowBackground(m.surface)
	}
	if m.slashList != nil {
		m.slashList.SetDefaultRowBackground(m.surface)
	}
	if m.input == nil || m.tokens == nil {
		return
	}
	m.input.SetBackgroundColor(m.tokens.Color(m.surface))
}

// SetTheme replaces the theme used for spacing and colors.
func (m *Model) SetTheme(t *theme.Theme) {
	if t == nil {
		return
	}
	m.theme = t
	m.SetTokens(ui.NewTokenSet(t))
	m.SetWidth(m.width)
}

func (m *Model) ShowHint() bool {
	return m.showHint
}

// ContextHint returns composer guidance for the shared bottom status region.
// The input view itself only renders editable content and slash results.
func (m *Model) ContextHint() string {
	h := ui.NewHint("input-hint", nil, nil)
	h.SetSegments(m.resolvedContextHelp())
	return h.PlainText()
}

// ContextHelpSegments returns status-bar hint segments for the chat input.
// The guidance persists while the prompt has text, keeping every chord
// actionable mid-draft (Enter sends, the newline chord breaks the line), and only
// hides via DismissHint. Callers with a full ActionRegistry should prefer
// these ActionSeg values.
func (m *Model) ContextHelpSegments() []ui.HintSegment {
	if m.historyLoading {
		return []ui.HintSegment{ui.TextSeg("Restoring prompt and attachments...")}
	}
	if !m.showHint {
		return nil
	}
	if m.thinking && !m.blocking {
		return []ui.HintSegment{
			ui.TextSeg("type to send a note to the agent"),
			ui.ActionSeg("input.submit"),
			ui.ChordSeg("Esc", "cancel"),
		}
	}
	return []ui.HintSegment{
		ui.ActionSeg("input.submit"),
		ui.ActionSeg("input.newline"),
		ui.ActionSeg("file.attach"),
		ui.ActionSeg("input.cancel"),
	}
}

func (m *Model) resolvedContextHelp() []ui.HintSegment {
	segs := m.ContextHelpSegments()
	if len(segs) == 0 {
		return nil
	}
	out := make([]ui.HintSegment, 0, len(segs))
	for _, seg := range segs {
		if seg.Kind != ui.HintKindAction {
			out = append(out, seg)
			continue
		}
		if m.actionRegistry != nil {
			if hl := m.actionRegistry.HintLabelFor(string(seg.ActionID)); hl != "" {
				parts := strings.SplitN(hl, " ", 2)
				if len(parts) == 2 {
					out = append(out, ui.ChordSeg(parts[0], parts[1]))
					continue
				}
				out = append(out, ui.TextSeg(hl))
				continue
			}
		}
		// Fallback when registry/adapter cannot resolve the action.
		switch seg.ActionID {
		case "input.submit":
			out = append(out, ui.ChordSeg("Enter", "send"))
		case "input.newline":
			out = append(out, ui.ChordSeg(ui.FormatShortcut(ui.NewlineChord), "new line"))
		case "file.attach":
			out = append(out, ui.ChordSeg("Ctrl+P", "attach file"))
		case "input.cancel":
			out = append(out, ui.ChordSeg("Esc", "exit"))
		default:
			out = append(out, seg)
		}
	}
	return out
}

func (m *Model) DismissHint() {
	m.showHint = false
}

func (m *Model) SetState(thinking, blocking bool) {
	m.thinking = thinking
	m.blocking = blocking
}

func (m *Model) SetWidth(w int) {
	m.width = w
	m.textWidth = m.textWidthFor(w)
	m.input.SetTextWidth(m.textWidth)
}

func (m *Model) SetSpinFrame(frame int) {
	m.spinFrame = frame
}

// SetHistory replaces the entries that the composer can recall.
func (m *Model) SetHistory(h []prompthistory.Entry) {
	m.history = h
}

// History returns the entries that the composer can recall.
func (m Model) History() []prompthistory.Entry {
	return m.history
}

func (m *Model) SetInput(s string) {
	m.SetReferenceDraft(s, nil)
	m.promptReferenceIDs = nil
	m.applyReferenceRanges(nil)
}

func (m *Model) ClearInput() {
	m.DismissMentions()
	m.invalidatePendingPastes()
	m.promptReferenceIDs = nil
	m.historyGeneration++
	m.historyLoading = false
	m.input.Clear()
	m.histIdx = -1
	m.histDraft = ""
	m.histPrefix = ""
	m.slashActive = false
	m.draftRevision++
}

// ClearDraft is the user's clear/cut action. Keep the native undo history and
// attachment identity allow-list; only the visible text is removed.
func (m *Model) ClearDraft() {
	m.DismissMentions()
	m.invalidatePendingPastes()
	m.historyGeneration++
	m.historyLoading = false
	m.input.ClearWithHistory()
	m.histIdx = -1
	m.histDraft, m.histPrefix = "", ""
	m.slashActive = false
	m.draftRevision++
}

func (m *Model) SetPrompt(p string) {
	m.input.SetPrompt(p)
}

func (m *Model) ResetPrompt() {
	m.input.SetPrompt("")
}

func (m Model) Height() int {
	return m.input.Height()
}

func (m Model) InputTextWidth() int {
	return m.textWidthFor(m.width)
}

// textAreaY returns the shell-local Y of the TextArea's first text row:
// one separator row, plus one chip row when reference chips are shown.
// MouseToInputPos maps shellinput-local Y against this row so a mouse hit
// lands on the same text position the shellinput screen paints.
func (m Model) textAreaY() int {
	y := m.chipRow() // includes a phone field's top padding
	if len(m.activePromptRefs()) > 0 {
		y++
	}
	return y
}

// MouseToInputPos maps a shellinput-LOCAL point (relative to the input shell
// rect, as delivered by the Host hit tree) to a flat rune index in the input
// value. It returns ok=false when the point is above the text area.
func (m Model) MouseToInputPos(mouseX, mouseY int) (runeIdx int, ok bool) {
	relY := mouseY - m.textAreaY()
	if relY < 0 {
		return -1, false
	}

	if bounds := m.input.Bounds(); bounds.H > 0 && relY >= bounds.H {
		return -1, false
	}
	pad, _ := m.inputGeometry(m.width)
	return m.input.MouseToFlatPos(mouseX-pad, relY), true
}

// InputSelecting reports a drag or selection in progress: true while the
// pointer owns the composer (IsSelecting) and true for a live selection.
func (m Model) InputSelecting() bool { return m.input.HasActiveSelection() || m.input.IsSelecting() }

// InputDragging distinguishes pointer capture from a retained keyboard range.
func (m Model) InputDragging() bool { return m.input.IsSelecting() }

// HasInputSelection reports an active non-empty text selection, ignoring an
// in-flight pointer drag (InputSelecting covers that).
func (m Model) HasInputSelection() bool { return m.input.HasActiveSelection() }

func (m Model) SelectedText() string { return m.input.SelectedText() }

func (m Model) InputSelectionRange() (start, end int) {
	return m.input.SelectionRange()
}

func (m *Model) ClearInputSelection() {
	defer m.recordDraftEdit(m.input.EditState())
	m.input.ClearSelection()
}

// CancelPointerCapture resets the composer's text-drag state when the Host
// revokes pointer capture without a matching release (another window claimed
// the pointer, the slot was hidden). It forwards to the TextArea so the drag
// flag can never outlive the pointer capture that justified it.
func (m *Model) CancelPointerCapture() { m.input.CancelPointerCapture() }

// CursorFlat returns the flat rune index of the text cursor. Attachment
// flows (context-menu remove/rename) use it to keep the caret stable while
// the draft text is rewritten.
func (m Model) CursorFlat() int { return m.input.CursorFlat() }

func (m Model) ScrollOffset() int { return m.input.ScrollOffset() }

func (m *Model) SetScrollOffset(offset int) {
	defer m.recordDraftEdit(m.input.EditState())
	m.input.SetScrollOffset(offset)
}

func (m *Model) SetSelection(anchor, end int) {
	defer m.recordDraftEdit(m.input.EditState())
	m.input.SetSelection(anchor, end)
}

func (m *Model) recordDraftEdit(before ui.TextAreaState) {
	after := m.input.EditState()
	if after.ContentRevision != before.ContentRevision {
		// An edited prompt from the history is a new draft: Down must not
		// replace it with the next one.
		m.histIdx = -1
	}
	if after != before {
		m.draftRevision++
		m.syncMention()
	}
}

// DraftRevision is a monotonic identity for the complete editable draft. It
// prevents a late admission result from clearing an edited or ABA-replaced
// composer value.
func (m Model) DraftRevision() uint64 { return m.draftRevision }

// MarkSending records that the draft at revision was submitted. The composer
// presents it as sending until the receipt clears it or the user edits it.
func (m *Model) MarkSending(revision uint64) { m.sendingRevision = revision }

// ClearSending ends the sending presentation for revision (or any, with 0).
func (m *Model) ClearSending(revision uint64) {
	if revision == 0 || m.sendingRevision == revision {
		m.sendingRevision = 0
	}
}

// Sending reports whether the shown draft is the one awaiting its receipt.
func (m Model) Sending() bool {
	return m.sendingRevision != 0 && m.sendingRevision == m.draftRevision
}
func (m *Model) SetDraftRevision(revision uint64) { m.draftRevision = revision }

// ClearInputAtRevision consumes only the exact draft submitted by an earlier
// command. A newer edit, selection/cursor change, or replacement is retained.
func (m *Model) ClearInputAtRevision(revision uint64) bool {
	if revision == 0 || m.draftRevision != revision {
		return false
	}
	m.ClearInput()
	return true
}

// SetCursorFlat moves the text cursor to a flat rune index.
func (m *Model) SetCursorFlat(pos int) {
	defer m.recordDraftEdit(m.input.EditState())
	m.input.SetCursorFlat(pos)
}

// HasDraftText reports whether the draft contains text or attachment chips
// without materializing the draft on each frame.
func (m Model) HasDraftText() bool { return m.input.Len() != 0 }

func (m Model) Value() string {
	return m.input.Value()
}

// SnapshotReferenceIDs returns the exact identities pinned to this draft,
// including currently unresolved attachments whose backing object is missing.
func (m Model) SnapshotReferenceIDs() []string {
	if m.promptReferenceIDs == nil {
		ids := m.ReferencedIDs()
		sort.Strings(ids)
		return ids
	}
	ids := make([]string, 0, len(m.promptReferenceIDs))
	for id := range m.promptReferenceIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m Model) DisplayValue() string {
	if m.refStore == nil {
		return m.input.Value()
	}
	return DisplayReferences(m.input.Value(), m.refStore.ListReferences())
}

func (m Model) ExpandedValue() string {
	if m.refStore == nil {
		return m.input.Value()
	}
	return ExpandReferences(m.input.Value(), m.refStore.ListReferences())
}

func (m Model) PromptReferences() []sessiondb.Reference {
	if m.refStore == nil {
		return nil
	}
	ids := m.ReferencedIDs()
	refs := make([]sessiondb.Reference, 0, len(ids))
	for _, id := range ids {
		if ref, ok := m.refStore.Reference(id); ok && ref.Active() {
			refs = append(refs, ref)
		}
	}
	return refs
}

func (m Model) SlashActive() bool {
	return m.slashActive
}

func (m Model) slashVisible() bool { return m.slashActive && !m.slashList.Bounds().Empty() }

// DismissSlashSuggestions closes the visible command list without consuming
// the draft. With no visible choice, Escape belongs to the shell.
func (m *Model) DismissSlashSuggestions() bool {
	if !m.slashVisible() {
		return false
	}
	m.slashActive = false
	return true
}

func (m Model) SlashFiltered() []CmdInfo {
	if m.slashList == nil {
		return nil
	}
	items := m.slashList.Items()
	cmds := make([]CmdInfo, len(items))
	for i, item := range items {
		cmds[i] = CmdInfo{
			Name:  item.ID,
			Label: item.Label,
			Desc:  item.Detail,
			Icon:  item.Icon,
		}
	}
	return cmds
}

// SetPhoneComposer reserves room for the outline and inline action before
// wrapping. A change of device must not touch the draft or its selection.
func (m *Model) SetPhoneComposer(phone bool) {
	if m.phone == phone {
		return
	}
	m.phone = phone
	if phone {
		m.SetSurfaceBackground(ui.ColorPopupSubtleBg) // the fill of every field (ui.FilterSurface)
	} else {
		m.SetSurfaceBackground(ui.ColorBg)
	}
}

// SendControl is Send as every composer for a mouse and keys shows it. label
// is another word for the same action, or empty.
func SendControl(tokens *ui.TokenSet, label string) (string, ui.SpanStyle) {
	if label == "" {
		label = "Send"
	}
	return ui.ActionIcon{Nerd: "\uf1d8"}.Prefix(tokens.NerdFont(), label), ui.ChipSpan(ui.ColorAccent, "Send")
}

// TextBounds is the place of the draft's text in the composer.
func (m Model) TextBounds() ui.Rect { return m.input.Bounds() }

// SetBare drops the rule above the text where a row is too valuable for it.
func (m *Model) SetBare(on bool) { m.bare = on }

// SetInlineSend reserves a desktop submit target without changing the draft.
func (m *Model) SetInlineSend(show bool) { m.inlineSend = show }

// ComposerActionBounds shares one width budget with text, chips and suggestions.
func (m Model) ComposerActionBounds(width, height int) ui.Rect {
	// Choosing a command and sending the draft are mutually exclusive.
	if m.slashActive {
		return ui.Rect{}
	}
	if !m.phone && m.inlineSend && width >= 24 {
		// Send, Talk and Note line up with Stop. Keep one cell on each
		// side of the word and reserve the icon and gap only if shown.
		label, _ := SendControl(m.tokens, "")
		w := rendering.VisibleWidth(label) + 2
		return ui.Rect{X: width - w - 1, Y: max(0, height-1), W: w, H: min(1, height)}
	}
	if !m.phone || width < 12 {
		return ui.Rect{}
	}
	bottom := max(0, height-phoneBottomRows)
	return ui.Rect{X: width - ui.PhoneMargin - phoneSendWidth, Y: max(0, bottom-ui.PhoneTargetRows), W: phoneSendWidth, H: min(bottom, ui.PhoneTargetRows)}
}

// Phone composer geometry: a rounded draft field on the phone margin with
// Attach inside its leading edge, and a separate Send button on the right
// margin, one column apart.
const (
	phoneSendWidth   = 6 // the size of every filled icon button, with the icon in its middle
	phoneAttachWidth = 5
	phoneFieldPad    = 2 // columns between the draft and the field's right edge
	phoneBottomRows  = 1 // a blank row between the field and the dock below
)

// PhoneFieldBounds is the draft field of a phone composer.
func (m Model) PhoneFieldBounds(width, height int) ui.Rect {
	if !m.phone || width < 12 {
		return ui.Rect{}
	}
	top := m.mentionOffset() + m.separatorRows()
	w := width - 2*ui.PhoneMargin
	if !m.slashActive {
		w -= phoneSendWidth + 1 // Send steps aside while a command is chosen
	}
	return ui.Rect{X: ui.PhoneMargin, Y: top, W: max(0, w), H: max(0, height-top-phoneBottomRows)}
}

// AttachBounds is the Attach control inside a phone composer's field: one
// touch target at its leading edge. It stands on the last rows, level with
// Send, however tall the text makes the field.
func (m Model) AttachBounds(width, height int) ui.Rect {
	field := m.PhoneFieldBounds(width, height)
	if field.Empty() || m.slashActive {
		return ui.Rect{}
	}
	h := min(field.H, ui.PhoneTargetRows)
	return ui.Rect{X: field.X, Y: field.Y + field.H - h, W: min(phoneAttachWidth, field.W), H: h}
}

// slashGap is the blank row between the draft and the commands. The field of a
// phone parts them already.
func (m Model) slashGap() int {
	if m.phone {
		return 0
	}
	return 1
}

// ShellHeight returns the draft and visible suggestion height for width.
func (m Model) ShellHeight(width int) int {
	h := m.separatorRows()
	if m.phone {
		h += 2 + phoneBottomRows // the field's padding rows and the bottom margin
	}
	if len(m.activePromptRefs()) > 0 {
		h++
	}
	h += m.inputVisualHeight(width)
	if m.slashActive {
		h += m.slashGap() + min(len(m.slashList.Items()), slashPageSize)
	}
	if m.mention.active {
		h += mentionPageSize
	}
	return h
}

// MaxComposerTextRows is a viewport limit, not a content limit. Typed, restored,
// and small pasted drafts remain complete while growing from one to six rows.
const MaxComposerTextRows = 6

func (m Model) inputGeometry(width int) (pad, areaWidth int) {
	if m.answer {
		// The deck's pane already supplies the reading inset.
		return 0, max(0, width)
	}
	pad = m.theme.Spacing.PadLR
	if m.phone {
		field := m.PhoneFieldBounds(width, 3)
		if !field.Empty() {
			return field.X + phoneAttachWidth, max(0, field.W-phoneAttachWidth-phoneFieldPad)
		}
		pad = 2
	}
	return ui.ContentInset(width-m.ComposerActionBounds(width, 1).W, pad)
}

// chipRow is the row of the attachment chips: below the top rule, and on a
// phone inside the rounded field, below its top padding (LayoutShell).
func (m Model) chipRow() int {
	row := m.mentionOffset() + m.separatorRows()
	if m.padded {
		row++
	}
	return row
}

// separatorRows is the docked composer's top rule. A question write-in sits
// inside a deck that draws its own chrome, so it has none.
func (m Model) separatorRows() int {
	if m.answer || m.bare {
		return 0
	}
	return 1
}

func (m Model) textWidthFor(width int) int {
	_, areaWidth := m.inputGeometry(width)
	return max(1, areaWidth-m.input.PromptPrefixWidth())
}

func (m Model) inputVisualHeight(width int) int {
	return min(MaxComposerTextRows, max(1, m.input.VisualLineCount(m.textWidthFor(width))))
}

// ComposerViewport exposes the visible draft rows for quiet scroll chrome.
// Geometry and offset remain owned by the same TextArea that paints and hits.
func (m Model) ComposerViewport() (first, last, total int) {
	height := m.input.Bounds().H
	total = m.input.TotalVisualLines()
	if height <= 0 {
		return 0, 0, total
	}
	first = m.input.ScrollOffset() + 1
	return first, min(total, first+height-1), total
}

func (m Model) activePromptRefs() []sessiondb.Reference {
	return m.PromptReferences()
}

// LayoutShell prepares TextArea and slash list bounds for a shell paint.
func (m *Model) LayoutShell(width, height int) {
	m.width = width
	m.SetWidth(width)
	pad, innerW := m.inputGeometry(width)
	height = m.draftHeight(height)
	y := m.layoutMentions(pad, innerW, height) + m.separatorRows()
	// The phone field's top padding row, unless a short pane would then
	// leave no row for the commands being chosen.
	m.padded = m.phone && !m.PhoneFieldBounds(width, height).Empty() &&
		(!m.slashActive || height-y-1-len(m.activePromptRefs()) >= m.inputVisualHeight(width)+1)
	if m.padded {
		y++
	}
	if len(m.activePromptRefs()) > 0 {
		y++
	}
	available := max(0, height-y)
	if m.slashActive && available > 1 {
		// Keep a choice reachable even when a wrapped draft fills a short pane.
		available--
	}
	inputH := min(m.inputVisualHeight(width), available)
	m.input.Layout(ui.LayoutContext{}, ui.Rect{X: pad, Y: y, W: innerW, H: inputH})
	var slash ui.Rect
	if m.slashActive {
		slashY := y + inputH
		if height-slashY > min(slashPageSize, len(m.slashList.Items())) { // as ShellHeight asks
			slashY += m.slashGap()
		}
		slashH := min(max(0, height-slashY), slashPageSize, len(m.slashList.Items()))
		inset := 1 // the round ends of a filled row
		slash = ui.Rect{X: pad, Y: slashY, W: innerW, H: slashH}
		if m.phone {
			// The commands fill the field from margin to margin.
			inset = 0
			slash.X, slash.W = ui.PhoneMargin, max(0, width-2*ui.PhoneMargin)
		}
		m.slashList.SetInset(inset)
	}
	m.slashList.Layout(ui.LayoutContext{}, slash)
}

// Keep the bottom edge only when the text still has at least one row.
func (m Model) draftHeight(height int) int {
	if m.phone && height >= 3 && (height >= 4 || len(m.activePromptRefs()) == 0) {
		return max(1, height-1-phoneBottomRows)
	}
	return height
}

// PaintShell paints separator, chips, TextArea, and slash list into buf.
func (m Model) PaintShell(buf *surface.CellBuffer, ox, oy, width, height int, ctx ui.PaintContext) {
	if buf == nil || width < 1 || height < 1 {
		return
	}
	bg := m.tokens.Color(m.surface)
	border := m.tokens.Color(ui.ColorBorder)
	top := m.mentionOffset()
	if top > 0 {
		m.mention.list.Paint(buf, ox, oy, ctx)
	}
	if field := m.PhoneFieldBounds(width, height); !field.Empty() {
		// The phone field is one rounded raised surface; the attach icon
		// and the Send button are mounted controls.
		field.X += ox
		field.Y += oy
		ui.PaintRoundedRect(buf, 0, 0, field, bg, m.tokens.Color(ui.ColorBg), m.tokens)
	} else if draftH := m.draftHeight(height); draftH < height {
		_, _, border = m.tokens.InputColors(ui.ResolveControlState(false, ctx.Focused, false, false, ctx.Hovered))
		ui.PaintOutline(buf, ui.Rect{X: ox, Y: oy + top, W: width, H: height - top}, m.tokens, border, bg)
	} else if m.separatorRows() > 0 && top < height {
		sep := strings.Repeat("─", max(0, width))
		buf.WriteString(ox, oy+top, sep, border, bg, 0)
	}

	if len(m.activePromptRefs()) > 0 && top+m.separatorRows() < height {
		m.paintRefChips(buf, ox, oy, width)
	}
	m.input.Paint(buf, ox, oy, ui.PaintContext{Focused: ctx.Focused, Frame: m.spinFrame, CaretHidden: ctx.CaretHidden})
	if m.slashVisible() {
		m.slashList.Paint(buf, ox, oy, ctx)
	}
}

// HandleShell routes mouse/key events that target the shell surface locally.
func (m *Model) HandleShell(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	before := m.input.EditState()
	result := m.handleShell(ctx, evt)
	m.recordDraftEdit(before)
	if result.Action != nil {
		if event, ok := result.Action.Payload.(Event); ok {
			result.Action.Payload = m.atRevision(event)
		}
	}
	return result
}

func (m *Model) handleShell(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if m.input != nil && m.input.IsSelecting() && (evt.Kind == ui.EventMouseMotion || evt.Kind == ui.EventMouseRelease) {
		return m.input.Handle(ui.ChildEventContext(ctx, m.input.Bounds()), evt)
	}
	if b := m.mention.list.Bounds(); m.mention.active && b.Contains(ctx.LocalX, ctx.LocalY) {
		if m.mention.pending {
			return ui.EventResult{Handled: true}
		}
		res := m.mention.list.Handle(ui.ChildEventContext(ctx, b), evt)
		if res.Action != nil && res.Action.ID == ActionMention {
			item, _ := res.Action.Payload.(ui.ListItem)
			res.Action = nil
			if selection, ok := m.selectMention(item); ok {
				res.Action = &ui.Action{ID: ActionMention, Payload: selection}
			}
		}
		return res
	}
	if ctx.LocalY == m.chipRow() && len(m.activePromptRefs()) > 0 {
		if evt.Kind == ui.EventMouseWheel {
			delta := 1
			if evt.MouseWheel.Button == tea.MouseWheelUp || evt.MouseWheel.Button == tea.MouseWheelLeft {
				delta = -1
			}
			m.attachmentOffset = max(0, min(len(m.activePromptRefs())-1, m.attachmentOffset+delta))
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
			for _, chip := range m.ReferenceChips(m.width) {
				if chip.Body.Contains(ctx.LocalX, ctx.LocalY) {
					if chip.ID == "" {
						m.attachmentOffset = chip.Next
						return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
					}
					return ui.EventResult{Handled: true, Action: &ui.Action{ID: "input.attachment.open", Payload: chip.ID}}
				}
				if chip.Remove.Contains(ctx.LocalX, ctx.LocalY) {
					return ui.EventResult{Handled: true, Action: &ui.Action{ID: "input.attachment.remove", Payload: chip.ID}}
				}
			}
		}
	}
	if m.slashActive {
		b := m.slashList.Bounds()
		if b.Contains(ctx.LocalX, ctx.LocalY) {
			res := m.slashList.Handle(ui.ChildEventContext(ctx, b), evt)
			if event, ok := m.activateSlashSelection(res.Action); ok {
				res.Action = nil
				if event != nil {
					res.Action = &ui.Action{ID: ActionSlashCommand, Payload: event}
				}
				res.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
			}
			return res
		}
	}
	if m.input != nil {
		b := m.input.Bounds()
		if ctx.LocalY >= b.Y && ctx.LocalY < b.Y+b.H {
			local := ctx
			local.LocalY = ctx.LocalY - b.Y
			local.LocalX = ctx.LocalX - b.X
			return m.input.Handle(local, evt)
		}
	}
	return ui.EventResult{}
}

var _ ui.PickableText = (*Model)(nil)

// PickText implements ui.PickableText for the draft, in cells of the composer.
func (m *Model) PickText(x, y int) bool {
	pad, top := m.textPlace()
	r := m.input.Bounds()
	return y >= top && y < top+r.H && m.input.PickText(x-pad, y-top)
}

// MovePicked implements ui.PickableText.
func (m *Model) MovePicked(x, y int, last, words bool) bool {
	pad, top := m.textPlace()
	return m.input.MovePicked(x-pad, y-top, last, words)
}

// PickedEnds implements ui.PickableText.
func (m *Model) PickedEnds() (ui.PickedEnds, bool) {
	ends, ok := m.input.PickedEnds()
	return ends.Moved(m.textPlace()), ok
}

// PickedText implements ui.PickableText.
func (m *Model) PickedText() string { return m.input.PickedText() }

// ClearPicked implements ui.PickableText.
func (m *Model) ClearPicked() { m.ClearInputSelection() }

// textPlace is where the text of the draft starts in the composer.
func (m *Model) textPlace() (x, y int) {
	pad, _ := m.inputGeometry(m.width)
	return pad, m.textAreaY()
}
