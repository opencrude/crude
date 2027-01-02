package viewmodel

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/tui/fileicons"
	"crude/tui/input"
	"crude/tui/screens/statusoverview"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/attachment"
	"crude/workspace"
)

type remotePromptHistoryMsg struct {
	owner             shellport.Workspace
	store             *prompthistory.Store
	generation        uint64
	historyGeneration uint64
	entries           []prompthistory.Entry
	err               error
}

// loadRemotePromptHistory is scheduled by Init, never executed in Update.
func (m *App) loadRemotePromptHistory() tea.Cmd {
	service, ok := m.ws.(shellport.PromptHistory)
	if !ok || m.composer.history == nil {
		return nil
	}
	owner, store, generation, historyGeneration := m.ws, m.composer.history, m.workspaces.switchGen.Load(), m.composer.historyGeneration
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		entries, err := service.ListPromptHistory(ctx)
		return remotePromptHistoryMsg{owner: owner, store: store, generation: generation, historyGeneration: historyGeneration, entries: entries, err: err}
	}
}

func (m *App) recordRemoteSessionPrompt(sessionID, text string, refs []sessiondb.Reference, targets ...attachment.Target) (tea.Cmd, bool) {
	service, ok := m.ws.(shellport.PromptHistory)
	if !ok {
		return nil, false
	}
	text, attachments := capturedPromptAttachments(text, refs, targets)
	if text == "" || m.composer.history == nil {
		return nil, true
	}
	owner, store, generation, historyGeneration := m.ws, m.composer.history, m.workspaces.switchGen.Load(), m.composer.historyGeneration
	return func() tea.Msg {
		result := remotePromptHistoryMsg{owner: owner, store: store, generation: generation, historyGeneration: historyGeneration}
		if sessionID == "" {
			result.err = errors.New("prompt history needs an exact open session")
			return result
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		result.entries, result.err = service.RecordPromptHistory(ctx, sessionID, text, attachments)
		return result
	}, true
}

func capturedPromptAttachments(text string, refs []sessiondb.Reference, targets []attachment.Target) (string, []prompthistory.Attachment) {
	left := strings.TrimLeftFunc(text, unicode.IsSpace)
	offset := utf8.RuneCountInString(text[:len(text)-len(left)])
	text = strings.TrimRightFunc(left, unicode.IsSpace)
	byID := make(map[string]sessiondb.Reference, len(refs))
	for _, ref := range refs {
		byID[ref.ID] = ref
	}
	if len(targets) == 0 {
		for _, span := range input.FindRefRanges(text, refs) {
			targets = append(targets, attachment.Target{
				Start: span.Start + offset, End: span.End + offset, ReferenceID: span.ID, Label: byID[span.ID].DisplayName(),
			})
		}
	}
	var attachments []prompthistory.Attachment
	runes := []rune(text)
	end := 0
	for _, target := range targets {
		start, stop := target.Start-offset, target.End-offset
		ref, ok := byID[target.ReferenceID]
		if !ok || start < end || stop <= start || stop > len(runes) || string(runes[start:stop]) != ref.DisplayName() {
			continue
		}
		attachments = append(attachments, prompthistory.Attachment{Start: start, End: stop, Reference: ref})
		end = stop
	}
	return text, attachments
}

func (m *App) applyRemotePromptHistory(msg remotePromptHistoryMsg) {
	if msg.owner != m.ws || msg.store != m.composer.history || msg.generation != m.workspaces.switchGen.Load() || msg.historyGeneration != m.composer.historyGeneration {
		return
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not update the prompt history", msg.err)
		return
	}
	m.composer.history.InstallReplica(msg.entries)
	m.syncPromptRecall()
	if m.overlayHost != nil && m.overlayHost.IsOpen(ui.OverlayPromptHistory) {
		m.renderPromptHistory()
	}
}

// forgetPromptReplica removes an acknowledged deletion locally. A response
// from before the deletion cannot reinstall that prompt in composer recall.
func (m *App) forgetPromptReplica(match func(prompthistory.Entry) bool) {
	m.composer.historyGeneration++
	if m.composer.history == nil {
		return
	}
	entries := m.composer.history.Entries()
	entries = slices.DeleteFunc(entries, match)
	m.composer.history.InstallReplica(entries)
	m.syncPromptRecall()
	if m.overlayHost.IsOpen(ui.OverlayPromptHistory) {
		m.renderPromptHistory()
	}
}

type promptHistorySavedMsg struct {
	store *prompthistory.Store
	err   error
}

type promptHistoryRestoredMsg struct {
	session    *workspace.Session
	store      promptrefs.SessionStore
	generation uint64
	revision   uint64
	draft      string
	text       string
	spans      []attachment.Target
	err        error
}

func (m *App) recallPrompt(event input.HistoryRecallEvent) tea.Cmd {
	if !m.composer.input.HistoryRecallCurrent(event.Generation) {
		return nil
	}
	if len(event.Entry.Attachments) == 0 {
		if store := m.RefStore(); store != nil {
			m.composer.input.SetReferenceStore(store)
		} else {
			m.composer.input.SetReferenceStore(nil)
		}
		m.composer.input.FinishHistoryRecall(event.Generation, event.Entry.Text, nil, true)
		m.persistComposerDraftIfChanged()
		return nil
	}
	owner, store, draft := m.ActiveSession, m.RefStore(), m.composer.input.Value()
	revision := m.composer.input.DraftRevision()
	if store == nil {
		m.composer.input.FinishHistoryRecall(event.Generation, "", nil, false)
		m.Feedback.NotifyError("Open an agent session to restore attachments")
		return nil
	}
	return func() tea.Msg {
		text, spans, err := store.RestorePrompt(event.Entry)
		return promptHistoryRestoredMsg{session: owner, store: store, generation: event.Generation, revision: revision, draft: draft, text: text, spans: spans, err: err}
	}
}

func (m *App) applyPromptHistory(msg promptHistoryRestoredMsg) {
	if msg.session != m.ActiveSession || msg.store != m.RefStore() || !m.composer.input.HistoryRecallCurrent(msg.generation) {
		return
	}
	if msg.revision != m.composer.input.DraftRevision() || msg.draft != m.composer.input.Value() {
		m.composer.input.FinishHistoryRecall(msg.generation, "", nil, false)
		return
	}
	// Recall imports into the session store, which need not yet be the
	// shell input's projection (for example after creating a session from
	// the launcher). Bind that same owner before installing its exact IDs.
	// Otherwise the labels paint as prose and Send drops every attachment.
	if msg.err == nil {
		m.composer.input.SetReferenceStore(msg.store)
	}
	if !m.composer.input.FinishHistoryRecall(msg.generation, msg.text, msg.spans, msg.err == nil) {
		return
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not restore the prompt", msg.err)
		return
	}
	m.persistComposerDraftIfChanged()
}

func (m *App) openPromptHistory() tea.Cmd {
	m.renderPromptHistory()
	return m.loadRemotePromptHistory()
}

func (m *App) renderPromptHistory() {
	if m.overlayHost == nil || m.composer.history == nil {
		return
	}
	entries := m.composer.history.Entries()
	items := make([]statusoverview.Item, 0, len(entries))
	for _, entry := range slices.Backward(entries) {

		attachmentIDs := make(map[string]bool)
		unavailable := false
		lines := []statusoverview.DetailLine{{Label: "Prompt", Value: entry.Text}}
		for index, attachment := range entry.Attachments {
			ref := attachment.Reference
			if attachmentIDs[ref.ID] {
				continue
			}
			attachmentIDs[ref.ID] = true
			value, role := ref.Caption(), ui.ColorMuted
			if attachment.Unavailable {
				unavailable = true
				value += " (unavailable)"
				role = ui.ColorError
			}
			action := ""
			if !attachment.Unavailable {
				action = "prompt:attachment:" + entry.ID + ":" + strconv.Itoa(index)
			}
			lines = append(lines, statusoverview.DetailLine{Label: "Attachment", Value: value, Role: role, Action: action})
		}
		kind := "" // a prompt is text unless it says otherwise
		if len(attachmentIDs) > 0 {
			kind = fmt.Sprintf("%d attached", len(attachmentIDs))
		}
		if unavailable {
			kind = "Missing media"
		}
		// The list has the prompts of every project, so each row names its own.
		project, folder := "Unknown project", ""
		if entry.Project != "" {
			project, folder = fileicons.Base(strings.TrimRight(entry.Project, `/\`)), ui.ShortPath(entry.Project)
		}
		lines = append(lines, statusoverview.DetailLine{Label: "Project", Value: cmp.Or(folder, project)})
		if kind != "" {
			kind = " · " + kind
		}
		kind = project + kind
		items = append(items, statusoverview.Item{
			ID: entry.ID, Label: time.Unix(entry.LastSeen, 0).Local().Format("Jan 02 15:04"),
			Context: strings.Join(strings.Fields(entry.Text), " "), Summary: kind,
			Lines: lines, PrimaryAction: "prompt:restore:" + entry.ID,
			PrimaryLabel: "Use in composer", PrimaryEnabled: true,
		})
	}
	if len(items) == 0 {
		items = append(items, statusoverview.Item{ID: "empty", Label: "No prompt history yet. Sent prompts and attachments appear here.", Header: true})
	}
	screen := statusoverview.NewStats(m.Theme, items)
	screen.SetSearchPlaceholder("Search prompts and attachments")
	w, h := fitFloatingSize(m.width, m.height, 112, 24, 40, 10)
	frame := ui.NewWindowFrameWidget(m.Theme, "prompt-history-frame", m.windowRole(), "Prompt History", screen, nil, true, w, h)
	screen.SetFocusHandler(frame.Focus)
	frame.Focus(statusoverview.SearchID)
	win := wm.NewFloatingWindow(string(ui.OverlayPromptHistory), "Prompt History", frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithClosable(true), wm.WithFocusable(true), wm.WithModal(true))
	m.placeWindow(win)
	m.overlayHost.Open(ui.OverlayPromptHistory, win, ui.ModalDialogPolicy(), nil)
}
