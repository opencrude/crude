package viewmodel

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/usertext"
)

const sessionClearOverlay ui.OverlayID = "session-clear"

type sessionClearPreviewMsg struct {
	owner      shellport.Workspace
	generation uint64
	plan       coreprotocol.SessionClearPlan
	err        error
}

type sessionClearedMsg struct {
	owner         shellport.Workspace
	generation    uint64
	err, draftErr error
	sessionID     string
	keepPrompts   bool
}

func (m *App) previewSessionClear(id string) tea.Cmd {
	service, ok := m.ws.(shellport.SessionCleaner)
	if !ok {
		m.Feedback.NotifyInfo("Connect to the core to clear a session.")
		return nil
	}
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		plan, err := service.PreviewSessionClear(ctx, id)
		return sessionClearPreviewMsg{owner: owner, generation: gen, plan: plan, err: err}
	}
}

func (m *App) showSessionClearPreview(msg sessionClearPreviewMsg) {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return
	}
	if msg.err != nil {
		m.showOperationError("Session cannot be cleared", msg.err)
		return
	}
	plan := msg.plan
	var remove, keep []string
	remove = append(remove, "conversation, attachments and notices")
	for _, item := range []struct {
		name string
		keep bool
	}{{"saved prompts", plan.Keep.KeepPrompts}, {"memories and learning", plan.Keep.KeepMemory}, {"Board history", plan.Keep.KeepBoard}} {
		if item.keep {
			keep = append(keep, item.name)
		} else {
			remove = append(remove, item.name)
		}
	}
	detail := "Remove: " + strings.Join(remove, ", ") + ".\n"
	if len(keep) > 0 {
		detail += "Keep: " + strings.Join(keep, ", ") + ".\n"
	}
	detail += "Project files and file restore points stay. You cannot undo this."
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Clear session", Question: "Permanently clear " + plan.Label + "?", Detail: detail,
		Width: min(66, max(24, m.width-4)), Severity: ui.ConfirmPromptWarning, FocusedIndex: 0,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Cancel", ActionID: ui.ConfirmActionNo}, {Label: "Clear session", ActionID: ui.ConfirmActionYes}}})
	m.openOneShotConfirm(sessionClearOverlay, frame, func(index int) tea.Cmd {
		if index != 1 || msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
			return nil
		}
		service := msg.owner.(shellport.SessionCleaner)
		client := m.composer.draftClient
		var record *composerDraftRecord
		if client != nil {
			record = client.record(plan.SessionID) // the composer's own record
		}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			err := service.ClearSession(ctx, coreprotocol.SessionClearRequest{SessionID: plan.SessionID, Token: plan.Token})
			var draftErr error
			if err == nil && record != nil {
				draftErr = record.forget(client, ctx)
			}
			return sessionClearedMsg{owner: msg.owner, generation: msg.generation, err: err, draftErr: draftErr, sessionID: plan.SessionID, keepPrompts: plan.Keep.KeepPrompts}
		}
	})
}

func (m *App) applySessionCleared(msg sessionClearedMsg) tea.Cmd {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if msg.err != nil {
		m.showOperationError("Could not finish clearing the session", msg.err)
		return nil
	}
	if !msg.keepPrompts {
		project := m.ws.RootPath()
		m.forgetPromptReplica(func(entry prompthistory.Entry) bool {
			return entry.SessionID == msg.sessionID && entry.Project == project
		})
	}
	if msg.draftErr != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("Session cleared. Crude could not delete the draft for it in this window", usertext.Reason(msg.draftErr)), usertext.Detail(msg.draftErr))
	} else {
		m.Feedback.NotifyInfo("Session cleared.")
	}
	return tea.Batch(m.loadRemotePromptHistory(), m.refreshMemoryBrowser())
}
