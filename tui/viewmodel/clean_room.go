package viewmodel

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// cleanRoomOverlay is the confirmation dialog of /cleanroom.
const cleanRoomOverlay ui.OverlayID = "clean-room"

// cleanRoomTimeout limits one clean room request from the shell. A review
// reads the changes out of the virtual machine; it can take some time.
const cleanRoomTimeout = 2 * time.Minute

// cleanRoomModelSeparator joins an account and a model in the model of a
// clean room account: accountID::model, as Crude in the clean room reads it.
const cleanRoomModelSeparator = "::"

// cleanRoomNetworks are the network settings that /cleanroom offers, in
// order: the safe setting first.
var cleanRoomNetworks = []struct{ policy, label string }{
	{provider.CleanRoomNetworkOff, "No network"},
	{provider.CleanRoomNetworkRegistries, "Package registries only"},
	{provider.CleanRoomNetworkOpen, "Full network"},
}

// cleanRoomNetworkName is the user's name of a network setting.
func cleanRoomNetworkName(policy string) string {
	for _, network := range cleanRoomNetworks {
		if network.policy == policy {
			return strings.ToLower(network.label[:1]) + network.label[1:]
		}
	}
	return "no network"
}

// cleanRoomAccount returns the clean room address of a saved account.
func cleanRoomAccount(accounts map[string]provider.Account, id string) (provider.CleanRoomAddress, bool) {
	account, ok := accounts[id]
	if !ok {
		return provider.CleanRoomAddress{}, false
	}
	return provider.CleanRoomOf(account.Connection)
}

// cleanRoomOfAgent returns the clean room of a main agent. Crude reads it
// from the session's saved account on the host. Nothing that the agent in
// the clean room sends can change it, so the badge cannot be forged.
func (m *App) cleanRoomOfAgent(agentID string) (provider.CleanRoomAddress, bool) {
	if agentID == "" || m.ws == nil || m.ws.AgentMgr() == nil {
		return provider.CleanRoomAddress{}, false
	}
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil || node.Parent != nil {
		return provider.CleanRoomAddress{}, false
	}
	owner := m.ws.SessionForAgent(agentID)
	if owner == nil || owner.Settings == nil {
		return provider.CleanRoomAddress{}, false
	}
	return cleanRoomAccount(m.ws.AllAccounts(), owner.Settings.Effective.AccountID)
}

// cleanRoomBadge is the footer segment of an agent in a clean room.
func cleanRoomBadge(address provider.CleanRoomAddress, nerd bool) string {
	text := "Clean room · " + cleanRoomNetworkName(address.NetworkPolicy())
	if nerd {
		return ui.CleanRoomIcon.Nerd + " " + text
	}
	return text
}

// cleanRoomStatusMsg carries the folder's clean room state to /cleanroom.
type cleanRoomStatusMsg struct {
	owner      shellport.Workspace
	generation uint64
	session    *workspace.Session
	status     coreprotocol.CleanRoomStatusResult
	err        error
}

// cleanRoomCommand starts /cleanroom. It reads the clean room's state off
// the UI thread, then offers the actions that fit the session.
func (m *App) cleanRoomCommand() tea.Cmd {
	owner := m.ActiveSession
	if owner == nil || owner.Settings == nil {
		m.Feedback.NotifyInfo("Open a session to use a clean room.")
		return nil
	}
	service, ok := m.ws.(shellport.CleanRoom)
	if !ok {
		m.Feedback.NotifyInfo("Connect to the core to use a clean room.")
		return nil
	}
	runtime, generation := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), cleanRoomTimeout)
		defer cancel()
		status, err := service.CleanRoomStatus(ctx)
		return cleanRoomStatusMsg{owner: runtime, generation: generation, session: owner, status: status, err: err}
	}
}

// current reports whether a clean room result belongs to this window state.
func (m *App) cleanRoomCurrent(owner shellport.Workspace, generation uint64) bool {
	return owner == m.ws && generation == m.workspaces.switchGen.Load()
}

// applyCleanRoomStatus offers the actions of /cleanroom.
func (m *App) applyCleanRoomStatus(msg cleanRoomStatusMsg) tea.Cmd {
	if !m.cleanRoomCurrent(msg.owner, msg.generation) || msg.session != m.ActiveSession || msg.session.Settings == nil {
		return nil
	}
	if msg.err != nil {
		m.showOperationError("Could not read the clean room", msg.err)
		return nil
	}
	accounts := m.ws.AllAccounts()
	effective := msg.session.Settings.Effective
	if room, ok := cleanRoomAccount(accounts, effective.AccountID); ok {
		return m.openCleanRoomActions(msg, room)
	}
	if msg.status.Unavailable != "" {
		m.Feedback.NotifyErrorDetail("This computer cannot run a clean room", msg.status.Unavailable)
		return nil
	}
	inner, ok := accounts[effective.AccountID]
	switch {
	case effective.AccountID == "" || !ok:
		m.Feedback.NotifyInfo("Select an account for this session in /settings, then run /cleanroom.")
		return nil
	case strings.EqualFold(inner.Connection.APIStandard, provider.AgentProtocolID):
		m.Feedback.NotifyInfo("A clean room runs Crude's own agent. Select a model account for this session in /settings, then run /cleanroom.")
		return nil
	}
	return m.openCleanRoomEntry(msg, inner)
}

// openCleanRoomEntry asks which network the clean room gets.
func (m *App) openCleanRoomEntry(msg cleanRoomStatusMsg, inner provider.Account) tea.Cmd {
	existing := ""
	if msg.status.State != "" && msg.status.State != "missing" {
		existing = msg.status.Network
		if existing == "" {
			existing = provider.CleanRoomNetworkOff
		}
	}
	model := newCommandPaletteModel(m.Theme, func(policy string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		if !m.cleanRoomCurrent(msg.owner, msg.generation) || msg.session != m.ActiveSession {
			return nil
		}
		if existing != "" && policy != existing {
			return m.confirmCleanRoomRebuild(msg, inner, existing, policy)
		}
		return m.enterCleanRoom(msg, inner, policy)
	}, m.actionRegistry)
	model.items = nil
	model.searchPlaceholder = "search network settings"
	for _, network := range cleanRoomNetworks {
		entry := cmdEntry{ID: network.policy, Label: network.label}
		if network.policy == existing {
			entry.Shortcut = "current clean room"
		}
		model.items = append(model.items, entry)
	}
	model.applyFilter()
	_, cmd := m.openCommandPicker(model, "Run this session in a clean room")
	return cmd
}

// confirmCleanRoomRebuild asks before Crude deletes a clean room to make one
// with another network setting: the old one's changes go with it.
func (m *App) confirmCleanRoomRebuild(msg cleanRoomStatusMsg, inner provider.Account, existing, policy string) tea.Cmd {
	detail := fmt.Sprintf("This folder's clean room has %s. Crude cannot change the network of a clean room. "+
		"To use %s, Crude deletes the clean room and makes a new copy of the folder. "+
		"Changes in the clean room that you did not bring back are lost.", cleanRoomNetworkName(existing), cleanRoomNetworkName(policy))
	buttons := []ui.ConfirmButtonSpec{{Label: "Cancel", ActionID: ui.ConfirmActionNo}, {Label: "Use the current clean room", ActionID: ui.ConfirmActionCompare}, {Label: "Delete and make new", ActionID: ui.ConfirmActionDiscard}}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Change the clean room's network", Question: "Delete the clean room?", Detail: detail, Width: min(72, max(24, m.width-4)), Severity: ui.ConfirmPromptDanger, Buttons: buttons})
	m.openOneShotConfirm(cleanRoomOverlay, frame, func(index int) tea.Cmd {
		if !m.cleanRoomCurrent(msg.owner, msg.generation) || msg.session != m.ActiveSession {
			return nil
		}
		switch index {
		case 1:
			return m.enterCleanRoom(msg, inner, existing)
		case 2:
			return m.discardCleanRoom(msg, func() tea.Cmd { return m.enterCleanRoom(msg, inner, policy) })
		}
		return nil
	})
	return nil
}

// cleanRoomEnteredMsg reports the clean room account of an entry.
type cleanRoomEnteredMsg struct {
	owner      shellport.Workspace
	generation uint64
	session    *workspace.Session
	account    string
	model      string
	err        error
}

// enterCleanRoom moves the session's main agent into the clean room: Crude
// finds or saves the clean room account for the session's account, then
// selects it for this session. The conversation continues there.
func (m *App) enterCleanRoom(msg cleanRoomStatusMsg, inner provider.Account, policy string) tea.Cmd {
	model := msg.session.Settings.Effective.Model
	if model != "" {
		model = inner.ID + cleanRoomModelSeparator + model
	}
	for id, account := range m.ws.AllAccounts() {
		room, ok := provider.CleanRoomOf(account.Connection)
		if ok && len(room.Accounts) == 1 && room.Accounts[0] == inner.ID && room.NetworkPolicy() == policy && len(room.Allow) == 0 {
			return m.selectCleanRoomAccount(cleanRoomEnteredMsg{owner: msg.owner, generation: msg.generation, session: msg.session, account: id, model: model})
		}
	}
	id, err := provider.NewAccountID()
	if err != nil {
		m.Feedback.NotifyFailure("Could not make the clean room account", err)
		return nil
	}
	account := cleanRoomAccountFor(id, inner, policy)
	owner := m.ws
	m.Feedback.NotifyInfo("Preparing the clean room…")
	return func() tea.Msg {
		err := owner.SaveAccountChange(setting.AccountChange{ID: id, ProviderID: account.ProviderID, After: &account})
		return cleanRoomEnteredMsg{owner: msg.owner, generation: msg.generation, session: msg.session, account: id, model: model, err: err}
	}
}

// cleanRoomAccountFor is the saved account that runs Crude in a clean room
// with the models of one host account.
func cleanRoomAccountFor(id string, inner provider.Account, policy string) provider.Account {
	connection := provider.CloneTemplate(provider.DefaultTemplates()[provider.CustomAgentTemplateID])
	connection.Name = "Clean room"
	connection.HelpText = "Runs Crude in a virtual machine with a copy of the folder."
	connection.ProviderURL = provider.CleanRoomAccountAddress(inner.ID, policy)
	connection.APIStandard = provider.AgentProtocolID
	connection.AuthType = provider.AuthNone
	return provider.Account{
		ID:         id,
		ProviderID: provider.CustomAgentTemplateID,
		Label:      "Clean room · " + agentAccountName(inner) + " · " + cleanRoomNetworkName(policy),
		Connection: connection,
	}
}

// selectCleanRoomAccount selects the clean room account for the session's
// main agent, as a session override.
func (m *App) selectCleanRoomAccount(msg cleanRoomEnteredMsg) tea.Cmd {
	if !m.cleanRoomCurrent(msg.owner, msg.generation) {
		return nil
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not make the clean room account", msg.err)
		return nil
	}
	label := "This session now runs in a clean room. Changes stay there until you bring them back with /cleanroom."
	return m.saveMainAgentAccount(msg.session, msg.account, msg.model, label)
}

// saveMainAgentAccount selects an account and model for the session's main
// agent, like the account choice in /settings.
func (m *App) saveMainAgentAccount(owner *workspace.Session, accountID, model, label string) tea.Cmd {
	runtime := m.ws
	if owner == nil || runtime == nil || owner.Settings == nil || runtime.SessionsByID()[owner.SessionID] != owner {
		return nil
	}
	settings := owner.Settings.Effective
	before := setting.SessionPreferencesOf(settings)
	before.Overrides = owner.Settings.Overrides
	overrides := make(map[string]setting.Category, len(owner.Settings.Overrides)+1)
	maps.Copy(overrides, owner.Settings.Overrides)
	key := "default"
	if settings.SessionMainAgent != "" {
		key = "root/" + settings.SessionMainAgent
	}
	current := overrides[key]
	current.AccountID, current.Model, current.Inherit = accountID, model, ""
	if account, ok := runtime.AllAccounts()[accountID]; ok {
		current.Provider = account.ProviderID
	}
	overrides[key] = current
	settings.SessionOverrides = overrides
	settings.SessionEdits = setting.Edits(before, setting.SessionPreferencesOf(settings))
	operation, err := runtime.PrepareSessionSettingsSave(owner.SessionID, settings)
	if err != nil {
		m.Feedback.NotifyFailure("Could not save the session settings", err)
		return nil
	}
	generation := m.workspaces.switchGen.Load()
	return func() tea.Msg {
		result := operation.Run()
		return selectedSessionSettingsResult{workspace: runtime, generation: generation, owner: owner, result: result, label: label}
	}
}

// openCleanRoomActions offers the actions of a session in a clean room.
func (m *App) openCleanRoomActions(msg cleanRoomStatusMsg, room provider.CleanRoomAddress) tea.Cmd {
	model := newCommandPaletteModel(m.Theme, func(id string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		if !m.cleanRoomCurrent(msg.owner, msg.generation) || msg.session != m.ActiveSession {
			return nil
		}
		switch id {
		case "review":
			return m.reviewCleanRoom(msg)
		case "leave":
			return m.leaveCleanRoom(msg, room)
		case "discard":
			return m.confirmCleanRoomDiscard(msg, room)
		case "about":
			m.openSessionInfo("Clean room", cleanRoomAbout(msg.status, room, m.ws.AllAccounts()))
		}
		return nil
	}, m.actionRegistry)
	model.items = []cmdEntry{
		{ID: "review", Label: "Review changes and bring them back"},
		{ID: "leave", Label: "Leave the clean room", Shortcut: "keep its changes"},
		{ID: "discard", Label: "Delete the clean room"},
		{ID: "about", Label: "About this clean room"},
	}
	model.searchPlaceholder = "search clean room actions"
	model.applyFilter()
	_, cmd := m.openCommandPicker(model, "Clean room")
	return cmd
}

// cleanRoomAbout describes the session's clean room in the reader.
func cleanRoomAbout(status coreprotocol.CleanRoomStatusResult, room provider.CleanRoomAddress, accounts map[string]provider.Account) string {
	var b strings.Builder
	b.WriteString("This session runs Crude in a virtual machine with a copy of this folder.\n\n")
	b.WriteString("The agent in the clean room cannot read or change your files, your other folders or your keys. ")
	b.WriteString("It uses your accounts only through Crude, which adds the credentials on this computer.\n\n")
	fmt.Fprintf(&b, "Network: %s\n", cleanRoomNetworkName(room.NetworkPolicy()))
	if len(room.Allow) > 0 {
		fmt.Fprintf(&b, "Also allowed: %s\n", strings.Join(room.Allow, ", "))
	}
	names := make([]string, 0, len(room.Accounts))
	for _, id := range room.Accounts {
		if account, ok := accounts[id]; ok {
			names = append(names, agentAccountName(account))
		} else {
			names = append(names, "an account that is not available")
		}
	}
	fmt.Fprintf(&b, "Accounts: %s\n", strings.Join(names, ", "))
	switch status.State {
	case "running":
		b.WriteString("State: running\n")
	case "stopped":
		b.WriteString("State: stopped. It starts again with the next message.\n")
	default:
		b.WriteString("State: not made yet. Crude makes it with the next message.\n")
	}
	if status.AuditPath != "" {
		fmt.Fprintf(&b, "\nCrude records every request between the clean room and this computer in %s\n", status.AuditPath)
	}
	b.WriteString("\nUse /cleanroom to review the changes and bring them back to this folder.")
	return b.String()
}

// leaveCleanRoom moves the session's main agent back to the account that the
// clean room used. The clean room and its changes stay.
func (m *App) leaveCleanRoom(msg cleanRoomStatusMsg, room provider.CleanRoomAddress) tea.Cmd {
	if len(room.Accounts) == 0 {
		m.Feedback.NotifyError("The clean room names no account. Select an account in /settings.")
		return nil
	}
	inner := room.Accounts[0]
	if _, ok := m.ws.AllAccounts()[inner]; !ok {
		m.Feedback.NotifyError("The clean room's account is not available. Select an account in /settings.")
		return nil
	}
	model := msg.session.Settings.Effective.Model
	if account, rest, ok := strings.Cut(model, cleanRoomModelSeparator); ok && account == inner {
		model = rest
	} else {
		model = ""
	}
	return m.saveMainAgentAccount(msg.session, inner, model, "This session runs on this computer again. The clean room keeps its changes.")
}

// confirmCleanRoomDiscard asks before Crude deletes the clean room.
func (m *App) confirmCleanRoomDiscard(msg cleanRoomStatusMsg, room provider.CleanRoomAddress) tea.Cmd {
	detail := "Crude stops the clean room's agents and deletes its virtual machine. " +
		"Changes that you did not bring back are lost. Your folder does not change. " +
		"The session continues in a new clean room with a new copy of the folder."
	buttons := []ui.ConfirmButtonSpec{{Label: "Cancel", ActionID: ui.ConfirmActionNo}, {Label: "Delete clean room", ActionID: ui.ConfirmActionDiscard}}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Delete the clean room", Question: "Delete the clean room and its changes?", Detail: detail, Width: min(72, max(24, m.width-4)), Severity: ui.ConfirmPromptDanger, Buttons: buttons})
	m.openOneShotConfirm(cleanRoomOverlay, frame, func(index int) tea.Cmd {
		if index != 1 {
			return nil
		}
		return m.discardCleanRoom(msg, nil)
	})
	return nil
}

// cleanRoomDiscardedMsg reports a deleted clean room.
type cleanRoomDiscardedMsg struct {
	owner      shellport.Workspace
	generation uint64
	err        error
	next       func() tea.Cmd
}

// discardCleanRoom deletes the folder's clean room off the UI thread, then
// runs next when it is set.
func (m *App) discardCleanRoom(msg cleanRoomStatusMsg, next func() tea.Cmd) tea.Cmd {
	service, ok := m.ws.(shellport.CleanRoom)
	if !ok {
		return nil
	}
	m.Feedback.NotifyInfo("Deleting the clean room…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), cleanRoomTimeout)
		defer cancel()
		err := service.DiscardCleanRoom(ctx)
		return cleanRoomDiscardedMsg{owner: msg.owner, generation: msg.generation, err: err, next: next}
	}
}

func (m *App) applyCleanRoomDiscarded(msg cleanRoomDiscardedMsg) tea.Cmd {
	if !m.cleanRoomCurrent(msg.owner, msg.generation) {
		return nil
	}
	if msg.err != nil {
		m.showOperationError("Could not delete the clean room", msg.err)
		return nil
	}
	if msg.next != nil {
		return msg.next()
	}
	m.Feedback.NotifyInfo("Clean room deleted. The next message starts a new one.")
	return nil
}

// cleanRoomReviewMsg carries a review of the clean room's changes.
type cleanRoomReviewMsg struct {
	owner      shellport.Workspace
	generation uint64
	review     coreprotocol.CleanRoomReviewResult
	err        error
}

// reviewCleanRoom asks the clean room for its changes off the UI thread.
func (m *App) reviewCleanRoom(msg cleanRoomStatusMsg) tea.Cmd {
	service, ok := m.ws.(shellport.CleanRoom)
	if !ok {
		return nil
	}
	m.Feedback.NotifyInfo("Reading the clean room's changes…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), cleanRoomTimeout)
		defer cancel()
		review, err := service.ReviewCleanRoomChanges(ctx)
		return cleanRoomReviewMsg{owner: msg.owner, generation: msg.generation, review: review, err: err}
	}
}

// cleanRoomReviewCounts counts the changes of a review that can come back,
// that need a second look and that cannot come back.
func cleanRoomReviewCounts(review coreprotocol.CleanRoomReviewResult) (ready, sensitive, blocked int) {
	for _, change := range review.Changes {
		switch {
		case change.Conflict != "":
			blocked++
		case change.Sensitive != "":
			sensitive++
		default:
			ready++
		}
	}
	return ready, sensitive, blocked
}

// countOf writes a count with its noun: 1 change, 2 changes.
func countOf(n int, noun string) string {
	return fmt.Sprintf("%d %s", n, plural(n, noun))
}

// applyCleanRoomReview shows a review and asks which changes come back.
func (m *App) applyCleanRoomReview(msg cleanRoomReviewMsg) tea.Cmd {
	if !m.cleanRoomCurrent(msg.owner, msg.generation) {
		return nil
	}
	if msg.err != nil {
		m.showOperationError("Could not read the clean room's changes", msg.err)
		return nil
	}
	review := msg.review
	if len(review.Changes) == 0 {
		text := "The clean room has no changes to bring back."
		if len(review.Skipped) > 0 {
			text = fmt.Sprintf("The clean room has no changes that Crude can bring back. Crude left out %s.", countOf(len(review.Skipped), "path"))
		}
		m.Feedback.NotifyInfo(text)
		return nil
	}
	ready, sensitive, blocked := cleanRoomReviewCounts(review)
	detail := cleanRoomReviewSummary(review, 12)
	buttons := []ui.ConfirmButtonSpec{{Label: "Cancel", ActionID: ui.ConfirmActionNo}, {Label: "Show changes", ActionID: ui.ConfirmActionCompare}}
	question := "Bring back " + countOf(ready, "change") + "?"
	if ready > 0 {
		buttons = append(buttons, ui.ConfirmButtonSpec{Label: "Bring back " + countOf(ready, "change"), ActionID: ui.ConfirmActionYes})
	}
	if sensitive > 0 {
		buttons = append(buttons, ui.ConfirmButtonSpec{Label: "Bring back all " + countOf(ready+sensitive, "change"), ActionID: ui.ConfirmActionAuto})
		question = "Bring back the changes? Some need a second look."
	}
	if ready == 0 && sensitive == 0 {
		question = "No change can come back now."
	}
	if blocked > 0 {
		detail += fmt.Sprintf("\nCrude cannot bring back %s: the files changed in your folder too.", countOf(blocked, "change"))
	}
	detail += "\nCrude keeps a restore point of your files before it brings changes back."
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Clean room changes", Question: question, Detail: detail, Width: min(80, max(24, m.width-4)), Severity: ui.ConfirmPromptQuestion, Buttons: buttons})
	owner, generation := msg.owner, msg.generation
	m.openOneShotConfirm(cleanRoomOverlay, frame, func(index int) tea.Cmd {
		if !m.cleanRoomCurrent(owner, generation) || index <= 0 || index >= len(buttons) {
			return nil
		}
		switch buttons[index].ActionID {
		case ui.ConfirmActionCompare:
			m.openSessionInfo("Clean room changes", cleanRoomReviewText(review))
			return nil
		case ui.ConfirmActionYes:
			return m.bringBackCleanRoom(owner, generation, review.ID, false)
		case ui.ConfirmActionAuto:
			return m.bringBackCleanRoom(owner, generation, review.ID, true)
		}
		return nil
	})
	return nil
}

// cleanRoomChangeLine is one change in a review list.
func cleanRoomChangeLine(change coreprotocol.CleanRoomChangeView) string {
	mark := map[string]string{"add": "new", "modify": "changed", "delete": "removed"}[change.Kind]
	if mark == "" {
		mark = change.Kind
	}
	line := mark + "  " + change.Path
	switch {
	case change.Binary:
		line += "  (binary)"
	case change.Added > 0 || change.Removed > 0:
		line += fmt.Sprintf("  +%d -%d", change.Added, change.Removed)
	}
	switch {
	case change.Conflict != "":
		line += "  cannot come back: " + change.Conflict
	case change.Sensitive != "":
		line += "  needs a second look: " + change.Sensitive
	}
	return line
}

// cleanRoomReviewSummary lists the first changes of a review for the
// confirmation dialog.
func cleanRoomReviewSummary(review coreprotocol.CleanRoomReviewResult, limit int) string {
	changes := slices.Clone(review.Changes)
	// Changes that need attention come first, so a short list shows them.
	slices.SortStableFunc(changes, func(a, b coreprotocol.CleanRoomChangeView) int {
		rank := func(c coreprotocol.CleanRoomChangeView) int {
			switch {
			case c.Conflict != "":
				return 0
			case c.Sensitive != "":
				return 1
			}
			return 2
		}
		return rank(a) - rank(b)
	})
	var lines []string
	for i, change := range changes {
		if i == limit {
			lines = append(lines, fmt.Sprintf("and %d more. Select Show changes to see all.", len(changes)-limit))
			break
		}
		lines = append(lines, cleanRoomChangeLine(change))
	}
	return strings.Join(lines, "\n")
}

// cleanRoomReviewText is the full review, with diffs, for the reader.
func cleanRoomReviewText(review coreprotocol.CleanRoomReviewResult) string {
	var b strings.Builder
	for _, change := range review.Changes {
		b.WriteString(cleanRoomChangeLine(change))
		b.WriteString("\n")
	}
	if len(review.Skipped) > 0 {
		b.WriteString("\nCrude left out these paths:\n")
		for _, skipped := range review.Skipped {
			fmt.Fprintf(&b, "%s  %s\n", skipped.Path, skipped.Reason)
		}
	}
	for _, change := range review.Changes {
		switch {
		case change.Diff != "":
			b.WriteString("\n")
			b.WriteString(change.Diff)
			if !strings.HasSuffix(change.Diff, "\n") {
				b.WriteString("\n")
			}
		case change.DiffOmitted:
			fmt.Fprintf(&b, "\n%s: the change is too long to show here.\n", change.Path)
		}
	}
	b.WriteString("\nTo bring the changes back, run /cleanroom again and select Review changes and bring them back.")
	return b.String()
}

// cleanRoomAppliedMsg reports changes that came back.
type cleanRoomAppliedMsg struct {
	owner      shellport.Workspace
	generation uint64
	result     coreprotocol.CleanRoomApplyResult
	err        error
}

// bringBackCleanRoom applies a review's changes off the UI thread.
func (m *App) bringBackCleanRoom(owner shellport.Workspace, generation uint64, reviewID string, sensitive bool) tea.Cmd {
	service, ok := owner.(shellport.CleanRoom)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), cleanRoomTimeout)
		defer cancel()
		result, err := service.ApplyCleanRoomChanges(ctx, reviewID, sensitive)
		return cleanRoomAppliedMsg{owner: owner, generation: generation, result: result, err: err}
	}
}

func (m *App) applyCleanRoomApplied(msg cleanRoomAppliedMsg) tea.Cmd {
	if !m.cleanRoomCurrent(msg.owner, msg.generation) {
		return nil
	}
	if msg.err != nil {
		m.showOperationError("Could not bring back the clean room's changes", msg.err)
		return nil
	}
	result := msg.result
	text := "Brought back " + countOf(result.Written+result.Removed, "change") + " from the clean room."
	if len(result.LeftOut) > 0 {
		text += " Crude left out " + countOf(len(result.LeftOut), "change") + " to files that need a second look."
	}
	if result.Backup != "" {
		text += " The earlier files are in " + result.Backup + "."
	} else if result.Snapshot != "" {
		text += " Undo it in Local History."
	}
	m.Feedback.NotifyInfo(text)
	return nil
}

// cleanRoomFooter returns the footer badge of an agent in a clean room.
func (m *App) cleanRoomFooter(agentID string) string {
	room, ok := m.cleanRoomOfAgent(agentID)
	if !ok {
		return ""
	}
	return cleanRoomBadge(room, panelchrome.NerdFont(m.Theme))
}
