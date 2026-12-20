package viewmodel

import (
	"fmt"
	"maps"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
)

type slashBackendResultMsg struct {
	agentID string
	command string
	compact *conversation.CompactResultMsg
}

// executeSlashCommandWithRefs runs a slash command; commands that take a
// prompt (/plan) send it with the composer's attachments.
func (m *App) executeSlashCommandWithRefs(cmd string, referenceIDs []string) tea.Cmd {
	if m.ws.Logger() != nil {
		m.ws.Logger().Info("INPUT", "slash_command", "cmd", cmd)
	}

	cmdName, remainder := parseSlashCommand(cmd)
	if cmdName == "" {
		return nil
	}
	if len(referenceIDs) > 0 && (cmdName == "/goal" || cmdName == "/loop") {
		m.Feedback.NotifyError("Goals and loops do not accept attachments. Describe the task in text or remove the attachment.")
		return nil
	}

	var cmds []tea.Cmd
	agentID := m.AgentView.ActiveID()

	switch cmdName {
	case "/incognito":
		return m.toggleIncognito(agentID)
	case "/retry":
		return m.retryAgentRecovery(agentID)
	case "/clear":
		if m.ActiveSession == nil {
			m.Feedback.NotifyInfo("Open a session to clear it.")
			return nil
		}
		return m.previewSessionClear(m.ActiveSession.SessionID)
	case "/fork":
		return m.forkSessionCommand()
	case "/import":
		return m.importAgentSessionCommand()
	case "/cleanroom":
		return m.cleanRoomCommand()
	case "/goal":
		return m.goalCommand(agentID, remainder)
	case "/loop":
		return m.loopCommand(agentID, remainder)
	case "/plan":
		return m.planModeCommand(agentID, provider.InputWithRefs(remainder, referenceIDs))
	case "/skills":
		return m.openCapabilityPickerTab(captypes.KindSkill, remainder)
	case "/mcps":
		return m.openCapabilityPickerTab(captypes.KindMCP, remainder)
	case "/settings":
		m.ws.Logger().Info("INPUT", "slash", "command", "settings")
		m.openSessionSettings()
	case "/history":
		cmds = append(cmds, m.openPromptHistory())
	case "/memory":
		m.ws.Logger().Info("INPUT", "slash", "command", "memory")
		_, cmd := m.toggleMemoryBrowser()
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	case "/compact":
		m.ws.Logger().Info("INPUT", "slash", "command", "compact")
		if agentID == "" {
			m.Feedback.NotifyError("No active session")
			break
		}
		// The owning session decides; a shell never pre-judges busyness.
		prepared, result := m.ws.PrepareCompactForAgent(agentID)
		if prepared.Run == nil {
			m.presentCompactResult(agentID, result)
			break
		}
		return func() tea.Msg {
			result := prepared.Run()
			return slashBackendResultMsg{agentID: agentID, command: cmdName, compact: &result}
		}
	case "/debug-lsp":
		var b strings.Builder
		b.WriteString("LSP Debug:\n")
		if m.ws.LSPMgr() != nil {
			conn, status, errMsg := m.ws.LSPMgr().Status()
			fmt.Fprintf(&b, "  connected=%v  status=%d  error=%q\n", conn, status, errMsg)
			ins := m.ws.LSPMgr().ProjectInsights()
			fmt.Fprintf(&b, "  server=%s  ready=%v  files=%d  err=%d  warn=%d  hints=%d\n",
				ins.ServerName, ins.ServerReady, ins.FilesAffected, ins.Errors, ins.Warnings, ins.Hints)
		}
		if m.eventBus != nil {
			b.WriteString("  Recent events:\n")
			for _, e := range m.eventBus.RecentEvents(20) {
				fmt.Fprintf(&b, "    %s\n", e)
			}
		}
		if m.AgentView.ActiveID() != "" {
			m.appendActiveMessage(conversation.ChatMessage{Role: conversation.RoleAssistant, Content: b.String(), Time: time.Now()})
		}

	case "/fast", "/ultrafast", "/flex":
		return m.toggleSessionSpeed(strings.TrimPrefix(cmdName, "/"))
	case "/yolo":
		if agentID == "" {
			m.Feedback.NotifyError("No active session")
			break
		}
		if m.ws.YoloForAgent(agentID) {
			m.setAgentYolo(agentID, false)
		} else {
			m.openSessionYoloPanel()
			m.ws.Logger().Info("SAFETY", "yolo_prompt", "source", "slash")
		}
	case "/undo":
		m.ws.Logger().Info("INPUT", "slash", "command", cmd)
		if agentID == "" {
			m.Feedback.NotifyError("No active session")
			break
		}
		if m.ws.AgentTurnActive(agentID) {
			m.Feedback.NotifyError("Stop the active turn before undoing file operations")
			break
		}
		return m.openLatestHistoryCmd(m.ActiveSession.SessionID, agentID)
	case "/undo-n", "/undo-all":
		m.Feedback.NotifyError("Use /undo to review and undo a message change.")
	default:
		m.ws.Logger().Warn("INPUT", "slash_unknown", "cmd", cmdName)
		m.Feedback.NotifyError(fmt.Sprintf("Unknown command: %s", cmdName))
	}

	if len(cmds) > 0 {
		return tea.Batch(cmds...)
	}
	return nil
}

func parseSlashCommand(command string) (string, string) {
	command = strings.TrimLeft(command, " \t\r\n")
	if command == "" {
		return "", ""
	}
	index := strings.IndexAny(command, " \t\r\n")
	if index < 0 {
		return strings.ToLower(command), ""
	}
	return strings.ToLower(command[:index]), strings.TrimLeft(command[index:], " \t\r\n")
}

func (m *App) handleSlashBackendResult(msg slashBackendResultMsg) {
	if msg.compact != nil {
		m.presentCompactResult(msg.agentID, *msg.compact)
	}
}

// presentCompactResult shows the session's own words for a /compact outcome.
// The boundary row in the chat and the activity strip carry progress and the
// final result, so a completed compaction adds no notice. A notice answers
// only what the transcript does not show, such as a request that waits for
// the current step.
func (m *App) presentCompactResult(agentID string, result conversation.CompactResultMsg) {
	switch {
	case result.Cancelled:
		m.ws.Logger().Info("COMPACT", "slash_cancelled", "operation_id", result.OperationID)
	case result.Error != "":
		m.ws.Logger().Error("COMPACT", "slash_failed", "error", result.Error)
		m.Feedback.NotifyError(result.Error)
	case result.Desc != "":
		m.ws.Logger().Info("COMPACT", "slash_answer", "operation_id", result.OperationID, "answer", result.Desc)
		m.Feedback.NotifyAgentTransient(agentID, result.Desc, statuscenter.SeverityInfo)
	default:
		m.ws.Logger().Info("COMPACT", "slash_ok", "operation_id", result.OperationID, "before", result.Before, "after", result.After)
	}
}

// toggleSessionSpeed switches this session's main agent between one
// processing tier (/fast, /ultrafast, /flex) and its inherited role/account
// setting. Choosing another tier's command replaces the override. It is a
// session override like any other: persisted, applied at the next request,
// and ignored by connections whose protocol has no such tier.
func (m *App) toggleSessionSpeed(tier string) tea.Cmd {
	owner, runtime := m.ActiveSession, m.ws
	if owner == nil || runtime == nil || owner.Settings == nil {
		m.Feedback.NotifyError("No session is selected")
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
	enable := current.ServiceTier != tier
	current.ServiceTier = ""
	if enable {
		current.ServiceTier = tier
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
	nerd := panelchrome.NerdFont(m.Theme)
	return func() tea.Msg {
		result := operation.Run()
		label := speedToggleNotice(tier, enable, result.Snapshot.Effective.Speed, nerd)
		return selectedSessionSettingsResult{workspace: runtime, generation: generation, owner: owner, result: result, label: label}
	}
}

// speedToggleNotice confirms a speed command from the saved projection, not
// from the request: an inherited tier can remain in effect after the
// override is cleared, and a connection can be unable to send the tier.
func speedToggleNotice(tier string, enabled bool, saved setting.Speed, nerd bool) string {
	name := ui.SpeedLabel(tier)
	indicator, _ := speedIndicator(saved, nerd)
	switch {
	case saved.State != setting.SpeedSupported:
		return indicator
	case enabled && tier == "flex":
		return "Flex on · next request (slower, cheaper)"
	case enabled:
		requested, _ := speedIndicator(setting.Speed{Tier: tier}, nerd)
		return requested + " on · next request (premium)"
	case saved.Tier == tier:
		return indicator + " still on · inherited speed"
	case saved.Tier != "":
		return name + " off · inherited " + indicator
	}
	return name + " off · inherited speed"
}
