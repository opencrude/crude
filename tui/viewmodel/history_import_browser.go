package viewmodel

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/sessionimport"
	"crude/core/shellport"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace"
)

const historyImportOverlay ui.OverlayID = "history-import-browser"

// historyImportBrowser lists the sessions that other agents keep on the
// core's computer, shows one whole, and saves it as a Crude session only
// when the person confirms. Reading starts no agent and changes no file of
// the agents.
type historyImportBrowser struct {
	ui.Base
	owner      shellport.Workspace
	reader     shellport.HistoryImport
	generation uint64
	sequence   uint64
	ctx        context.Context
	search     *ui.FilterField
	list       *ui.List
	detail     *ui.TextArea
	actions    *ui.ActionBar
	rules      [3]int // below the search, the list and the text
	busy       bool
	allFolders bool
	entries    []sessionimport.Entry
	next       string
	problems   []sessionimport.Problem
	preview    *workspace.HistoryPreview
	previewed  sessionimport.Entry
	// continueWith is the agent program account that can continue the
	// previewed session, if any.
	continueWith *provider.Account
}

type historyImportMsg struct {
	p        *historyImportBrowser
	sequence uint64
	action   string
	entry    sessionimport.Entry
	page     sessionimport.Page
	more     bool
	preview  workspace.HistoryPreview
	err      error
}

func (p *historyImportBrowser) Children() []ui.Component {
	return []ui.Component{p.search, p.list, p.detail, p.actions}
}

func (p *historyImportBrowser) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	const inset = ui.WindowInset
	p.search.Layout(ctx, ui.WindowFieldRect(r.W, 0))
	lh := min(8, max(0, (r.H-5)/2))
	bottom := max(0, r.H-1)
	p.list.Layout(ctx, ui.Rect{Y: 2, W: r.W, H: lh})
	p.detail.Layout(ctx, ui.Rect{X: inset, Y: 3 + lh, W: max(0, r.W-2*inset), H: max(0, bottom-lh-4)})
	p.actions.Layout(ctx, ui.Rect{X: inset, Y: bottom, W: max(0, r.W-2*inset), H: min(1, r.H)})
	p.rules = [3]int{1, 2 + lh, bottom - 1}
}

// WindowRules implements ui.WindowRuler.
func (p *historyImportBrowser) WindowRules() []int { return p.rules[:] }

func (p *historyImportBrowser) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := p.Bounds()
	for _, y := range p.rules {
		ui.PaintWindowRule(buf, ox+r.X, oy+r.Y, ui.Rect{Y: y, W: r.W, H: 1}, p.search.Tokens())
	}
}

func (p *historyImportBrowser) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() {
		return p.actions.Handle(ctx, e)
	}
	return ui.EventResult{}
}

func (p *historyImportBrowser) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	if p.busy && a.ID != "close" {
		return ui.EventResult{Handled: true}
	}
	msg := historyImportMsg{p: p, action: a.ID}
	switch a.ID {
	case "list.activate":
		if item, ok := a.Payload.(ui.ListItem); ok {
			msg.entry, _ = item.Payload.(sessionimport.Entry)
		}
		msg.action = "preview"
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

func (p *historyImportBrowser) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: "Import a session of another agent"}
}

// selected is the list's selected session.
func (p *historyImportBrowser) selected() (sessionimport.Entry, bool) {
	item, ok := p.list.Selected()
	if !ok {
		return sessionimport.Entry{}, false
	}
	entry, ok := item.Payload.(sessionimport.Entry)
	return entry, ok
}

// ready reports whether a session is previewed. Import saves the previewed
// session, the one that the preview shows, whatever row is selected.
func (p *historyImportBrowser) ready() bool {
	return !p.busy && p.preview != nil && p.preview.Record != nil
}

func (p *historyImportBrowser) buttons() {
	ready := p.ready()
	scope := "All folders"
	if p.allFolders {
		scope = "This folder"
	}
	importLabel := "Import"
	if ready && p.preview.Imported != "" {
		importLabel = "Import again"
	}
	buttons := []ui.ActionBarButton{
		{Label: "Close", Action: "close", Enabled: true, Variant: ui.VariantSecondary},
		{Label: scope, Action: "scope", Enabled: !p.busy, Variant: ui.VariantSecondary},
		{Label: "More", Action: "more", Enabled: !p.busy && p.next != "", Variant: ui.VariantSecondary},
		{Label: "Preview", Action: "preview", Enabled: !p.busy, Variant: ui.VariantSecondary},
	}
	if ready && p.preview.Imported != "" {
		buttons = append(buttons, ui.ActionBarButton{Label: "Open", Action: "open", Enabled: true, Variant: ui.VariantSecondary})
	}
	buttons = append(buttons, ui.ActionBarButton{Label: importLabel, Action: "import", Enabled: ready, Variant: ui.VariantPrimary})
	if ready && p.continueWith != nil {
		buttons = append(buttons, ui.ActionBarButton{Label: "Continue in " + agentAccountName(*p.continueWith), Action: "continue", Enabled: true, Variant: ui.VariantSecondary})
	}
	buttons = append(buttons, ui.ActionBarButton{Label: "Ask an agent program", Action: "programs", Enabled: !p.busy, Variant: ui.VariantSecondary})
	p.actions.SetButtons(buttons...)
}

// OpenHistoryImportBrowser opens the list of other agents' sessions.
func (m *App) OpenHistoryImportBrowser() tea.Cmd {
	if m.overlayHost == nil {
		return nil
	}
	reader, ok := m.ws.(shellport.HistoryImport)
	if !ok {
		m.Feedback.NotifyInfo("This window cannot read the sessions of other agents.")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &historyImportBrowser{Base: ui.NewBase("history-import/body"), owner: m.ws, reader: reader, generation: m.workspaces.switchGen.Load(), ctx: ctx, busy: true, sequence: 1}
	ts := ui.NewTokenSet(m.Theme)
	p.search = ui.NewFilterField("history-import/search", ts)
	p.search.SetPlaceholder("Search titles, folders and agents, then press Enter")
	p.search.SetSubmitAction("search")
	p.search.SetPrompt(ui.SearchGlyphEnd(ts))
	p.search.SetPromptPlacement(ui.PromptEnd)
	p.search.SetFlat()
	p.list = ui.NewList("history-import/list", ts)
	p.list.SetInset(ui.WindowInset)
	p.list.SetFlushRows(true)
	p.detail = ui.NewTextArea("history-import/detail", ts, true)
	p.detail.SetReadOnly(true)
	p.detail.SetValue("Reading the sessions of other agents on this computer…")
	p.actions = ui.NewActionBar("history-import/actions", ts)
	p.actions.SetCancelAction("close")
	p.buttons()
	w, h := min(110, max(1, m.width-4)), min(32, max(1, m.height-4))
	frame := ui.NewWindowFrameWidget(m.Theme, "history-import/frame", ui.FrameDialog, "Import Agent Sessions", p, nil, false, w, h)
	frame.Host().Focus(p.search.ID())
	fw := wm.NewFloatingWindow(string(historyImportOverlay), "", frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	m.placeWindow(fw)
	m.overlayHost.Open(historyImportOverlay, fw, ui.ModalDialogPolicy(), cancel)
	return p.page(m.ws.RootPath(), "", false)
}

// page reads one page of sessions off the UI thread.
func (p *historyImportBrowser) page(root, after string, more bool) tea.Cmd {
	query := sessionimport.Query{Text: strings.TrimSpace(p.search.Value()), After: after}
	if !p.allFolders {
		query.Workspace = root
	}
	seq := p.sequence
	return func() tea.Msg {
		// Closing the browser cancels the read; a large store is read for
		// as long as it takes.
		page, err := p.reader.HistoryPage(p.ctx, query)
		return historyImportMsg{p: p, sequence: seq, action: "listed", page: page, more: more, err: err}
	}
}

// historyAccountFor returns an agent program account that runs the agent
// that wrote a source's sessions.
func historyAccountFor(all map[string]provider.Account, source string) *provider.Account {
	info, ok := sessionimport.SourceByID(source)
	if !ok {
		return nil
	}
	for _, account := range agentAccounts(all) {
		address, err := provider.ParseAgentAddress(account.Connection.ProviderURL)
		if err == nil && slices.Contains(info.Agents, address.Registry) {
			return &account
		}
	}
	return nil
}

func (m *App) handleHistoryImportMessage(raw tea.Msg) (bool, tea.Cmd) {
	msg, ok := raw.(historyImportMsg)
	if !ok {
		return false, nil
	}
	p := msg.p
	if p == nil || m.overlayHost == nil || p.ctx.Err() != nil || p.owner != m.ws || p.generation != m.workspaces.switchGen.Load() {
		return true, nil
	}
	fw := m.overlayHost.Window(historyImportOverlay)
	if fw == nil {
		return true, nil
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	if !ok || frame.Body() != p {
		return true, nil
	}
	if msg.sequence != 0 && msg.sequence != p.sequence {
		return true, nil
	}
	refresh := func() { p.buttons(); frame.Host().MarkLayout(); frame.MarkContentDirty(); m.forceFrame() }
	if msg.action == "close" {
		m.overlayHost.Close(historyImportOverlay)
		return true, nil
	}
	if msg.err != nil {
		p.busy = false
		p.detail.SetValue("Crude could not read this. The agents' files did not change.\n\nDetails: " + msg.err.Error())
		refresh()
		return true, nil
	}
	switch msg.action {
	case "listed":
		p.busy = false
		if !msg.more {
			p.entries, p.problems = nil, nil
		}
		p.entries = append(p.entries, msg.page.Entries...)
		p.problems = append(p.problems, msg.page.Problems...)
		p.next = msg.page.Next
		p.list.SetItemsStable(m.historyItems(p.entries))
		p.detail.SetValue(historyListNote(p))
		refresh()
	case "search", "scope", "more":
		if msg.action == "scope" {
			p.allFolders = !p.allFolders
		}
		after, more := "", false
		if msg.action == "more" {
			if p.next == "" {
				return true, nil
			}
			after, more = p.next, true
		}
		p.sequence++
		p.busy = true
		p.preview = nil
		p.detail.SetValue("Reading…")
		refresh()
		return true, p.page(m.ws.RootPath(), after, more)
	case "preview":
		entry := msg.entry
		if entry.Locator == "" {
			entry, _ = p.selected()
		}
		if entry.Locator == "" {
			return true, nil
		}
		p.sequence++
		seq := p.sequence
		p.busy = true
		p.preview = nil
		p.detail.SetValue("Reading the whole session…")
		refresh()
		return true, func() tea.Msg {
			preview, err := p.reader.HistoryRead(p.ctx, entry)
			return historyImportMsg{p: p, sequence: seq, action: "previewed", entry: entry, preview: preview, err: err}
		}
	case "previewed":
		p.busy = false
		preview := msg.preview
		p.preview, p.previewed = &preview, msg.entry
		p.continueWith = nil
		if preview.Record != nil && (preview.Record.Workspace == "" || samePath(preview.Record.Workspace, m.ws.RootPath())) {
			p.continueWith = historyAccountFor(m.ws.AllAccounts(), preview.Record.Source)
		}
		p.detail.SetValue(historyPreviewText(preview, m.fileLabels().Paths.Relative))
		refresh()
	case "programs":
		// Agents that Crude cannot read from their files: the agent program
		// lists and replays its sessions itself.
		m.overlayHost.Close(historyImportOverlay)
		return true, m.importAgentSessionCommand()
	case "open":
		if !p.ready() || p.preview.Imported == "" {
			return true, nil
		}
		m.overlayHost.Close(historyImportOverlay)
		return true, m.remoteSessionCommand(p.preview.Imported)
	case "import", "continue":
		if !p.ready() {
			return true, nil
		}
		request := workspace.HistoryImportRequest{Entry: p.previewed, Digest: p.preview.Digest, Again: p.preview.Imported != ""}
		name := historySourceName(p.previewed.Source)
		readOnly := true
		if msg.action == "continue" {
			if p.continueWith == nil {
				return true, nil
			}
			request.ContinueAccount = p.continueWith.ID
			readOnly = false
		}
		m.overlayHost.Close(historyImportOverlay)
		return true, m.importHistory(request, name, readOnly)
	}
	return true, nil
}

func samePath(a, b string) bool {
	return strings.TrimRight(a, `/\`) == strings.TrimRight(b, `/\`)
}

// importHistory saves the previewed session and opens it in its own tab.
func (m *App) importHistory(request workspace.HistoryImportRequest, name string, readOnly bool) tea.Cmd {
	if busy, kept := m.sessionLifecycleBusy(func() tea.Cmd { return m.importHistory(request, name, readOnly) }); busy {
		if !kept {
			m.Feedback.NotifyInfo("Wait for the session to open, then import the session again.")
		}
		return nil
	}
	reader, ok := m.ws.(shellport.HistoryImport)
	if !ok {
		return nil
	}
	m.sessions.noteSessionRequested()
	m.sessions.lifecycleSequence++
	sequence, owner := m.sessions.lifecycleSequence, m.ws
	m.sessions.lifecyclePending = true
	return func() tea.Msg {
		result := reader.ImportHistory(request)
		return remoteSessionReadyMsg{owner: owner, sequence: sequence, result: result, imported: name, readOnly: readOnly}
	}
}

func historySourceName(source string) string {
	if info, ok := sessionimport.SourceByID(source); ok {
		return info.Name
	}
	return source
}

func (m *App) historyItems(entries []sessionimport.Entry) []ui.ListItem {
	now := time.Now()
	items := make([]ui.ListItem, 0, len(entries))
	for _, entry := range entries {
		title := strings.Join(strings.Fields(entry.Title), " ")
		if title == "" {
			title = "Session without a title"
		}
		folder := entry.Workspace
		if folder == "" {
			folder = "folder not recorded"
		} else {
			folder = m.fileLabels().Paths.Relative(folder)
		}
		detail := historySourceName(entry.Source) + " · " + ui.RelativeAge(entry.Updated, now) + " · " + folder
		items = append(items, ui.ListItem{ID: entry.Source + "\x00" + entry.Locator, Label: title, Detail: detail, Payload: entry})
	}
	return items
}

func historyListNote(p *historyImportBrowser) string {
	var b strings.Builder
	switch {
	case len(p.entries) == 0 && p.allFolders:
		b.WriteString("No sessions of other agents were found on this computer.")
	case len(p.entries) == 0:
		b.WriteString("No sessions of other agents were found for this folder. Choose All folders to see the others.")
	default:
		b.WriteString("Select a session and choose Preview to read all of it. Import saves it as a new Crude session; the agent's own files do not change.")
	}
	if p.next != "" {
		b.WriteString("\n\nMore sessions are available. Choose More to show them.")
	}
	if len(p.problems) > 0 {
		b.WriteString("\n\nCrude could not read some sources:")
		for _, problem := range p.problems {
			fmt.Fprintf(&b, "\n- %s, %s: %s", historySourceName(problem.Source), problem.Path, problem.Text)
		}
	}
	return b.String()
}

// historyPreviewText shows a whole session: its source, what Crude could
// not read, and every message with its parts.
func historyPreviewText(preview workspace.HistoryPreview, relative func(string) string) string {
	record := preview.Record
	if record == nil {
		return "The session is empty."
	}
	var b strings.Builder
	title := record.Title
	if title == "" {
		title = "Session without a title"
	}
	fmt.Fprintf(&b, "%s\nFrom %s, session %s\n", title, historySourceName(record.Source), record.ID)
	if record.Workspace != "" {
		fmt.Fprintf(&b, "Folder: %s\n", relative(record.Workspace))
	}
	if !record.Created.IsZero() || !record.Updated.IsZero() {
		fmt.Fprintf(&b, "Started %s, last changed %s\n", historyTime(record.Created), historyTime(record.Updated))
	}
	attachments, bytes := 0, 0
	for _, message := range record.Messages {
		for _, part := range message.Parts {
			if len(part.Data) > 0 {
				attachments++
				bytes += len(part.Data)
			}
		}
	}
	fmt.Fprintf(&b, "%d messages, %d attachments (%s)\n", len(record.Messages), attachments, historySize(bytes))
	if len(record.Children) > 0 {
		fmt.Fprintf(&b, "%d subagent sessions are listed separately.\n", len(record.Children))
	}
	if preview.Imported != "" {
		if preview.Changed {
			b.WriteString("This session is already in Crude, and it changed since then. Import again saves the new version as another Crude session.\n")
		} else {
			b.WriteString("This session is already in Crude. Choose Open to open it, or Import again to save another copy.\n")
		}
	}
	if len(record.Incomplete) > 0 {
		b.WriteString("\nCrude could not read all of this session:\n")
		for _, note := range record.Incomplete {
			b.WriteString("- ")
			b.WriteString(note)
			b.WriteByte('\n')
		}
	}
	for _, path := range record.Files {
		b.WriteString("Source file: ")
		b.WriteString(path)
		b.WriteByte('\n')
	}
	for _, message := range record.Messages {
		role := map[sessionimport.Role]string{sessionimport.RoleUser: "User", sessionimport.RoleAssistant: "Assistant", sessionimport.RoleTool: "Tool", sessionimport.RoleSystem: "System"}[message.Role]
		if message.Meta {
			role += " (context that the agent added)"
		}
		when := "time not recorded"
		if !message.Time.IsZero() {
			when = historyTime(message.Time)
		}
		fmt.Fprintf(&b, "\n— %s · %s", role, when)
		if message.Model != "" {
			fmt.Fprintf(&b, " · %s", message.Model)
		}
		b.WriteString(" —\n")
		for _, part := range message.Parts {
			writeHistoryPart(&b, part)
		}
	}
	return b.String()
}

func writeHistoryPart(b *strings.Builder, part sessionimport.Part) {
	text := func(s string) {
		if len(s) > 64<<10 {
			end := 64 << 10
			for end > 0 && !utf8.RuneStart(s[end]) {
				end--
			}
			fmt.Fprintf(b, "%s\n[%s more are not shown here; Import saves them.]\n", s[:end], historySize(len(s)-end))
			return
		}
		b.WriteString(s)
		b.WriteByte('\n')
	}
	switch part.Kind {
	case sessionimport.PartText:
		text(part.Text)
	case sessionimport.PartThinking:
		b.WriteString("Thinking: ")
		text(part.Text)
	case sessionimport.PartImage, sessionimport.PartAudio, sessionimport.PartFile:
		name := part.Name
		if name == "" {
			name = part.URI
		}
		fmt.Fprintf(b, "[%s %s %s, %s]\n", part.Kind, name, part.MimeType, historySize(len(part.Data)))
		if part.Text != "" {
			text(part.Text)
		}
	case sessionimport.PartToolCall:
		fmt.Fprintf(b, "Tool call %s %s\n", part.ToolName, part.Name)
		if len(part.Input) > 0 {
			text(string(part.Input))
		}
	case sessionimport.PartToolResult:
		status := "Result"
		if part.Failed {
			status = "Failed"
		}
		fmt.Fprintf(b, "%s of %s (%s):\n", status, part.ToolName, historySize(len(part.Text)))
		text(part.Text)
		for _, diff := range part.Diffs {
			fmt.Fprintf(b, "Changed %s\n", diff.Path)
		}
	case sessionimport.PartPlan:
		b.WriteString("Plan:\n")
		for _, entry := range part.Plan {
			fmt.Fprintf(b, "- %s (%s)\n", entry.Step, entry.Status)
		}
	}
}

func historyTime(t time.Time) string {
	if t.IsZero() {
		return "time not recorded"
	}
	return t.Local().Format("2006-01-02 15:04")
}

func historySize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
