package input

import (
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/ui"
)

func (m Model) Update(msg tea.Msg, thinking, blocking bool) (Model, tea.Cmd, Event) {
	before := m.input.EditState()
	updated, cmd, event := m.update(msg, thinking, blocking)
	updated.recordDraftEdit(before)
	if key, ok := msg.(tea.KeyPressMsg); ok && (key.Text == "@" || key.Code == '@') &&
		updated.input.EditState() != before && !key.Mod.Contains(tea.ModCtrl) && !key.Mod.Contains(tea.ModAlt) {
		updated.startMention()
	}
	return updated, cmd, updated.atRevision(event)
}

func (m Model) update(msg tea.Msg, thinking, blocking bool) (Model, tea.Cmd, Event) {
	m.thinking = thinking
	m.blocking = blocking
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyEnter && m.historyLoading {
		return m, nil, nil
	}
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg:
		m.historyGeneration++
		m.historyLoading = false
	}

	if mouseMsg, ok := msg.(tea.MouseMsg); ok {
		return m.handleMouse(mouseMsg)
	}

	if key, ok := msg.(tea.KeyPressMsg); ok && m.answer {
		result, event := m.HandleAnswerKey(ui.EventContext{}, key)
		return m, result.Cmd, event
	}

	// Shared text-control chords run before every other key layer so a live
	// selection behaves identically while the slash popup is open (copy, cut,
	// Esc drops the selection first).
	if keyMsg, ok := msg.(tea.KeyPressMsg); ok {
		if updated, cmd, handled := m.applyClipboardChord(keyMsg); handled {
			return updated, cmd, nil
		}
	}
	if paste, ok := msg.(tea.PasteMsg); ok {
		m.DismissMentions()
		return m.handlePaste(paste.Content)
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyEnter && !ui.IsNewlineChord(key) && len(m.pendingPastes) > 0 {
		return m, nil, PastePendingEvent{}
	}

	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+p" {
			return m, nil, AttachFilesEvent{}
		}

		// The newline chord (Shift+Enter, Alt+Enter or Ctrl+J; see
		// ui.NewlineChord) breaks the line; every other Enter sends.
		if ui.IsNewlineChord(msg) {
			m.DismissMentions()
			m.slashActive = false
			cmd := m.input.Update(msg, false)
			return m, cmd, nil
		}

		if event, handled := m.updateMention(msg); handled {
			return m, nil, event
		}
		if m.slashVisible() {
			if cmd, event, handled := m.updateSlash(msg); handled {
				return m, cmd, event
			}
		}
		switch msg.Code {
		case tea.KeyEnter:
			text := m.input.Value()
			if strings.TrimSpace(text) == "" {
				if m.blocking {
					return m, nil, SubmitHeldEvent{}
				}
				return m, nil, nil
			}
			if event, ok := m.commitCommandLine(text); ok {
				return m, nil, event
			}
			return m, nil, m.submitDraft()

		case tea.KeyUp:
			if m.input.CursorVisualLine() == 0 {
				event := m.browseHistoryUp()
				return m, nil, event
			}
			cmd := m.input.Update(msg, false)
			return m, cmd, nil

		case tea.KeyDown:
			if m.input.CursorVisualLine() >= m.input.TotalVisualLines()-1 {
				event := m.browseHistoryDown()
				return m, nil, event
			}
			cmd := m.input.Update(msg, false)
			return m, cmd, nil

		default:
			if msg.Mod.Contains(tea.ModCtrl) && msg.Code == 's' {
				return m, nil, SettingsOpenEvent{}
			}
			if m.histIdx >= 0 {
				m.histPrefix = strings.TrimSpace(m.input.Value())
				m.histDraft = m.input.Value()
				m.histIdx = -1
			}
			cmd := m.input.Update(msg, false)
			m.syncSlashState()
			return m, cmd, nil
		}
	}

	return m, nil, nil
}

// HandleAnswerKey runs one key of a question write-in through the composer's
// layers: the shared clipboard chords, the pending-paste barrier, Attach
// files, then the deck's Enter and vertical arrows, and finally the editor. With
// a prompt history the arrows walk through it before they leave. The result
// reports whether a layer used the key, so an unused key (Esc without a
// selection, a global shortcut) still reaches the deck and the shell.
func (m *Model) HandleAnswerKey(ctx ui.EventContext, key tea.KeyPressMsg) (ui.EventResult, Event) {
	before := m.input.EditState()
	defer func() { m.recordDraftEdit(before) }()
	used := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if key.Code == tea.KeyEnter && m.historyLoading {
		return used, nil
	}
	m.historyGeneration++
	m.historyLoading = false
	if updated, cmd, handled := m.applyClipboardChord(key); handled {
		*m = updated
		used.Cmd = cmd
		return used, nil
	}
	if key.String() == "ctrl+p" {
		return used, AttachFilesEvent{}
	}
	if ui.IsNewlineChord(key) {
		// The composer's own newline path, so every chord breaks the line.
		used.Cmd = m.input.Update(key, false)
		return used, nil
	}
	switch key.Code {
	case tea.KeyEnter:
		if len(m.pendingPastes) > 0 {
			return used, PastePendingEvent{}
		}
		return used, AnswerNextEvent{}
	case tea.KeyUp:
		if key.Mod == 0 && !m.input.HasActiveSelection() && m.input.CursorVisualLine() == 0 {
			if len(m.history) > 0 {
				return used, m.browseHistoryUp()
			}
			return used, AnswerLeaveEvent{}
		}
	case tea.KeyDown:
		if key.Mod == 0 && !m.input.HasActiveSelection() && m.input.CursorVisualLine() >= m.input.TotalVisualLines()-1 {
			if m.BrowsingHistory() {
				return used, m.browseHistoryDown()
			}
			return used, AnswerLeaveEvent{Down: true}
		}
	}
	return m.input.Handle(ctx, ui.KeyEvent(key)), nil
}

func (m Model) handlePaste(content string) (Model, tea.Cmd, Event) {
	content = rendering.SanitizeForTerminal(ui.PastedLineBreaks(content))
	if content == "" {
		return m, nil, nil
	}
	if fragment, ok := m.clipboard.match(content); ok {
		// Text this shell copied from a composer: its attachments come too.
		return m, nil, m.BeginFragmentPaste(fragment)
	}

	if !m.promotePastedText(content) {
		m.input.InsertString(content)
		m.syncSlashState()
		return m, nil, nil
	}

	pending := m.BeginAttachment()
	pending.Content = content
	return m, nil, pending
}

// slashToken is a command name being typed at the caret: "/" at the start of
// the draft or after whitespace, through the caret, with whitespace or the end
// of the draft after it. Offsets are flat rune offsets of the draft.
type slashToken struct {
	start, end int
	whole      bool
}

// slashTokenAtCursor finds the command typed at the caret. A command can be
// started anywhere in a prompt, so the user does not have to delete a draft
// to open settings, compact or switch a session.
func (m *Model) slashTokenAtCursor() (slashToken, string, bool) {
	if m.input.HasActiveSelection() {
		return slashToken{}, "", false
	}
	text := []rune(m.input.Value())
	pos := m.input.CursorFlat()
	if pos < 0 || pos > len(text) || pos < len(text) && !unicode.IsSpace(text[pos]) {
		return slashToken{}, "", false
	}
	start := pos
	for start > 0 && !unicode.IsSpace(text[start-1]) {
		start--
	}
	if start == pos || text[start] != '/' {
		return slashToken{}, "", false
	}
	for _, ref := range m.RefRanges() {
		if ref.Start < pos && ref.End > start {
			return slashToken{}, "", false
		}
	}
	token := slashToken{start: start, end: pos}
	token.whole = start == 0 && strings.TrimSpace(string(text[pos:])) == ""
	return token, string(text[start+1 : pos]), true
}

// OpenCompletion opens the list of commands or mentions for the text before the
// caret, as if the person had just typed it here.
func (m *Model) OpenCompletion() {
	if m.startMention(); !m.mention.active {
		m.syncSlashState()
	}
}

func (m *Model) syncSlashState() {
	if m.answer {
		m.slashActive = false
		return
	}
	token, filter, ok := m.slashTokenAtCursor()
	if !ok {
		m.slashActive = false
		return
	}
	// Another command starts at the first row, not at the one typed before.
	same := m.slashActive && token.start == m.slash.start
	m.slash = token
	m.setSlashFilter(filter, same)
	m.slashActive = len(m.slashList.Items()) > 0
}

// setSlashFilter lists the commands for filter. keep leaves the selection on its
// command while that is among the best matches.
func (m *Model) setSlashFilter(filter string, keep bool) {
	filter = strings.ToLower(filter)
	// Commands whose name starts with the filter come first, so Tab and Enter
	// complete the command being typed; description matches follow.
	var named, described []ui.ListItem
	add := func(c CmdInfo, item ui.ListItem) {
		switch {
		case filter == "" || strings.HasPrefix(strings.ToLower(c.Name), filter):
			named = append(named, item)
		case strings.Contains(strings.ToLower(c.Desc), filter):
			described = append(described, item)
		}
	}
	for _, c := range availableCmds {
		add(c, ui.ListItem{ID: c.Name, Label: c.Label, Detail: c.Desc, Icon: c.Icon})
	}
	if m.slash.start == 0 && len(m.agent.list) > 0 {
		if filter == "" {
			named = append(named, ui.ListItem{Label: m.agent.agent, Header: true})
		}
		for _, c := range m.agent.list {
			add(c, m.agentItem(c, filter == ""))
		}
	}
	items := append(named, described...)
	prevID := ""
	if item, ok := m.slashList.Selected(); ok && keep {
		prevID = item.ID
	}
	m.slashList.SetItems(items)
	if prevID != "" {
		for i, it := range items {
			// A retained description match must not override an exact name
			// prefix as the query changes. Keep selection only within the
			// highest available relevance tier.
			if it.ID == prevID && (len(named) == 0 || i < len(named)) {
				m.slashList.SelectIndex(i)
				break
			}
		}
	}
}

// activateSlashSelection consumes the List's exact activation payload, so
// keyboard and pointer selection share command construction and draft cleanup.
func (m *Model) activateSlashSelection(action *ui.Action) (Event, bool) {
	if action == nil || action.ID != "slash.select" {
		return nil, false
	}
	item, ok := action.Payload.(ui.ListItem)
	if !ok || !item.Selectable() || item.ID == "" {
		return nil, false
	}
	if command, ok := m.agentCommand(item.ID); ok {
		return m.completeAgentCommand(command, true), true
	}
	if !m.slash.whole {
		return m.commitSlashToken(item.ID), true
	}
	return m.commitSlashCommand("/" + item.ID), true
}

// commitSlashToken runs a command chosen inside a prompt. Only the typed
// command name leaves the draft; the prompt, its attachments, undo history
// and caret stay, and the command gets none of the draft's attachments.
func (m *Model) commitSlashToken(name string) SlashCommandEvent {
	text := []rune(m.input.Value())
	start, end := m.slash.start, m.slash.end
	if start < 0 || end > len(text) || start > end {
		m.slashActive = false
		return SlashCommandEvent{Command: "/" + name}
	}
	switch {
	case end < len(text) && text[end] == ' ':
		end++
	case end == len(text) && start > 0 && text[start-1] == ' ':
		start--
	}
	m.input.DeleteRange(start, end)
	m.input.SetCursorFlat(start)
	m.slashActive = false
	return SlashCommandEvent{Command: "/" + name}
}

// commitCommandLine runs a draft whose first word names a command. A command
// with arguments takes the rest of the draft, as if picked from the list. Any
// other command runs alone, and the prompt after it stays in the composer. A
// first word that names no command leaves the draft a normal prompt, so a
// prompt that starts with a path is sent, never lost.
func (m *Model) commitCommandLine(text string) (Event, bool) {
	if !strings.HasPrefix(text, "/") {
		return nil, false
	}
	fields := strings.Fields(text)
	command, known := slashCommand(fields[0])
	if !known {
		if _, ok := m.agentCommand(fields[0]); ok {
			return nil, false // the agent gets it as a message
		}
		if len(fields) == 1 && !strings.ContainsAny(strings.TrimPrefix(fields[0], "/"), "/.") {
			// A mistyped command alone: say so and keep it for correction.
			return UnknownCommandEvent{Name: fields[0]}, true
		}
		return nil, false
	}
	if command.Args || len(fields) == 1 {
		return m.commitSlashCommand(text), true
	}
	runes := []rune(m.input.Value())
	start := len([]rune(text)) - len([]rune(strings.TrimLeft(text, " \t\r\n")))
	m.slash = slashToken{start: start, end: start + len([]rune(fields[0]))}
	if m.slash.end > len(runes) {
		return nil, false
	}
	return m.commitSlashToken(command.Name), true
}

func (m *Model) commitSlashCommand(command string) SlashCommandEvent {
	event := SlashCommandEvent{Command: command, ReferenceIDs: m.ReferencedIDs()}
	fields := strings.Fields(command)
	if len(fields) > 0 && len(event.ReferenceIDs) > 0 &&
		(strings.EqualFold(fields[0], "/goal") || strings.EqualFold(fields[0], "/loop")) {
		// These session commands store plain text only. Let the shell explain
		// the refusal while the original draft and attachment identities stay.
		m.slashActive = false
		return event
	}
	m.ClearInput()
	return event
}

// updateSlash handles only the visible list's keys. All other keys continue
// through the ordinary composer without a second clipboard or history pass.
func (m *Model) updateSlash(key tea.KeyPressMsg) (tea.Cmd, Event, bool) {
	switch key.Code {
	case tea.KeyEsc:
		return nil, nil, m.DismissSlashSuggestions()
	case tea.KeyTab:
		item, ok := m.slashList.Selected()
		if !ok {
			return nil, nil, false
		}
		if command, ok := m.agentCommand(item.ID); ok {
			return nil, m.completeAgentCommand(command, false), true
		}
		if !m.slash.whole {
			return nil, m.commitSlashToken(item.ID), true
		}
		m.invalidatePendingPastes()
		m.input.SetValue("/" + item.ID + " ")
		m.slashActive = false
		return nil, nil, true
	case tea.KeyEnter, tea.KeyUp, tea.KeyDown:
		res := m.slashList.Handle(ui.EventContext{}, ui.KeyEvent(key))
		if key.Code != tea.KeyEnter {
			return res.Cmd, nil, res.Handled
		}
		event, ok := m.activateSlashSelection(res.Action)
		if ok {
			return res.Cmd, event, true
		}
	}
	return nil, nil, false
}

func (m Model) handleMouse(msg tea.MouseMsg) (Model, tea.Cmd, Event) {
	// Older console transports encode wheel as MouseClickMsg. Keep that event's
	// history contract; actual wheel messages over the text body scroll its viewport.
	if click, ok := msg.(tea.MouseClickMsg); ok && !m.answer {
		if click.Button == tea.MouseWheelUp {
			return m, nil, m.browseHistoryUp()
		}
		if click.Button == tea.MouseWheelDown {
			return m, nil, m.browseHistoryDown()
		}
	}
	// Both the bridge and the mounted shell delegate gestures to TextArea. A
	// second press/motion implementation lost Shift, multi-click and unit bounds.
	mouse := msg.Mouse()
	pad, _ := m.inputGeometry(m.width)
	result := m.input.Handle(ui.EventContext{LocalX: mouse.X - pad, LocalY: mouse.Y - m.textAreaY()}, ui.NormalizeEvent(msg))
	return m, result.Cmd, nil
}

// applyClipboardChord applies the shared text-control clipboard chords
// (Ctrl+C / Ctrl+Shift+C copy, Ctrl+X cuts, Esc drops a selection) and the
// composer's own fallback on top of them: an unhandled plain Ctrl+C clears the
// draft, so the key copies when there is a selection and otherwise gives a
// fast "start over". The explicit Ctrl+Shift+C copy never clears anything.
// It reports whether the key was consumed.
func (m Model) applyClipboardChord(key tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	m.rememberClipboardChord(ui.ClipboardChordFor(key))
	if res, handled := m.input.HandleClipboardKey(key); handled {
		if ui.ClipboardChordFor(key) == ui.ClipboardChordCut && m.input.Value() == "" {
			m.invalidatePendingPastes()
		}
		// Cut or selection dismissal can change the slash token at the caret.
		m.syncSlashState()
		return m, res.Cmd, true
	}
	if ui.ClipboardChordFor(key) != ui.ClipboardChordCopy {
		return m, nil, false
	}
	if m.input.Value() == "" {
		return m, nil, true
	}
	m.ClearDraft()
	return m, nil, true
}
