package viewmodel

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/hostenv"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/usertext"
)

// Report a bug opens a filled-in bug form on Crude's GitHub issue tracker.
// The user reviews the text, decides whether a diagnostics report goes with
// it and sends it from the browser. An agent can open a prefilled draft with
// bug.report; the consent, the logs and the sending stay with the user.
const (
	bugReportOverlay ui.OverlayID = "bug-report"

	actionBugReportOpen   = "bug-report.open"
	actionBugReportCancel = "bug-report.cancel"
	actionBugReportAttach = "bug-report.attach"

	// bugReportForm is the repository's bug form; its field IDs are the
	// query parameters GitHub fills in.
	bugReportForm = "https://github.com/opencrude/crude/issues/new?template=03-bug.yml"
	// GitHub refuses longer addresses; a longer report goes by clipboard.
	bugReportMaxURL = 7500
)

// bugReportDraft is the text the user reviews before it leaves Crude.
type bugReportDraft struct {
	Title        string `json:"title"`
	WhatHappened string `json:"what_happened,omitempty"`
	Steps        string `json:"steps,omitempty"`
}

// bugReportState is the open dialog. Crude's issue tracker belongs to no
// workspace, so a workspace switch keeps the draft.
type bugReportState struct {
	dialog  *ui.FormDialog
	model   *ui.FormModel
	busy    bool
	picking bool
	files   []bugAttachment
}

type bugReportOpenedMsg struct {
	state      *bugReportState
	link       string
	clipboard  string
	path       string
	prepareErr error
	revealed   bool
	err        error
}

// openBugReport shows the form, filled in with draft.
func (m *App) openBugReport(draft bugReportDraft) {
	if m.bugReport != nil || m.overlayHost == nil {
		return
	}
	model := ui.NewFormModel()
	rows := 3
	if m.height < 24 {
		rows = 2
	}
	model.AddField(&ui.FieldState{ID: "title", Label: "Title", Value: ui.StringValue(draft.Title), Type: ui.FieldText, Placeholder: "A short summary of the problem"})
	model.AddField(&ui.FieldState{ID: "result", Label: "What happened", Value: ui.StringValue(draft.WhatHappened), Type: ui.FieldTextArea, Rows: rows,
		Placeholder: "Expected and actual result"})
	model.AddField(&ui.FieldState{ID: "steps", Label: "Steps to reproduce", Value: ui.StringValue(draft.Steps), Type: ui.FieldTextArea, Rows: rows,
		Placeholder: "Start with the first action"})
	model.AddField(ui.BoolFieldState("logs", "Include run logs", false,
		"Check the zip for private data."))
	nerd := m.rootHost.Tokens().NerdFont()
	dialog := ui.NewFormDialog(m.Theme, ui.FormDialogSpec{
		ID: "bug-report/body", FormID: "bug-report/form", BarID: "bug-report/actions", ErrorID: "bug-report/error",
		Model: model, Stacked: true, Commit: actionBugReportOpen, Cancel: actionBugReportCancel,
		Buttons: []ui.ActionBarButton{
			{ID: "bug-report/open", Label: "Open on GitHub", Action: actionBugReportOpen, Enabled: true, Variant: ui.VariantPrimary},
			{ID: "bug-report/attach", Label: bugAttachLabel(m.rootHost.Tokens(), 0), Action: actionBugReportAttach, Enabled: true, Variant: ui.VariantSecondary, KeepWithNext: true},
			{ID: "bug-report/cancel", Label: "Cancel", Action: actionBugReportCancel, Enabled: true, Variant: ui.VariantSecondary},
		},
	})
	w, h := min(70, max(1, m.width-4)), max(1, m.height-2)
	frame := ui.NewWindowFrameWidget(m.Theme, "bug-report/frame", ui.FrameDialog, "Report a bug", dialog, nil, false, w, h)
	frame.Frame().SetIcon(ui.BugIcon.ForFont(nerd))
	h = frame.Frame().Measure(ui.LayoutContext{}, ui.Loose(w, h)).H
	dialog.SetFocusHandler(frame.Host().Focus)
	frame.Host().Focus("bug-report/form")
	window := wm.NewFloatingWindow(string(bugReportOverlay), "", frame, w, h, wm.WithDecoration(false), wm.WithMovable(true), wm.WithResizable(true),
		wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(window, m.width, m.height)
	state := &bugReportState{dialog: dialog, model: model}
	m.bugReport = state
	m.overlayHost.Open(bugReportOverlay, window, ui.ModalDialogPolicy(), func() {
		if m.bugReport == state {
			m.bugReport = nil
		}
	})
}

func (s *bugReportState) draft() bugReportDraft {
	value := func(id string) string { return strings.TrimSpace(s.model.Field(id).Value.String()) }
	return bugReportDraft{Title: value("title"), WhatHappened: value("result"), Steps: value("steps")}
}

// handleBugReportAction runs the dialog's decisions.
func (m *App) handleBugReportAction(id string) tea.Cmd {
	state := m.bugReport
	if state == nil {
		return nil
	}
	if id == actionBugReportCancel {
		if !state.busy {
			m.overlayHost.Close(bugReportOverlay)
		}
		return nil
	}
	if state.busy {
		return nil
	}
	if id == actionBugReportAttach {
		return m.openBugAttachmentMenu(state)
	}
	if state.draft().Title == "" {
		m.setBugReportProblem(state, "Write a short title.")
		return nil
	}
	m.setBugReportBusy(state, true)
	if !ui.BoolFieldValue(state.model.Field("logs")) {
		return m.openBugReportPage(state, "")
	}
	if m.diagnosticsReport == nil {
		m.setBugReportBusy(state, false)
		m.setBugReportProblem(state, "Cannot save diagnostics. Turn off Include run logs.")
		return nil
	}
	m.setBugReportProblem(state, "Saving diagnostics…")
	return m.writeDiagnosticsReport(state)
}

func (m *App) applyBugReportLogs(msg diagnosticsReportSavedMsg) tea.Cmd {
	if msg.bug != m.bugReport {
		return nil
	}
	if msg.err != nil {
		m.setBugReportBusy(msg.bug, false)
		m.setBugReportProblem(msg.bug, usertext.Join("Crude could not save diagnostics", usertext.Reason(msg.err), "Try again, or turn off Include run logs"))
		return nil
	}
	m.shellLog("INFO", "DIAGNOSTICS", "bug_report_logs_saved", "path", msg.path)
	return m.openBugReportPage(msg.bug, msg.path)
}

// openBugReportPage opens the filled-in form and shows any attachments
// together in the file manager. Over SSH, where Crude
// cannot start a browser on the user's computer, the link goes to the
// clipboard instead.
func (m *App) openBugReportPage(state *bugReportState, logs string) tea.Cmd {
	name := ""
	if logs != "" {
		name = filepath.Base(logs)
	}
	link, clipboard := bugReportLink(state.draft(), m.bugReportEnvironment(), name)
	remote := hostenv.SSHSession(os.Getenv)
	files := state.files
	launch := asyncIOStateFor(m)
	browser, desktop := launch.browserLaunch, launch.desktopLaunch
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		result := bugReportOpenedMsg{state: state, link: link, clipboard: clipboard, path: logs}
		if len(files) > 0 {
			result.path, result.prepareErr = prepareBugAttachments(ctx, launch, files, logs)
			if result.prepareErr != nil {
				return result
			}
		}
		if remote {
			result.err = errBugReportRemote
			return result
		}
		result.err = browser(ctx, link)
		if result.err == nil && result.path != "" {
			result.revealed = desktop(ctx, result.path, len(files) == 0) == nil
		}
		return result
	})
}

var errBugReportRemote = usertext.InputError("Crude runs over SSH here and cannot open a browser on your computer")

func (m *App) applyBugReportOpened(msg bugReportOpenedMsg) tea.Cmd {
	if msg.state != m.bugReport {
		return nil
	}
	m.setBugReportBusy(msg.state, false)
	if msg.prepareErr != nil {
		m.setBugReportProblem(msg.state, "Could not prepare attachments.")
		m.Feedback.NotifyFailure("Could not prepare attachments", msg.prepareErr)
		return nil
	}
	copyText := msg.clipboard
	if msg.err != nil {
		// Keep the draft open, and give the user the link to open by hand.
		copyText = msg.link
		if msg.clipboard != "" {
			copyText = msg.link + "\n\n" + msg.clipboard
		}
		m.setBugReportProblem(msg.state, "Open the copied link in a browser.")
		if msg.path != "" {
			m.Feedback.NotifyInfo("Report files: " + msg.path + ". Check them before sharing.")
		}
		return m.clipboardCopyCommand(copyText)
	}
	m.overlayHost.Close(bugReportOverlay)
	notice := "Your bug report is open on GitHub. Check it, then submit it."
	if msg.clipboard != "" {
		notice = "Your bug report is open on GitHub. The description is on your clipboard: paste it into the form, then submit it."
	}
	if msg.revealed {
		notice = "Check the report files, then drag them into the GitHub form before you submit it."
	} else if msg.path != "" {
		notice = "Check these files and attach them on GitHub: " + msg.path
	}
	if msg.clipboard != "" && msg.path != "" {
		notice += " Paste the description from the clipboard."
	}
	m.Feedback.NotifyInfo(notice)
	if copyText != "" {
		return m.clipboardCopyCommand(copyText)
	}
	return nil
}

func (m *App) setBugReportProblem(state *bugReportState, text string) {
	state.dialog.SetError(text)
	if fw := m.overlayHost.Window(bugReportOverlay); fw != nil {
		fw.MarkContentDirty()
	}
}

func (m *App) setBugReportBusy(state *bugReportState, busy bool) {
	state.busy = busy
	for _, field := range state.model.Fields() {
		field.Disabled = busy
	}
	for _, action := range []string{actionBugReportOpen, actionBugReportAttach, actionBugReportCancel} {
		state.dialog.Actions().SetEnabled(action, !busy)
	}
	if !busy {
		state.dialog.SetError("")
	}
}

// bugReportEnvironment is the form's version and environment line: what
// a developer needs first, without paths or account names.
func (m *App) bugReportEnvironment() string {
	health := m.connectionHealth()
	facts := []string{"Crude " + firstNonempty(formatConnectionBuild(health.tuiVersion, health.tuiBuildID), "unknown build")}
	if core := formatConnectionBuild(health.status.CoreVersion, health.status.CoreBuildID); core != "" {
		facts = append(facts, "core "+core)
	}
	facts = append(facts, runtime.GOOS+"/"+runtime.GOARCH)
	switch {
	case os.Getenv("WT_SESSION") != "":
		facts = append(facts, "Windows Terminal")
	case os.Getenv("TERM_PROGRAM") != "":
		facts = append(facts, os.Getenv("TERM_PROGRAM"))
	case os.Getenv("TERM") != "":
		facts = append(facts, os.Getenv("TERM"))
	}
	if hostenv.SSHSession(os.Getenv) {
		facts = append(facts, "SSH")
	}
	if health.remote {
		facts = append(facts, "remote core")
	}
	return strings.Join(facts, " · ")
}

// bugReportLink fills GitHub's bug form. A report too long for an address
// keeps its title and environment in the link; the description goes on the
// clipboard, which is returned.
func bugReportLink(d bugReportDraft, environment, logs string) (link, clipboard string) {
	evidence := ""
	if logs != "" {
		evidence = "Diagnostics report: " + logs
	}
	build := func(steps, result string) string {
		q := url.Values{}
		q.Set("title", d.Title)
		q.Set("environment", environment)
		q.Set("steps", steps)
		q.Set("result", result)
		if evidence != "" {
			q.Set("evidence", evidence)
		}
		return bugReportForm + "&" + q.Encode()
	}
	link = build(d.Steps, d.WhatHappened)
	if len(link) <= bugReportMaxURL {
		return link, ""
	}
	clipboard = "Steps to reproduce\n\n" + d.Steps + "\n\nExpected and actual result\n\n" + d.WhatHappened
	return build("Pasted below.", "The description is too long for a link. Paste it from your clipboard."), clipboard
}
