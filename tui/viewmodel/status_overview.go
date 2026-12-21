package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"crude/workspace/docsave"
	"crude/workspace/gitrepo"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/panelchrome"
	"crude/tui/screens/pdfview"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

// Status detail lives in the workspace dock; the old modal overview was
// intentionally removed so there is one retained projection and one focus path.

// statusHeaderNavSegments are Go Back / Go Forward, like an IDE title bar.
// Settings exposes only available actions. Other tabs keep their fixed pair.
func (m *App) statusHeaderNavSegments() []shellheader.Segment {
	if m.settingsWindowActive() {
		return nil // the window owns its Back button
	}
	settings := m.activeSettingsPage() != nil
	nav := make([]shellheader.Segment, 0, 2)
	for _, action := range []shellheader.Segment{{Text: "←", Action: "nav.back"}, {Text: "→", Action: "nav.forward"}} {
		if m.canNavigate(action.Action == "nav.back") {
			action.Role = ui.ColorFg
		} else if settings {
			continue
		} else {
			action.Role = ui.ColorMuted
		}
		nav = append(nav, action)
	}
	return nav
}

func (m *App) statusHeaderLeftSegments() []shellheader.Segment {
	segments := []shellheader.Segment{shellheader.Wordmark(shellheader.ConnectionReady, panelchrome.NerdFont(m.Theme))}
	if m.Win != nil {
		if label := m.mainPaneSummary(); label != "" {
			segments = append(segments, shellheader.Segment{Text: label, Role: ui.ColorMuted, Action: "panes", Priority: 1})
		}
	}
	if workspacePath := shortWorkspacePath(m.ws.RootPath()); workspacePath != "" {
		segments = append(segments, shellheader.Segment{Text: workspacePath, Role: ui.ColorMuted, Action: "workspace-path", Priority: 1})
	}
	if m.git.panel != nil {
		snapshot := m.git.panel.Snapshot()
		if branch := snapshot.Branch; branch != "" {
			// A repository inside the workspace is named before its branch, so
			// the branch is not read as the workspace folder's. A short header
			// keeps the branch alone. The popup switches both.
			text := gitdiff.BranchIcon(panelchrome.NerdFont(m.Theme)) + " " + branch
			full := text
			if root := snapshot.RepositoryRoot; root != "" {
				if rel, err := filepath.Rel(root, m.ws.RootPath()); err != nil || !filepath.IsLocal(rel) {
					full = filepath.Base(root) + "  " + text
				}
			}
			segments = append(segments, shellheader.Segment{Text: full, Short: text, Role: ui.ColorMuted, Action: "git-branch", Priority: 2})
			if changes := headerGitChanges(ui.EditIcon.ForFont(panelchrome.NerdFont(m.Theme)), snapshot); changes != "" {
				segments = append(segments, shellheader.Segment{Text: changes, Role: ui.ColorMuted, Action: "git-changes", Priority: 2})
			}
		}
	}
	return segments
}

// headerGitChanges renders the working-tree counts that used to share the
// branch segment: changed files plus ahead/behind tracking. It is its own
// header segment so clicking the counts opens Git while clicking the branch
// keeps the branch picker. Like the Git panel, only non-zero counts paint.
func headerGitChanges(changesIcon string, snapshot gitrepo.Snapshot) string {
	var parts []string
	if count := len(snapshot.Changes); count > 0 {
		// Ghostty scales the Nerd Font pencil down if a digit occupies the next cell.
		parts = append(parts, fmt.Sprintf("%s %d", changesIcon, count))
	}
	if snapshot.Ahead > 0 {
		parts = append(parts, fmt.Sprintf("↑%d", snapshot.Ahead))
	}
	if snapshot.Behind > 0 {
		parts = append(parts, fmt.Sprintf("↓%d", snapshot.Behind))
	}
	return strings.Join(parts, " ")
}

// shortWorkspacePath renders the active workspace root for the header identity
// group. The home directory collapses to "~" so the workspace stays readable
// next to the app name and the branch. Unresolved roots and the filesystem
// root carry no identity and return "".
func shortWorkspacePath(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	cleaned := filepath.Clean(root)
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return ""
	}
	if !filepath.IsAbs(cleaned) {
		return cleaned
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return cleaned
	}
	home = filepath.Clean(home)
	if cleaned == home {
		return "~"
	}
	relative, err := filepath.Rel(home, cleaned)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return cleaned
	}
	return "~" + string(filepath.Separator) + relative
}

// configureFooterScreen fits the shared guidance on the left and panel
// controls on the right.
func (m *App) configureFooterScreen() {
	if m.footerScreen == nil {
		return
	}
	left, right := m.footerHelpSegments(), m.footerStatusSegments()
	var dock []shellfooter.Segment
	if m.compactShell() {
		left = slices.DeleteFunc(left, func(s shellfooter.Segment) bool { return s.Priority >= 3 && s.Action == "" })
		dock, right = m.compactFooter(right)
	}
	progress := false
	if label := m.treeDeleteProgress(); label != "" {
		left = []shellfooter.Segment{{Text: label, Role: ui.ColorAccent}}
		progress = true
	}
	if status := m.workspaces.remoteSwitchStatus(); status != "" {
		left = []shellfooter.Segment{{Text: status, Role: ui.ColorWarning}}
		// Switching temporarily owns input. Do not spend the whole constrained
		// footer on inactive dock controls while hiding its cancel instruction.
		right = nil
	}
	if progress || m.workspaces.remoteSwitchStatus() != "" {
		dock = nil // the status needs the strip
	}
	if m.footerScreen.SetProjection(shellfooter.Projection{Left: left, Right: right, Dock: dock, Progress: progress, Phone: m.phoneChrome(),
		ReserveGuidance: m.panelShown(termdock.PanelProblems)}) || progress {
		m.rootHost.MarkComponentPaint(m.footerScreen.ID())
	}
}

// settingsInputPage is the Settings page that can receive form keys now.
func (m *App) settingsInputPage() *settingsui.WorkspaceSettingsSurface {
	if m.focusedPopup() != nil {
		return nil
	}
	if m.termDockOwnsKeys() {
		return m.activeSettingsDeck()
	}
	if m.focusTarget() == FocusInput && !m.sessionDeckCapturesInput() {
		return m.activeSettingsPage()
	}
	return nil
}

func (m *App) settingsFooterHint() shellfooter.Segment {
	page := m.settingsInputPage()
	if page == nil {
		return shellfooter.Segment{}
	}
	host := m.hostFor(page.ID())
	if host == nil {
		return shellfooter.Segment{}
	}
	detail := page.FieldHint(host.Focused())
	if detail == "" {
		return shellfooter.Segment{}
	}
	text := strings.Join(strings.Fields(detail), " ")
	if m.sessions.settings.UI.ContextHelp != "expanded" {
		if sentence, _, ok := strings.Cut(text, ". "); ok {
			text = sentence + "."
		}
	}
	return shellfooter.Segment{Text: text, Compact: "F1 Help", Detail: detail,
		Role: ui.ColorMuted, Action: settingsFieldHelpAction, TargetID: string(page.ID())}
}

func (m *App) headerActionRect(action string) ui.Rect {
	if m.headerScreen == nil || m.rootHost == nil {
		return ui.Rect{}
	}
	r, ok := m.screenRectOf(m.headerScreen.ID())
	if !ok || r.Empty() {
		return ui.Rect{}
	}
	local := m.headerScreen.ActionBounds(action)
	if local.Empty() {
		return ui.Rect{}
	}
	local.X += r.X
	local.Y += r.Y
	return local
}

func (m *App) statusHeaderRightSegments() []shellheader.Segment {
	var segments []shellheader.Segment
	context, metrics, target := m.activeHeaderContext()
	if after, ok := strings.CutPrefix(target, "agent:"); ok {
		agentID := after
		if m.ws.YoloForAgent(agentID) {
			segments = append(segments, shellheader.Segment{Text: "! YOLO", Role: ui.ColorError, Action: "tabs", TargetID: target, Priority: 0})
		}
		if m.ws.PlanModeForAgent(agentID) {
			segments = append(segments, shellheader.Segment{Text: "Plan mode", Role: ui.ColorAccent, Action: "tabs", TargetID: target, Priority: 0})
		}
		if text := m.goalHeaderText(agentID); text != "" {
			segments = append(segments, shellheader.Segment{Text: text, Role: ui.ColorAccent, Action: "goal", TargetID: target, Priority: 0})
		}
		if loops := m.ws.LoopsForAgent(agentID); len(loops) > 0 {
			active := 0
			for _, loop := range loops {
				if !loop.Paused {
					active++
				}
			}
			label := "Loop · paused"
			if active > 0 {
				label = fmt.Sprintf("Loop · %d active", active)
				goal, hasGoal := m.ws.GoalForAgent(agentID)
				if m.ws.PlanModeForAgent(agentID) || hasGoal && goal.Status == conversation.GoalActive {
					label = fmt.Sprintf("Loop · %d waiting", active)
				}
			}
			segments = append(segments, shellheader.Segment{Text: label, Role: ui.ColorAccent, Action: "loops", TargetID: target, Priority: 0})
		}
		if node := m.ws.AgentMgr().Node(agentID); node != nil {
			usage, _ := m.ws.UsageSummary(node.ID, statuscenter.UsageThisAgent)
			identity := m.ws.AgentModelIdentity(node.ID)
			// The account the user chose for this session, before its model:
			// people run one model on several accounts.
			if name := m.ws.AccountName(identity.AccountID); name != "" {
				segments = append(segments, shellheader.Segment{Text: name, Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 4})
			}
			if model := firstNonempty(modelWithEffort(identity), m.sessions.modelName); model != "" {
				if speed := m.speedForAgent(node.ID); speed.Tier != "" && speed.State == setting.SpeedSupported {
					model += " " + speed.Tier
				}
				segments = append(segments, shellheader.Segment{Text: model, Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 4})
			}
			segments = append(segments, agentHeaderUsageSegments(contextForRoute(usage, identity), target)...)
		}
	} else {
		if context != "" {
			segments = append(segments, shellheader.Segment{Text: context, Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 1})
		}
		if strings.HasPrefix(target, "editor:") && m.EditorState.Editor != nil {
			count := m.EditorState.Editor.LineCount()
			label := "lines"
			if count == 1 {
				label = "line"
			}
			segments = append(segments, shellheader.Segment{Text: fmt.Sprintf("%d %s", count, label), Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 2})
		}
		if metrics != "" {
			segments = append(segments, shellheader.Segment{Text: metrics, Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 3})
		}
	}
	if strings.HasPrefix(target, "editor:") && m.EditorState.Editor != nil {
		segments = append(segments, shellheader.Segment{Text: m.EditorState.Editor.Indentation().Label(), Role: ui.ColorMuted, Action: "editor-indentation", TargetID: target, Priority: 1})
		segments = append(segments, shellheader.Segment{Text: m.EditorState.Editor.DocumentState().Encoding.Label(), Role: ui.ColorMuted, Action: "editor-encoding", TargetID: target, Priority: 1})
		segments = append(segments, shellheader.Segment{Text: m.EditorState.Editor.LanguageName(), Role: ui.ColorMuted, Action: "editor-language", TargetID: target, Priority: 1})
		if blame := m.EditorState.Editor.CursorBlameSummary(); blame != "" {
			segments = append(segments, shellheader.Segment{Text: blame, Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 4})
		}
	}
	return segments
}

// Keep the level out of model IDs used for billing and route comparisons.
func modelWithEffort(identity conversation.TurnIdentity) string {
	if identity.ModelID != "" && identity.ThinkingEffort != "" && conversation.ValidThinkingLevel(identity.ThinkingEffort) {
		return identity.ModelID + " " + identity.ThinkingEffort
	}
	return identity.ModelID
}

// The main agent owns the configured next-request tier. A child has its own
// connection and must never borrow the root's indicator.
func (m *App) speedForAgent(agentID string) setting.Speed {
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil || node.Parent != nil {
		return setting.Speed{}
	}
	owner := m.ws.SessionForAgent(agentID)
	if owner == nil || owner.Settings == nil {
		return setting.Speed{}
	}
	return owner.Settings.Effective.Speed
}

// speedIndicator is the composer guidance for a configured speed. Faster,
// premium tiers carry the lightning mark; Flex says that it is slower. A tier
// the connection cannot send, or whose connection is unknown, says so instead
// of claiming the speed.
func speedIndicator(speed setting.Speed, nerd bool) (string, ui.SemanticColor) {
	if speed.Tier == "" || speed.Tier == "standard" {
		return "", ui.ColorMuted
	}
	name := ui.SpeedLabel(speed.Tier)
	switch speed.State {
	case setting.SpeedUnsupported:
		return name + " unsupported", ui.ColorWarning
	case setting.SpeedUnavailable:
		return name + " unavailable", ui.ColorWarning
	}
	if speed.Tier == "flex" {
		return "Flex · slower", ui.ColorAccent2
	}
	if nerd && (speed.Tier == "fast" || speed.Tier == "ultrafast") {
		name = "\uf0e7 " + name
	}
	return name, ui.ColorAccent2
}

func agentHeaderUsageSegments(usage statuscenter.UsageSummary, target string) []shellheader.Segment {
	if usage.Requests == 0 && !usage.ContextUsed.Known {
		return nil
	}
	segments := make([]shellheader.Segment, 0, 4)
	if usage.ContextUsed.Known {
		segments = append(segments, shellheader.Segment{Text: "↑" + headerContextReport(usage), Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 1})
	}
	if usage.Output.Known {
		segments = append(segments, shellheader.Segment{Text: "↓" + compactNumber(usage.Output.Value), Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 2})
	}
	if usage.Requests > 0 {
		segments = append(segments, shellheader.Segment{Text: rendering.FormatUsageCost(usage.Cost), Role: ui.ColorMuted, Action: "tabs", TargetID: target, Priority: 1})
	}
	if usage.LatestCache.Present {
		rate, tooltip := latestCacheRate(usage.LatestCache), "Last request cache"
		if rate == "" {
			rate, tooltip = "?", "Last request cache: Not reported"
		}
		segments = append(segments, shellheader.Segment{
			Text: "Cache " + rate, Tooltip: tooltip, Role: ui.ColorMuted,
			Action: "tabs", TargetID: target, Priority: 1,
		})
	}
	return segments
}

func contextForRoute(usage statuscenter.UsageSummary, identity conversation.TurnIdentity) statuscenter.UsageSummary {
	// A last request's measurement and limit belong to that route. The
	// adopted context still has an estimated size even without a route limit.
	if usage.ModelID != identity.ModelID || usage.AccountID != identity.AccountID {
		usage.ContextLimit.Known = false
		usage.ContextUsed.Known = usage.ContextUsed.Known && usage.ContextCheckpoint
	}
	return usage
}

// latestCacheRate is the share of the latest normal request's input that
// the provider read from cache. It returns an empty string if no rate is known.
func latestCacheRate(cache statuscenter.RequestCacheUsage) string {
	rate, estimated, ok := statuscenter.CacheHitRate(cache.Read, cache.InputTotal)
	if !ok {
		return ""
	}
	if estimated {
		return fmt.Sprintf("~%.1f%%", rate)
	}
	read, total := cache.Read, cache.InputTotal
	// Preserve the difference between no reads and a small measured hit, and
	// between a full hit and a value rounded to 100 at the displayed precision.
	switch {
	case read.Value > 0 && rate < 0.05:
		return "<0.1%"
	case read.Value < total.Value && rate >= 99.95:
		return ">99.9%"
	default:
		return fmt.Sprintf("%.1f%%", rate)
	}
}

func headerContextReport(usage statuscenter.UsageSummary) string {
	text := preciseUsageValue(usage.ContextUsed)
	if usage.ContextLimit.Known && usage.ContextLimit.Value > 0 {
		text += "/" + preciseUsageValue(usage.ContextLimit)
		percent := float64(usage.ContextUsed.Value) * 100 / float64(usage.ContextLimit.Value)
		if percent > 0 && percent < 1 {
			text += " <1%"
		} else {
			text += fmt.Sprintf(" %.0f%%", percent)
		}
	}
	return text
}

func (m *App) activeHeaderContext() (context, metrics, target string) {
	if m.windowManager != nil {
		if window := m.windowManager.Focused(); window != nil && ui.IsTerminalOverlay(ui.OverlayID(window.ID)) {
			if id, ok := ui.TerminalIDFromOverlay(ui.OverlayID(window.ID)); ok {
				return m.terminalHeaderContext(id)
			}
		}
	}
	if m.terminalDockOwnsKeys() && m.terminals.dock != nil && m.terminals.dock.ActiveID() != "" {
		return m.terminalHeaderContext(m.terminals.dock.ActiveID())
	}
	if img := m.activeImageView(); img != nil {
		return img.Status(), "", m.Win.ActiveTab().Title
	}
	if scene := m.activeSceneView(); scene != nil {
		return scene.Status(), "", m.Win.ActiveTab().Title
	}
	if pdf := m.activePDFView(); pdf != nil {
		return pdf.Status(), "", m.Win.ActiveTab().Title
	}
	if path := m.EditorState.ActiveView; path != "" && m.EditorState.Editor != nil {
		ed := m.EditorState.Editor
		state := fmt.Sprintf("%d:%d", ed.CursorLine()+1, ed.CursorCol()+1)
		if count := ed.CaretCount(); count > 1 {
			state += fmt.Sprintf(" · %d carets", count)
		}
		if ed.Modified() {
			state = "● " + state
		}
		errors, warnings, info := ed.DiagnosticCounts()
		if counts := ui.DiagnosticSummary(errors, warnings, info, panelchrome.NerdFont(m.Theme)); counts != "" {
			return state, counts, "editor:" + path
		}
		return state, m.ws.LSPMgr().ProjectInsights().Language.Label, "editor:" + path
	}
	if id := m.AgentView.ActiveID(); id != "" {
		state, _ := m.ws.Status().Agent(id)
		context = formatAgentState(state)
		if usage, ok := m.ws.UsageSummary(id, statuscenter.UsageThisAgent); ok {
			usage = contextForRoute(usage, m.ws.AgentModelIdentity(id))
			parts := make([]string, 0, 2)
			if usage.ContextUsed.Known && usage.ContextLimit.Known && usage.ContextLimit.Value > 0 {
				percent := float64(usage.ContextUsed.Value) * 100 / float64(usage.ContextLimit.Value)
				if percent > 0 && percent < 1 {
					parts = append(parts, "Context <1%")
				} else {
					parts = append(parts, fmt.Sprintf("Context %.0f%%", percent))
				}
			}
			if usage.Requests > 0 {
				parts = append(parts, rendering.FormatUsageCost(usage.Cost))
			}
			metrics = strings.Join(parts, " · ")
		}
		return context, metrics, "agent:" + id
	}
	return "", "", ""
}

func (m *App) terminalHeaderContext(id string) (context, metrics, target string) {
	target = "terminal:" + id
	if screen := m.terminals.screens[id]; screen != nil && screen.ReadOnly() {
		return screen.Title(), "", ""
	}
	manager := m.termMgr()
	if manager == nil {
		return "Terminal", "", target
	}
	terminal, ok := manager.Get(id)
	if !ok {
		return "Terminal", "Unavailable", target
	}
	context = terminal.DisplayName()
	if terminal.Alive {
		metrics = "PTY running"
	} else if terminal.ExitErr != "" {
		metrics = "PTY failed"
	} else {
		metrics = fmt.Sprintf("Exited %d", terminal.ExitCode)
	}
	return context, metrics, target
}

// footerStatusSegments forms a contiguous, vivid strip of status tools and
// Workspace. Previous Sessions lives inside Workspace, not in the footer.
func (m *App) footerStatusSegments() []shellfooter.Segment {
	insights := m.ws.LSPMgr().ProjectInsights()
	problemText := "Problems"
	nerd := panelchrome.NerdFont(m.Theme)
	if counts := ui.DiagnosticSummary(m.problems.errors, m.problems.warnings, m.problems.info, nerd); counts != "" {
		problemText = counts + " Problems"
	}
	problemRole := diagnosticRole(m.problems.errors, m.problems.warnings)
	switch insights.Language.State {
	case insight.LanguageRestricted, insight.LanguageOff:
		problemText += ": off"
	case insight.LanguageFailed:
		problemText += ": error"
		problemRole = ui.ColorError
	}

	unread := 0
	if m.ws.Status() != nil {
		unread = m.ws.Status().UnreadCount()
	}
	workspaceText := "Workspace"
	if unread > 0 {
		workspaceText = fmt.Sprintf("Workspace (%d)", unread)
	}
	terminalCount := 0
	if manager := m.termMgr(); manager != nil {
		terminalCount = len(manager.List())
	}
	terminalText := "Terminals"
	if terminalCount > 0 {
		terminalText = fmt.Sprintf("%d Terminals", terminalCount)
	}
	active := ""
	if m.terminals.dock != nil && m.terminals.dock.IsOpen() {
		active = m.terminals.dock.ActivePanel()
	}
	problemAttention := problemRole == ui.ColorError || problemRole == ui.ColorWarning
	if !problemAttention {
		problemRole = ui.ColorAccent2
	}
	working, needsInput := m.backgroundAgentCounts()
	var problemIcon, terminalIcon, performanceIcon, gitIcon, workspaceIcon string
	if nerd {
		if m.problems.errors+m.problems.warnings+m.problems.info == 0 {
			problemIcon = ui.ProblemsIcon.Nerd
		}
		terminalIcon, performanceIcon = ui.TerminalIcon.Nerd, ui.PerformanceIcon.Nerd
		gitIcon, workspaceIcon = gitdiff.BranchIcon(true), activitybar.ViewWorkspaces.Icon(true)
	}
	workspaceHue := ui.ColorAccent
	if needsInput > 0 {
		workspaceHue = ui.ColorWarning
	} else if working > 0 {
		workspaceHue = ui.ColorAccent2
	}
	// Sized for the fixed pills, the Performance pill and Workspace: the
	// footer is built every frame, so an append must not reallocate.
	segments := append(make([]shellfooter.Segment, 0, 5), []shellfooter.Segment{
		{Text: problemText, Icon: problemIcon, FillRole: problemRole, Attention: problemAttention, Pill: true, Active: active == termdock.PanelProblems, Action: "problems", Priority: 1},
		{Text: terminalText, Icon: terminalIcon, FillRole: mapBool(terminalCount > 0, ui.ColorSuccess, ui.ColorDiffHunk), Attention: terminalCount > 0, Pill: true, Active: active == termdock.PanelTerminal, Action: "terminals", Priority: 1},
		{Text: "Git", Icon: gitIcon, FillRole: ui.ColorStatusGit, Pill: true, Active: active == termdock.PanelGit, Action: "git", Priority: 1},
	}...)
	performance := m.performanceFooterSegment(active)
	performance.Icon = performanceIcon
	segments = append(segments, performance)
	return append(segments, shellfooter.Segment{Text: workspaceText, Icon: workspaceIcon, FillRole: workspaceHue, Attention: unread > 0 || needsInput > 0 || working > 0, Pill: true, Active: active == termdock.PanelWorkspace, Action: "workspace", Priority: 0})
}

// footerHelpSegments is the footer's guidance group: unread Notices when
// present, otherwise a small ranked set of contextual hints.
// configureFooterScreen left-aligns it.
func (m *App) footerHelpSegments() []shellfooter.Segment {
	segments := make([]shellfooter.Segment, 0, 4)
	// An update the user can act on leads the guidance group.
	if update, ok := m.updateFooterSegment(); ok {
		segments = append(segments, update)
	}
	// A completed action takes precedence over instructions for doing it.
	// This also gives a notice first claim on the narrow left rail.
	selectionHelp := m.keyHintsShown() && m.hasCopySelection()
	if center := m.ws.Status(); center != nil {
		if notice, ok := center.LatestTransient(time.Now(), 5*time.Second); ok &&
			(!selectionHelp || !notice.UpdatedAt.Before(m.LastInteractionTime)) {
			segments = append(segments, shellfooter.Segment{Text: notice.Summary, Role: ui.ColorMuted, Priority: 0})
			return segments
		}
	}
	if selectionHelp {
		const full = "Ctrl+C copy · Right-click menu"
		insets := m.frameInsets()
		copyHint := full
		if (m.width-insets.Left-insets.Right)/2 < rendering.VisibleWidth(full) {
			copyHint = "Ctrl+C copy"
		}
		return append(segments,
			shellfooter.Segment{Text: copyHint, Role: ui.ColorMuted, Priority: 0},
			shellfooter.Segment{Text: "Esc clear selection", Role: ui.ColorMuted, Priority: 1})
	}
	if status := m.steadyProblemFooterStatus(time.Now()); status.Text != "" {
		role := ui.ColorMuted
		if status.Attention {
			role = ui.ColorWarning
		}
		segments = append(segments, shellfooter.Segment{Text: strings.TrimSuffix(status.Text, ":"), Role: role, Action: problemsChecksAction, Priority: 0})
		return segments
	}
	if len(segments) == 0 {
		if hint := m.settingsFooterHint(); hint.Text != "" && m.keyHintsShown() {
			// A focused Settings field supplies the one shared hint instead
			// of the generic shortcut list. Notices still take precedence.
			return append(segments, hint)
		}
		_, _, target := m.activeHeaderContext()
		if after, ok := strings.CutPrefix(target, "agent:"); ok {
			agentID := after
			if m.ws.PlanModeForAgent(agentID) {
				segments = append(segments, shellfooter.Segment{Text: "Plan · next turn", Role: ui.ColorAccent2, Priority: 0})
			}
			if text := m.cleanRoomFooter(agentID); text != "" {
				segments = append(segments, shellfooter.Segment{Text: text, Role: ui.ColorAccent2, Priority: 0})
			}
			if text, role := speedIndicator(m.speedForAgent(agentID), panelchrome.NerdFont(m.Theme)); text != "" {
				segments = append(segments, shellfooter.Segment{Text: text, Role: role, Priority: 0})
			}
		}
		for _, hint := range m.compactContextHelpSegments() {
			if text := m.hintSegmentText(hint); text != "" {
				segments = append(segments, shellfooter.Segment{Text: text, Role: ui.ColorMuted, Priority: 3})
			}
		}
	}
	return segments
}

func (m *App) backgroundAgentCounts() (working, needsAction int) {
	center := m.ws.Status()
	if center == nil {
		return 0, 0
	}
	foreground := ""
	if m.EditorState.ActiveView == "" && !m.terminalDockOwnsKeys() {
		foreground = m.AgentView.ActiveID()
	}
	for _, status := range center.Agents() {
		if status.Ref.ID == foreground {
			continue
		}
		if status.NeedsAction {
			needsAction++
		}
		switch status.Phase {
		case statuscenter.AgentPreparing, statuscenter.AgentUploading, statuscenter.AgentWaiting, statuscenter.AgentCompacting, statuscenter.AgentThinking, statuscenter.AgentResponding, statuscenter.AgentTool, statuscenter.AgentChildren, statuscenter.AgentRetrying, statuscenter.AgentRecovering, statuscenter.AgentCancelling:
			working++
		}
	}
	return working, needsAction
}

// keyHintsShown reports whether the footer teaches shortcut keys: the
// person did not turn hints off and points with a mouse, not a finger.
func (m *App) keyHintsShown() bool {
	return m.sessions.settings.UI.ContextHelp != "off" && !m.touchViewer()
}

func (m *App) compactContextHelpSegments() []ui.HintSegment {
	if !m.keyHintsShown() {
		return nil
	}
	if m.windowManager != nil {
		if window := m.windowManager.Focused(); window != nil {
			if id, ok := ui.TerminalIDFromOverlay(ui.OverlayID(window.ID)); ok {
				if screen := m.terminals.screens[id]; screen != nil && screen.ReadOnly() {
					return []ui.HintSegment{ui.ChordSeg("Esc", "close"), ui.ChordSeg("Ctrl+C", "copy"), ui.ChordSeg("PgUp/PgDn", "scroll"), ui.ChordSeg("End", "follow output")}
				}
			}
		}
	}
	if m.settingsInputPage() != nil {
		return []ui.HintSegment{ui.ChordSeg("Tab", "next"), ui.ChordSeg("Ctrl+W", "close")}
	}
	if !m.termDockOwnsKeys() && m.focusTarget() == FocusTree && m.activity.view == activitySettings {
		return []ui.HintSegment{ui.ChordSeg("Enter", "open setting")}
	}
	if m.termDockOwnsKeys() && m.terminals.dock.ActivePanel() == termdock.PanelWorkspace {
		return []ui.HintSegment{ui.ChordSeg("Tab", "next"), ui.ActionSeg("workspace.panel.hide")}
	}
	if m.sessions.settings.UI.ContextHelp == "expanded" || m.emptyPaneActive() && m.focusTarget() == FocusInput && m.focusedPopup() == nil {
		_, hints := m.contextualHelpSegments()
		return hints
	}
	if m.terminalOwnsKeys() {
		return []ui.HintSegment{ui.ActionSeg("terminal.toggle"), ui.ChordSeg("Ctrl+C", "interrupt"), ui.ChordSeg("Ctrl+Shift+C", "copy"), ui.ChordSeg("Shift+PgUp/PgDn", "scrollback")}
	}
	if m.windowManager != nil {
		if window := m.windowManager.Focused(); window != nil {
			switch window.ID {
			case string(ui.OverlayFindReplace):
				if m.find.replace != nil && m.find.replace.ReplaceMode {
					return []ui.HintSegment{ui.ActionSeg("replace.hint.replace"), ui.ActionSeg("find.hint.navigate")}
				}
				return []ui.HintSegment{ui.ActionSeg("find.hint.navigate")}
			case findInFilesWindowID, replaceInFilesWindowID:
				return []ui.HintSegment{ui.ActionSeg("list.preview.navigate")}
			default:
				return nil
			}
		}
	}
	if m.sessionDeckFocused() {
		return []ui.HintSegment{ui.ActionSeg("panel.previous"), ui.ActionSeg("panel.next")}
	}
	if m.terminals.dockFocused && m.terminals.dock != nil && m.terminals.dock.IsOpen() && m.terminals.dock.ActivePanel() == termdock.PanelProblems {
		return []ui.HintSegment{ui.ChordSeg("Enter", "go to problem"), ui.ChordSeg("Shift+↑/↓", "select"), ui.ChordSeg("Ctrl+C", "copy"), ui.ChordSeg("Tab", "filter")}
	}
	if m.gitPanelOpen() && m.terminals.dockFocused {
		return m.gitPanelHints()
	}
	if m.activeImageView() != nil && m.focusTarget() == FocusInput {
		return imageViewerHelpSegments()
	}
	if m.activeSceneView() != nil && m.focusTarget() == FocusInput {
		return modelViewerHelpSegments()
	}
	if m.activePDFView() != nil && m.focusTarget() == FocusInput {
		return pdfview.HelpSegments()
	}
	if m.activeLargeView() != nil && m.focusTarget() == FocusInput {
		return largeHelpSegments()
	}
	if m.isGitReviewActive() && m.focusTarget() == FocusInput {
		return []ui.HintSegment{ui.ChordSeg("]/[", "file"), ui.ChordSeg("n/p", "hunk"), ui.ChordSeg("V", "split"), ui.ChordSeg("Esc", "back")}
	}
	if m.isComparisonActive() && m.focusTarget() == FocusInput {
		return []ui.HintSegment{ui.ChordSeg("Ctrl+F", "find"), ui.ChordSeg("Alt+↑/↓", "change"), ui.ChordSeg("Ctrl+W", "close review")}
	}
	switch m.focusTarget() {
	case FocusTree:
		if m.Tree != nil && m.Tree.Model != nil && m.Tree.Model.FilterActive() {
			return []ui.HintSegment{ui.ActionSeg("list.navigate"), ui.ActionSeg("list.open"), ui.ActionSeg("launcher.filter.clear")}
		}
		return []ui.HintSegment{ui.ActionSeg("list.navigate"), ui.ActionSeg("list.open"), ui.ActionSeg("launcher.filter")}
	case FocusLauncher:
		return nil
	case FocusEditor:
		if nb := m.activeNotebook(); nb != nil {
			return m.notebookHints(nb)
		}
		if m.markdownPreviewOwnsKeys() {
			if m.activeMarkdown().Viewer() != nil {
				return append([]ui.HintSegment{ui.ActionSeg("markdown.cycle")}, imageViewerHelpSegments()...)
			}
			return []ui.HintSegment{ui.ActionSeg("markdown.cycle"), ui.ActionSeg("edit.find"), ui.ChordSeg("PgUp/PgDn", "scroll"), ui.ActionSeg("tabs.next")}
		}
		if m.activeMarkdown() != nil {
			return []ui.HintSegment{ui.ActionSeg("markdown.cycle"), ui.ActionSeg("edit.find"), ui.ActionSeg("edit.gotoLine"), ui.ActionSeg("tabs.next")}
		}
		return []ui.HintSegment{ui.ActionSeg("edit.find"), ui.ActionSeg("edit.gotoLine"), ui.ActionSeg("tabs.next"), ui.ActionSeg("view.focus.sidebar")}
	case FocusTabBar:
		return []ui.HintSegment{ui.ActionSeg("tabbar.previous"), ui.ActionSeg("tabbar.next"), ui.ActionSeg("tabbar.select")}
	}
	hints := m.composer.input.ContextHelpSegments()
	if len(hints) > 0 && hints[0].Kind == ui.HintKindText && strings.Contains(hints[0].Label, "note") {
		return []ui.HintSegment{ui.ChordSeg("Enter", "send note"), ui.ChordSeg("Esc", "cancel")}
	}
	return []ui.HintSegment{ui.ActionSeg("input.newline"), ui.ActionSeg("file.attach")}
}

func imageViewerHelpSegments() []ui.HintSegment {
	return []ui.HintSegment{ui.ChordSeg("+/-", "zoom"), ui.ChordSeg("Wheel", "zoom"), ui.ChordSeg("0", "fit"), ui.ChordSeg("Drag/arrows", "pan"), ui.ChordSeg("Shift+Wheel", "pan sideways")}
}

func (m *App) hintSegmentText(segment ui.HintSegment) string {
	switch segment.Kind {
	case ui.HintKindAction:
		if m.actionRegistry == nil {
			return ""
		}
		action := m.actionRegistry.Get(segment.ActionID)
		if action == nil {
			return ""
		}
		key := ui.FormatShortcut(m.actionRegistry.HintFor(segment.ActionID))
		label := strings.ToLower(action.Label)
		if key == "" {
			return label
		}
		if label == "" {
			return key
		}
		return key + " " + label
	case ui.HintKindChord:
		if segment.Key == "" {
			return segment.Label
		}
		if segment.Label == "" {
			return segment.Key
		}
		return segment.Key + " " + segment.Label
	default:
		return segment.Label
	}
}

func (m *App) syncStatusOverview() {
	m.syncWorkspacePanels()
}

func (m *App) statusTabItems() []statusoverview.Item {
	items := make([]statusoverview.Item, 0)
	activeAgent := m.AgentView.ActiveID()
	nodes := m.ws.AgentMgr().AllNodes()
	count := 0
	for _, node := range nodes {
		if !m.isErrandAgent(node.ID) {
			count++
		}
	}
	if count > 0 {
		items = append(items, statusoverview.Item{ID: "group-agents", Label: fmt.Sprintf("Open agents (%d)", count), Header: true})
	}
	for _, node := range nodes {
		if m.isErrandAgent(node.ID) {
			continue
		}
		label := m.agentLabel(node)
		state, found := m.ws.Status().Agent(node.ID)
		if !found {
			state = statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentIdle, Detail: "Idle", ModelID: node.Model}
		}
		action, actionLabel := "agent:"+node.ID, "Switch to Tab"
		if m.AgentView.IsHidden(node.ID) {
			actionLabel = "Restore Agent"
		} else if node.ID == activeAgent && m.EditorState.ActiveView == "" {
			actionLabel = "Return to Tab"
		}
		agentUsage, hasUsage := m.ws.UsageSummary(node.ID, statuscenter.UsageThisAgent)
		identity := m.ws.AgentModelIdentity(node.ID)
		model := firstNonempty(modelWithEffort(identity), "Model unavailable")
		subtitle := model
		provider := identity.ProviderID
		if provider != "" {
			subtitle = displayProvider(provider) + " / " + model
		}
		lines := []statusoverview.DetailLine{{Label: "Activity", Value: firstNonempty(state.Detail, string(state.Phase)), Role: ui.ColorMuted}}
		if state.CheckpointDetail != "" {
			lines = append(lines, statusoverview.DetailLine{Label: "Context summary", Value: state.CheckpointDetail, Role: ui.ColorMuted})
		}
		activity := m.ws.AgentActivity(node.ID)
		if activity.Summary != "" {
			lines = append(lines, statusoverview.DetailLine{Label: "Session", Value: activity.Summary, Role: ui.ColorMuted})
		}
		if node.IsActive() && state.ModelID != "" && state.ModelID != identity.ModelID {
			lines = append(lines, statusoverview.DetailLine{Label: "Active request", Value: state.ModelID + " / " + state.ProviderID, Role: ui.ColorMuted})
		}
		if activity.PendingModel != "" {
			lines = append(lines, statusoverview.DetailLine{Label: "Next model", Value: activity.PendingModel + " after this step", Role: ui.ColorMuted})
		}
		if agentUsage.ContextCheckpoint {
			lines = append(lines, statusoverview.DetailLine{Label: "Compacted context", Value: formatContext(contextForRoute(agentUsage, identity)), Role: ui.ColorMuted})
		} else if hasUsage {
			lines = append(lines, statusoverview.DetailLine{Label: "Last context", Value: formatContext(agentUsage) + " / " + agentUsage.ModelID, Role: contextRole(agentUsage)})
			lines = append(lines, statusoverview.DetailLine{Label: "Reported", Value: agentUsage.MeasuredAt.Local().Format("2006-01-02 15:04:05"), Role: ui.ColorMuted})
		}
		if state.TotalBytes > 0 {
			lines = append(lines, statusoverview.DetailLine{Label: "Payload", Value: rendering.FormatBytes(state.TotalBytes) + " serialized; not tokens", Role: ui.ColorMuted})
		}
		if m.AgentView.IsHidden(node.ID) {
			lines = append(lines, statusoverview.DetailLine{Label: "Visibility", Value: "Minimized", Role: ui.ColorMuted})
		}
		if state.ReadOnly {
			lines = append(lines, statusoverview.DetailLine{Label: "Access", Value: "Read only", Role: ui.ColorMuted})
		}
		compact := ""
		if hasUsage {
			compact = usageTurns(agentUsage.Turns, agentUsage.TurnsKnown)
			compact += " · " + rendering.FormatUsageCost(agentUsage.Cost)
			if len(agentUsage.Models) > 1 {
				compact = fmt.Sprintf("%d models · %s", len(agentUsage.Models), compact)
			}
		}
		var actions []statuscenter.Action
		if session := m.ws.SessionsByAgent()[node.ID]; session != nil && !workspace.SessionIsErrand(session) {
			actions = append(actions, statuscenter.Action{ID: "session:clear:" + session.SessionID, Label: "Delete agent…", Enabled: true})
		}
		items = append(items, statusoverview.Item{
			Actions: actions,
			ID:      "agent:" + node.ID, Label: label, Summary: formatAgentState(state), Compact: compact,
			Active: node.ID == activeAgent && m.EditorState.ActiveView == "", Owner: state.Ref,
			Context: model, Subtitle: subtitle, Lines: lines, Usage: m.agentUsageSections(node.ID),
			PrimaryAction: action, PrimaryLabel: actionLabel, PrimaryEnabled: true,
		})
	}
	paths := make([]string, 0, len(m.EditorState.Tabs))
	seenPaths := make(map[string]bool, len(m.EditorState.Tabs))
	if m.Win != nil {
		for _, windowTab := range m.Win.Tabs() {
			if path := m.editorPathFromTabTitle(windowTab.Title); path != "" && m.EditorState.Tabs[path] != nil {
				paths = append(paths, path)
				seenPaths[path] = true
			}
		}
	}
	var missing []string
	for path := range m.EditorState.Tabs {
		if !seenPaths[path] {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)
	paths = append(paths, missing...)
	// A document that was never saved has no file name; it gets its own
	// group so it is easy to find and save.
	var unsaved, named []string
	for _, path := range paths {
		if tab := m.EditorState.Tabs[path]; tab != nil && tab.Editor != nil {
			if tab.Editor.FilePath() == "" {
				unsaved = append(unsaved, path)
			} else {
				named = append(named, path)
			}
		}
	}
	if len(unsaved) > 0 {
		items = append(items, statusoverview.Item{ID: "group-unsaved", Label: fmt.Sprintf("Unsaved files (%d)", len(unsaved)), Header: true})
		for _, path := range unsaved {
			items = append(items, m.editorTabItem(path))
		}
	}
	if len(named) > 0 {
		items = append(items, statusoverview.Item{ID: "group-editors", Label: fmt.Sprintf("Open files (%d)", len(named)), Header: true})
		for _, path := range named {
			items = append(items, m.editorTabItem(path))
		}
	}
	if manager := m.termMgr(); manager != nil {
		terminals := manager.List()
		if len(terminals) > 0 {
			items = append(items, statusoverview.Item{ID: "group-terminals", Label: "Terminals", Header: true})
		}
		for _, terminal := range terminals {
			state := "PTY running"
			if !terminal.Alive {
				state = fmt.Sprintf("Exited %d", terminal.ExitCode)
			}
			placement := "Docked"
			if m.terminals.placement(terminal.ID) == terminalruntime.Floating {
				placement = "Floating"
			}
			items = append(items, statusoverview.Item{
				ID: "terminal:" + terminal.ID, Label: terminal.DisplayName(), Summary: state + "  " + placement, Icon: ">_",
				Subtitle: firstNonempty(terminal.CWD, placement),
				Active:   terminal.Alive && m.terminals.dock != nil && m.terminals.dock.ActiveID() == terminal.ID,
				Owner:    statuscenter.ResourceRef{Kind: statuscenter.ResourceTerminal, ID: terminal.ID},
				Lines: []statusoverview.DetailLine{
					{Label: "Placement", Value: placement, Role: ui.ColorFg},
					{Label: "Process", Value: fmt.Sprintf("PID %d", terminal.PID), Role: ui.ColorMuted},
					{Label: "Grid", Value: fmt.Sprintf("%d x %d", terminal.Cols, terminal.Rows), Role: ui.ColorMuted},
					{Label: "Error", Value: firstNonempty(terminal.ExitErr, "None"), Role: mapBool(terminal.ExitErr != "", ui.ColorError, ui.ColorMuted)},
				},
				PrimaryAction: "terminal:" + terminal.ID, PrimaryLabel: "Focus Terminal", PrimaryEnabled: terminal.Alive,
				DisabledReason: "Terminal process has exited",
			})
		}
	}
	return items
}

// editorTabItem is the Tabs page row of an open document. A document that
// was never saved shows its display name and offers Save…, which asks where
// to save it; a changed file offers Save.
func (m *App) editorTabItem(path string) statusoverview.Item {
	ed := m.EditorState.Tabs[path].Editor
	named := ed.FilePath() != ""
	state := "Ready"
	switch {
	case !named:
		state = "Not saved"
	case ed.Modified():
		state = "Modified"
	}
	errors, warnings := editorDiagnosticCounts(ed.Diagnostics())
	summary := state
	if errors > 0 {
		summary += " · " + diagnosticCount(errors, "error")
	}
	if warnings > 0 {
		summary += " · " + diagnosticCount(warnings, "warning")
	}
	actionLabel := "Switch to Tab"
	if path == m.EditorState.ActiveView {
		actionLabel = "Return to Tab"
	}
	lines := []statusoverview.DetailLine{
		{Label: "Cursor", Value: fmt.Sprintf("Ln %d, Col %d", ed.CursorLine()+1, ed.CursorCol()+1), Role: ui.ColorFg},
		{Label: "Lines", Value: fmt.Sprintf("%d", ed.LineCount()), Role: ui.ColorMuted},
	}
	if errors > 0 {
		lines = append(lines, statusoverview.DetailLine{Label: "Errors", Value: fmt.Sprintf("%d", errors), Role: ui.ColorError})
	}
	if warnings > 0 {
		lines = append(lines, statusoverview.DetailLine{Label: "Warnings", Value: fmt.Sprintf("%d", warnings), Role: ui.ColorWarning})
	}
	var actions []statuscenter.Action
	switch {
	case !named:
		actions = append(actions, statuscenter.Action{ID: "editor:save:" + path, Label: "Save…", Enabled: !ed.ReadOnly()})
	case ed.Modified():
		actions = append(actions, statuscenter.Action{ID: "editor:save:" + path, Label: "Save", Enabled: !ed.ReadOnly()})
	}
	if blame, ok := ed.BlameAtLine(ed.CursorLine()); ok {
		lines = append(lines,
			statusoverview.DetailLine{Label: "Blame", Value: ed.CursorBlameSummary(), Role: ui.ColorMuted},
			statusoverview.DetailLine{Label: "Commit", Value: blame.Hash, Role: ui.ColorMuted},
		)
		if blame.Hash != "" && !blame.Uncommitted {
			actions = append(actions, statuscenter.Action{ID: "copy:blame:" + blame.Hash, Label: "Copy blame commit", Enabled: true})
		}
	}
	label, subtitle := filepath.Base(path), m.fileLabels().Paths.Relative(path)
	if !named {
		label, subtitle = firstNonempty(ed.BaseTitle(), "Untitled"), "Choose a name and folder to save it."
	}
	return statusoverview.Item{
		ID: "editor:" + path, Label: label, Summary: summary, FilePath: ed.FilePath(),
		Subtitle:      subtitle,
		Compact:       fmt.Sprintf("%d:%d · %d lines", ed.CursorLine()+1, ed.CursorCol()+1, ed.LineCount()),
		Active:        path == m.EditorState.ActiveView,
		Owner:         statuscenter.ResourceRef{Kind: statuscenter.ResourceEditor, ID: path},
		Lines:         lines,
		Actions:       actions,
		PrimaryAction: "editor:" + path, PrimaryLabel: actionLabel, PrimaryEnabled: true,
	}
}

func usageCount(count int, label string) string {
	if count != 1 {
		label += "s"
	}
	return fmt.Sprintf("%d %s", count, label)
}

func usageTurns(count int, known bool) string {
	if !known {
		if count == 0 {
			return "turns unreported"
		}
		return fmt.Sprintf("%d+ turns", count)
	}
	return usageCount(count, "turn")
}

func (m *App) agentUsageSections(agentID string) []statusoverview.UsageSection {
	sections := make([]statusoverview.UsageSection, 0, 4)
	var previous statuscenter.UsageSummary
	for _, scope := range []statuscenter.UsageScope{statuscenter.UsageThisAgent, statuscenter.UsageSubtree, statuscenter.UsageSession} {
		summary, ok := m.ws.UsageSummary(agentID, scope)
		if !ok {
			continue
		}
		if len(sections) > 0 && usageEquivalent(previous, summary) {
			continue
		}
		lines := []statusoverview.DetailLine{
			{Label: "Turns", Value: usageTurns(summary.Turns, summary.TurnsKnown) + " (successful API calls)", Role: ui.ColorMuted},
			{Label: "Input", Value: formatUsageValue(summary.InputTotal), Role: ui.ColorFg},
			{Label: "Output", Value: formatUsageValue(summary.Output), Role: ui.ColorFg},
			{Label: "Cost", Value: formatCost(summary.Cost), Role: ui.ColorFg},
			{Label: "Requests", Value: fmt.Sprintf("%d", summary.Requests), Role: ui.ColorMuted},
			{Label: "Not from cache", Value: formatUsageValue(summary.UncachedInput), Role: ui.ColorMuted},
			{Label: "Cache read", Value: formatUsageValue(summary.CacheRead), Role: ui.ColorMuted},
			{Label: "Cache write", Value: formatUsageValue(summary.CacheWrite), Role: ui.ColorMuted},
		}
		if scope == statuscenter.UsageThisAgent && summary.LatestCache.Present {
			lines = append(lines, statusoverview.DetailLine{Label: "Last request cache", Value: firstNonempty(latestCacheRate(summary.LatestCache), "Not reported"), Role: ui.ColorMuted})
		}
		if summary.Reasoning.Known {
			lines = append(lines, statusoverview.DetailLine{Label: "Reasoning", Value: formatReasoning(summary), Role: ui.ColorMuted})
		}
		if len(summary.Models) > 0 {
			lines = append(lines, statusoverview.DetailLine{Blank: true}, statusoverview.DetailLine{Value: "Usage by model", Role: ui.ColorAccent2})
			for _, model := range summary.Models {
				identity := firstNonempty(model.ModelID, "Unknown model")
				if model.ProviderID != "" {
					identity += " / " + model.ProviderID
				}
				if model.AccountID != "" {
					identity += " / " + m.ws.AccountName(model.AccountID)
				}
				lines = append(lines, statusoverview.DetailLine{Value: identity, Role: ui.ColorFg}, statusoverview.DetailLine{Value: usageTurns(model.Turns, model.TurnsKnown) + " · " + usageCount(model.Requests, "request") + " · " + formatCost(model.Cost), Role: ui.ColorMuted})
			}
		}
		sections = append(sections, statusoverview.UsageSection{ID: string(scope), Label: usageScopeLabel(scope), Lines: lines})
		previous = summary
	}
	return sections
}

func usageEquivalent(a, b statuscenter.UsageSummary) bool {
	return a.InputTotal == b.InputTotal && a.Output == b.Output && a.CacheRead == b.CacheRead && a.CacheWrite == b.CacheWrite && a.Reasoning == b.Reasoning && a.Cost == b.Cost && a.Requests == b.Requests
}

func displayProvider(provider string) string {
	provider = strings.ReplaceAll(provider, "-", " ")
	words := strings.Fields(provider)
	for index := range words {
		if len(words[index]) > 0 {
			words[index] = strings.ToUpper(words[index][:1]) + words[index][1:]
		}
	}
	return strings.Join(words, " ")
}

func (m *App) statusNotificationItems() []statusoverview.Item {
	var items []statusoverview.Item
	now := time.Now()
	fileOnly := m.fileOnly()
	for _, notice := range m.ws.Status().Notifications(false) {
		state := "Read"
		if !notice.Read {
			state = "Unread"
		}
		if !notice.ResolvedAt.IsZero() {
			state += " · Resolved"
		}
		actions := append([]statuscenter.Action(nil), notice.Actions...)
		var unavailable string
		primary, primaryLabel := ownerNavigation(notice.Owner), ownerNavigationLabel(notice.Owner)
		if notice.Owner.Kind == statuscenter.ResourceAgent {
			// Old notices outlive the agent runtime. Publish only a valid
			// destination, and do not list the same action a second time.
			actions = slices.DeleteFunc(actions, func(a statuscenter.Action) bool { return a.ID == "status.switch" })
			primary, primaryLabel, unavailable = m.noticeAgentAction(notice.Owner)
		}
		if !fileOnly {
			actions = slices.DeleteFunc(actions, func(a statuscenter.Action) bool { return a.ID == openEntryFolderAction })
		}
		source := notice.Source
		if source == entryNoticeSource {
			source = "Workspace"
		}
		lines := []statusoverview.DetailLine{}
		if notice.Detail != "" {
			lines = append(lines, statusoverview.DetailLine{Value: notice.Detail, Role: ui.ColorFg}, statusoverview.DetailLine{Blank: true})
		}
		items = append(items, statusoverview.Item{
			ID: "notice:" + notice.ID, Label: notice.Summary, Summary: noticeAge(notice, now), Icon: severityIcon(notice.Severity), Owner: notice.Owner,
			NotificationID:     notice.ID,
			NotificationUnread: !notice.Read,
			Lines: append(lines,
				statusoverview.DetailLine{Label: "Source", Value: source, Role: ui.ColorMuted},
				statusoverview.DetailLine{Label: "State", Value: state, Role: severityRole(notice.Severity)},
				statusoverview.DetailLine{Label: "When", Value: notice.UpdatedAt.Format("2006-01-02 15:04:05"), Role: ui.ColorMuted},
				statusoverview.DetailLine{Label: "Occurrences", Value: fmt.Sprint(notice.Occurrences), Role: ui.ColorMuted}),
			PrimaryAction: primary, PrimaryLabel: primaryLabel, PrimaryEnabled: primary != "",
			DisabledReason: unavailable,
			Actions:        actions,
		})
	}
	if len(items) == 0 {
		return []statusoverview.Item{{ID: "notices-empty", Label: "No notices", Header: true}}
	}
	return items
}

func (m *App) noticeAgentAction(owner statuscenter.ResourceRef) (action, label, unavailable string) {
	if m.ws.AgentMgr() != nil {
		if node := m.ws.AgentMgr().Node(owner.ID); node != nil && node.State != nil {
			if session := m.ws.SessionForAgent(owner.ID); session != nil && session.SessionID == owner.SessionID {
				return "status.switch", "Inspect agent", ""
			}
		}
	}
	if _, ok := m.savedSession(owner.SessionID); ok {
		return "session:resume:" + owner.SessionID, "Open agent", ""
	}
	return "", "", "The agent and its saved session are not available."
}

func (m *App) handleStatusOverviewNavigate(msg statusoverview.NavigateMsg) tea.Cmd {
	action := msg.Action
	switch {
	case action == "agent.retry":
		return m.retryAgentRecovery(msg.Item.Owner.ID)
	case action == "status.switch":
		available, _, _ := m.noticeAgentAction(msg.Item.Owner)
		switch {
		case available == action:
			m.restoreAgent(msg.Item.Owner.ID)
			m.setTermDockFocused(false)
			m.setFocusInput()
		case available != "":
			return m.openWorkspaceAgent(msg.Item.Owner.SessionID)
		default:
			m.Feedback.NotifyInfo("The agent and its saved session are not available.")
		}
		return nil
	case strings.HasPrefix(action, "prompt:attachment:"):
		return m.openHistoricalAttachment(strings.TrimPrefix(action, "prompt:attachment:"))
	case strings.HasPrefix(action, "prompt:restore:"):
		if m.composer.history != nil {
			for _, entry := range m.composer.history.Entries() {
				if entry.ID == strings.TrimPrefix(action, "prompt:restore:") {
					m.overlayHost.Close(ui.OverlayPromptHistory)
					return m.recallPrompt(m.composer.input.RecallPrompt(entry))
				}
			}
		}
		return nil
	case strings.HasPrefix(action, "agent:"):
		m.restoreAgent(strings.TrimPrefix(action, "agent:"))
	case strings.HasPrefix(action, "editor:save:"):
		if tab := m.EditorState.Tabs[strings.TrimPrefix(action, "editor:save:")]; tab != nil && tab.Editor != nil {
			return m.requestEditorSave(tab.Editor, docsave.Manual, false)
		}
		return nil
	case strings.HasPrefix(action, "editor:"):
		m.revealEditor(strings.TrimPrefix(action, "editor:"))
	case strings.HasPrefix(action, "terminal:"):
		m.focusTerminal(strings.TrimPrefix(action, "terminal:"))
	case strings.HasPrefix(action, "session:clear:"):
		return m.previewSessionClear(strings.TrimPrefix(action, "session:clear:"))
	case strings.HasPrefix(action, "session:resume:"):
		return m.openWorkspaceAgent(strings.TrimPrefix(action, "session:resume:"))
	case action == openEntryFolderAction:
		if msg.Item.Owner.ID == m.ws.RootPath() && m.fileOnly() {
			return m.openEntryFolder()
		}
		return nil
	case action == "settings:workspace":
		m.openWorkspaceSettings()
		return nil
	case strings.HasPrefix(action, "capability:settings:"):
		kind := captypes.Kind(strings.TrimPrefix(action, "capability:settings:"))
		if msg.Item.Owner.Kind == statuscenter.ResourceCapability && (kind == captypes.KindSkill || kind == captypes.KindMCP) {
			return m.resolveCapabilityReveal(kind, msg.Item.Owner.ID, msg.Item.Owner.ParentID)
		}
		return nil
	case action == "language:trust":
		return m.openWorkspaceTrustPrompt()
	case action == "language:settings":
		m.openSettingsAt(setting.ScopeWorkspace, settingsui.PageLanguageTools, "")
		return nil
	case action == "git:open":
		return m.toggleGitPanel()
	case action == "history:open":
		return m.openLocalHistory()
	case action == "memory:open":
		_, command := m.toggleMemoryBrowser()
		return command
	case action == "lsp:restart":
		for _, server := range m.ws.LSPMgr().ServerHealthSnapshots() {
			if server.ID == msg.Item.Owner.ID {
				return m.sendLanguageServerControl(nil, insight.LSPServerControl{Action: "restart",
					Targets: []insight.LSPServerTarget{{ID: server.ID, InstanceID: server.InstanceID}}})
			}
		}
		m.Feedback.NotifyError("Language server is no longer available.")
		return nil
	case action == "lsp:start-all":
		m.startLSPForWorkspace()
		return nil
	case strings.HasPrefix(action, "lsp:start-server:"):
		return m.startLanguageServer(strings.TrimPrefix(action, "lsp:start-server:"))
	case action == "lsp:restart-failed":
		return m.restartFailedServers()
	case action == "lsp:setup":
		return m.requestProjectTools(insight.ProjectToolSetupRequest{Explicit: true}, nil)
	case action == "lsp:restart-all":
		m.refreshLSP()
		return nil
	case strings.HasPrefix(action, "copy:blame:"):
		m.copyToClipboard(strings.TrimPrefix(action, "copy:blame:"))
		return nil
	}
	if m.terminals.dock != nil {
		m.terminals.dock.ClosePanel()
		m.setTermDockFocused(false)
	}
	return nil
}

func (m *App) statusGroupMenu(screen *statusoverview.Surface, item statusoverview.Item) *ui.ContextMenuState {
	if screen == nil || screen != m.hub.notices && screen != m.hub.tabs {
		return m.statusItemMenu(item)
	}
	rows, selection := screen.ActionItems(item.ID)
	if len(rows) == 0 {
		return nil
	}
	menu := m.statusItemMenu(rows[0])
	if len(rows) > 1 {
		menu = m.statusSelectionMenu(screen, rows, false)
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: selection})
	return menu
}

// The header and the row menu resolve the same exact, checked resources.
func (m *App) handleStatusSelection(selection statusoverview.Selection) tea.Cmd {
	screen := selection.Target
	if screen == nil || !m.workspaceHubShown() || m.hub.screen.Page(m.hub.screen.Active()) != screen {
		return nil
	}
	rows := screen.MarkedItems()
	if len(rows) == 0 {
		return nil
	}
	if selection.Action == ui.SelectionMore {
		bar, mounted := m.screenRectOf(statusoverview.UtilityActionsID)
		button, ok := screen.SelectionButtonBounds(ui.SelectionMore)
		if !mounted || bar.Empty() || !ok || button.Empty() {
			return nil
		}
		button.X += bar.X
		button.Y += bar.Y
		return m.openMenuFor(button, m.statusSelectionMenu(screen, rows, true))
	}
	return m.applyStatusSelection(screen, rows, selection.Action)
}

func (m *App) statusSelectionMenu(screen *statusoverview.Surface, rows []statusoverview.Item, overflow bool) *ui.ContextMenuState {
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	var items []ui.ContextMenuItem
	for _, button := range screen.SelectionButtons() {
		if overflow {
			if r, ok := screen.SelectionButtonBounds(button.Action); ok && !r.Empty() {
				continue
			}
		} else if button.Action == ui.SelectionClear {
			continue
		}
		label := button.Label
		switch button.Action {
		case statusoverview.CopySummaries:
			label = "Copy summaries"
		case statusoverview.Dismiss:
			label = "Dismiss"
		case ui.SelectionClear:
			label = "Clear selection"
		}
		items = append(items, ui.ContextMenuItem{ID: button.Action, Label: label, Action: func() {
			if owner != m.ws || gen != m.workspaces.switchGen.Load() || !m.workspaceHubShown() || m.hub.screen.Page(m.hub.screen.Active()) != screen {
				return
			}
			if !slices.EqualFunc(rows, screen.MarkedItems(), func(a, b statusoverview.Item) bool { return a.ID == b.ID }) {
				return
			}
			m.runDetachedAsyncCmd(m.applyStatusSelection(screen, rows, button.Action))
		}})
	}
	return ui.QuickMenu(fmt.Sprintf("%d selected", len(rows)), items...)
}

func (m *App) applyStatusSelection(screen *statusoverview.Surface, rows []statusoverview.Item, action string) tea.Cmd {
	switch action {
	case ui.SelectionClear:
		screen.ClearSelection()
		screen.FocusList()
		m.forceFrame()
	case statusoverview.CopySummaries, statusoverview.CopyPaths:
		texts := make([]string, 0, len(rows))
		sep := "\n\n"
		for _, row := range rows {
			if action == statusoverview.CopyPaths {
				if row.FilePath == "" {
					return nil
				}
				sep = "\n"
				texts = append(texts, row.FilePath)
			} else {
				texts = append(texts, statusSummaryText(row))
			}
		}
		m.copyToClipboard(strings.Join(texts, sep))
	case statusoverview.ShowDetails, statusoverview.HideDetails:
		screen.SetExpanded(rows, action == statusoverview.ShowDetails)
		m.forceFrame()
	case statusoverview.MarkRead, statusoverview.MarkUnread, statusoverview.Dismiss:
		if screen != m.hub.notices || m.ws == nil {
			return nil
		}
		for _, row := range rows {
			if action == statusoverview.Dismiss {
				m.ws.Status().Dismiss(row.NotificationID)
			} else {
				m.ws.Status().MarkRead(row.NotificationID, action == statusoverview.MarkRead)
			}
		}
		m.syncStatusOverview()
	}
	return nil
}

func (m *App) statusItemMenu(item statusoverview.Item) *ui.ContextMenuState {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	isCurrent := func() bool { return m.ws == owner && m.workspaces.switchGen.Load() == generation }
	navigate := func(action string) func() {
		return func() {
			if isCurrent() {
				m.runDetachedAsyncCmd(m.handleStatusOverviewNavigate(statusoverview.NavigateMsg{Item: item, Action: action}))
			}
		}
	}
	menuItems := make([]ui.ContextMenuItem, 0, len(item.Actions)+2)
	if item.PrimaryEnabled && item.PrimaryAction != "" {
		menuItems = append(menuItems, ui.ContextMenuItem{Label: item.PrimaryLabel, Action: navigate(item.PrimaryAction)})
	}
	if id, ok := strings.CutPrefix(item.ID, "agent:"); ok {
		if rename := m.liveRenameItem(id); rename.Action != nil {
			menuItems = append(menuItems, rename)
		}
	}
	menuItems = append(menuItems, ui.ContextMenuItem{Label: "Copy summary", Action: func() { m.copyToClipboard(statusSummaryText(item)) }})
	if item.NotificationID != "" {
		id := item.NotificationID
		read := !item.NotificationUnread
		label := "Mark read"
		if read {
			label = "Mark unread"
		}
		menuItems = append(menuItems,
			ui.ContextMenuItem{Label: label, Action: func() {
				if isCurrent() {
					owner.Status().MarkRead(id, !read)
					m.syncStatusOverview()
				}
			}},
			ui.ContextMenuItem{Label: "Dismiss", Action: func() {
				if isCurrent() {
					owner.Status().Dismiss(id)
					m.syncStatusOverview()
				}
			}},
		)
	}
	for _, statusAction := range item.Actions {
		action := statusAction
		menuItems = append(menuItems, ui.ContextMenuItem{
			Label: action.Label, Disabled: !action.Enabled, Detail: action.Reason,
			Action: navigate(action.ID),
		})
	}
	return &ui.ContextMenuState{
		Title: item.Label, Sections: []ui.ContextMenuSection{{Items: menuItems}},
	}
}

func (m *App) statusRowMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if m.terminals.dock == nil {
		return nil
	}
	var screens []*statusoverview.Surface
	if m.hub.screen != nil && m.panelShown(termdock.PanelWorkspace) {
		switch m.hub.screen.Active() {
		case workspacehub.TabNotices:
			screens = append(screens, m.hub.notices)
		case workspacehub.TabTabs:
			screens = append(screens, m.hub.tabs)
		}
	}
	for _, screen := range screens {
		if screen == nil {
			continue
		}
		rect, mounted := m.mountedRowRect(screen)
		if !mounted || !rect.Contains(mouse.X, mouse.Y) {
			continue
		}
		list := screen.ListBounds()
		if list.Contains(mouse.X-rect.X, mouse.Y-rect.Y) {
			if item, ok := screen.ItemAtRow(mouse.Y - rect.Y - list.Y); ok {
				return m.statusGroupMenu(screen, item)
			}
		}
	}
	return nil
}

func statusSummaryText(item statusoverview.Item) string {
	var builder strings.Builder
	builder.WriteString(item.Label)
	if item.Summary != "" {
		builder.WriteString("\n")
		builder.WriteString(item.Summary)
	}
	for _, line := range item.Lines {
		if line.Blank {
			builder.WriteString("\n")
			continue
		}
		builder.WriteString("\n")
		if line.Label != "" {
			builder.WriteString(line.Label)
			builder.WriteString(": ")
		}
		builder.WriteString(line.Value)
	}
	return builder.String()
}

func formatAgentState(state statuscenter.AgentStatusSnapshot) string {
	// The row reports the turn lifecycle, not token-by-token transport phases.
	// Keep detailed tool/provider state in the expanded information.
	switch state.Phase {
	case statuscenter.AgentOpening, statuscenter.AgentPreparing, statuscenter.AgentUploading, statuscenter.AgentWaiting, statuscenter.AgentCompacting,
		statuscenter.AgentThinking, statuscenter.AgentResponding, statuscenter.AgentTool, statuscenter.AgentChildren:
		if state.NeedsAction {
			return firstNonempty(state.Detail, "Needs attention")
		}
		label := "Working"
		if !state.StartedAt.IsZero() {
			label += " · " + formatDuration(time.Since(state.StartedAt))
		}
		return label
	}
	label := state.Detail
	if label == "" {
		label = strings.ReplaceAll(string(state.Phase), "_", " ")
	}
	return firstNonempty(label, "Idle")
}

func formatUsageValue(value statuscenter.UsageValue) string {
	if !value.Known {
		return "Not reported"
	}
	label := compactNumber(value.Value)
	switch value.Confidence {
	case statuscenter.ConfidenceEstimated:
		return "~" + label
	case statuscenter.ConfidencePartial:
		return label + " partial"
	case statuscenter.ConfidenceUpperBound:
		return "≤ " + label
	default:
		return label
	}
}

func formatContext(summary statuscenter.UsageSummary) string {
	if !summary.ContextUsed.Known {
		return "Not measured"
	}
	used := preciseUsageValue(summary.ContextUsed)
	if !summary.ContextLimit.Known || summary.ContextLimit.Value <= 0 {
		return used
	}
	percent := float64(summary.ContextUsed.Value) * 100 / float64(summary.ContextLimit.Value)
	return fmt.Sprintf("%s / %s · %.1f%%", used, preciseUsageValue(summary.ContextLimit), percent)
}

func preciseUsageValue(value statuscenter.UsageValue) string {
	if !value.Known {
		return "Not measured"
	}
	prefix := ""
	if value.Confidence == statuscenter.ConfidenceEstimated {
		prefix = "~"
	}
	switch {
	case value.Value >= 1_000_000:
		return fmt.Sprintf("%s%.2fM", prefix, float64(value.Value)/1_000_000)
	case value.Value >= 1_000:
		return fmt.Sprintf("%s%.1fk", prefix, float64(value.Value)/1_000)
	default:
		return prefix + fmt.Sprintf("%d", value.Value)
	}
}

func formatReasoning(summary statuscenter.UsageSummary) string {
	value := formatUsageValue(summary.Reasoning)
	if summary.Reasoning.Known && summary.ReasoningInOut {
		value += " · included in output"
	}
	return value
}

func formatCost(cost statuscenter.CostValue) string {
	if !cost.Known {
		if cost.USD > 0 {
			return fmt.Sprintf("At least $%.4f · Some requests have no price", cost.USD)
		}
		return "Cost unavailable"
	}
	if cost.Confidence == statuscenter.ConfidencePartial {
		return fmt.Sprintf("At least $%.4f · The provider reported part of the cost", cost.USD)
	}
	label := rendering.FormatUsageCost(cost)
	estimated := cost.Confidence == statuscenter.ConfidenceEstimated || strings.Contains(cost.Source, "catalog")
	if estimated && label == "<$0.01" {
		label += " estimated"
	}
	if cost.Source != "" {
		label += " · " + cost.Source
	}
	return label
}

func usageScopeLabel(scope statuscenter.UsageScope) string {
	switch scope {
	case statuscenter.UsageSubtree:
		return "With Children"
	case statuscenter.UsageSession:
		return "Session"
	case statuscenter.UsageAuxiliary:
		return "Auxiliary"
	default:
		return "This Agent"
	}
}

func diagnosticCount(count int, noun string) string {
	if count != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", count, noun)
}

func editorDiagnosticCounts(diags []insight.LSPDiagnostic) (errors, warnings int) {
	for _, diagnostic := range diags {
		switch diagnostic.Severity {
		case insight.DiagError:
			errors++
		case insight.DiagWarning:
			warnings++
		}
	}
	return errors, warnings
}

func ownerNavigation(owner statuscenter.ResourceRef) string {
	switch owner.Kind {
	case statuscenter.ResourceAgent:
		return "agent:" + owner.ID
	case statuscenter.ResourceEditor, statuscenter.ResourceFile:
		return "editor:" + owner.ID
	case statuscenter.ResourceTerminal:
		return "terminal:" + owner.ID
	default:
		return ""
	}
}

func ownerNavigationLabel(owner statuscenter.ResourceRef) string {
	switch owner.Kind {
	case statuscenter.ResourceAgent:
		return "Inspect agent"
	case statuscenter.ResourceEditor, statuscenter.ResourceFile:
		return "Open File"
	case statuscenter.ResourceTerminal:
		return "Focus Terminal"
	default:
		return ""
	}
}

func contextRole(summary statuscenter.UsageSummary) ui.SemanticColor {
	if !summary.ContextUsed.Known || !summary.ContextLimit.Known || summary.ContextLimit.Value <= 0 {
		return ui.ColorMuted
	}
	percent := summary.ContextUsed.Value * 100 / summary.ContextLimit.Value
	if percent >= 95 {
		return ui.ColorError
	}
	if percent >= 80 {
		return ui.ColorWarning
	}
	return ui.ColorFg
}

func diagnosticRole(errors, warnings int) ui.SemanticColor {
	if errors > 0 {
		return ui.ColorError
	}
	if warnings > 0 {
		return ui.ColorWarning
	}
	return ui.ColorMuted
}

func severityRole(severity statuscenter.Severity) ui.SemanticColor {
	switch severity {
	case statuscenter.SeverityCritical, statuscenter.SeverityError:
		return ui.ColorError
	case statuscenter.SeverityWarning:
		return ui.ColorWarning
	default:
		return ui.ColorFg
	}
}

func severityIcon(severity statuscenter.Severity) string {
	switch severity {
	case statuscenter.SeverityCritical, statuscenter.SeverityError:
		return "×"
	case statuscenter.SeverityWarning:
		return "!"
	default:
		return "i"
	}
}

func formatDuration(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	if duration < time.Minute {
		return fmt.Sprintf("%ds", int(duration.Seconds()))
	}
	if duration < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(duration.Minutes()), int(duration.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(duration.Hours()), int(duration.Minutes())%60)
}

// noticeAge is the row's quiet trailing column: a compact age, marked when
// unread or resolved. "Read" is the normal state and is not repeated per row;
// the expanded detail keeps the exact time and read state.
func noticeAge(notice statuscenter.NotificationRecord, now time.Time) string {
	age := ui.RelativeAge(notice.UpdatedAt, now)
	switch {
	case !notice.ResolvedAt.IsZero():
		age = "Resolved · " + age
	case !notice.Read:
		age = "● " + age
	}
	return age
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func compactNumber(value int64) string {
	switch {
	case value >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(value)/1_000_000_000)
	case value >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(value)/1_000_000)
	case value >= 1_000:
		return fmt.Sprintf("%.1fk", float64(value)/1_000)
	default:
		return fmt.Sprintf("%d", value)
	}
}

func mapBool[T any](condition bool, yes, no T) T {
	if condition {
		return yes
	}
	return no
}

// gitPanelHints names the keys of the visible Git tab.
func (m *App) gitPanelHints() []ui.HintSegment {
	if m.showingGitAllChanges() {
		return []ui.HintSegment{ui.ChordSeg("Enter", "open change"), ui.ChordSeg("Alt+A", "current repository"), ui.ChordSeg("Ctrl+R", "refresh")}
	}
	switch m.git.panel.Mode() {
	case gitpanel.ModeHistory:
		return []ui.HintSegment{ui.ChordSeg("/", "search"), ui.ChordSeg("Alt+F", "filters"), ui.ChordSeg("Shift+F10", "row menu"), ui.ChordSeg("Enter", "open commit")}
	case gitpanel.ModeBranches:
		return []ui.HintSegment{ui.ChordSeg("Enter", "branch actions"), ui.ChordSeg("Tab", "next area")}
	case gitpanel.ModeRepositories:
		if host := m.hostFor(gitpanel.ScreenID); host != nil && host.Focused() == gitpanel.RepositoryFilterID {
			return []ui.HintSegment{ui.ChordSeg("↑/↓", "select"), ui.ChordSeg("Enter", "open"), ui.ChordSeg("Esc", "clear"), ui.ChordSeg("Tab", "next area")}
		}
		return []ui.HintSegment{ui.ChordSeg("Enter", "open"), ui.ChordSeg("/", "find"), ui.ChordSeg("Alt+A", "actions"), ui.ChordSeg("Tab", "next area")}
	}
	return []ui.HintSegment{ui.ChordSeg("Space", "check"), ui.ChordSeg("Enter", "review"), ui.ChordSeg("Ctrl+A", "select all"), ui.ChordSeg("Tab", "next area")}
}

// mountedRowRect uses the exact instance: different panels may mount the
// same component ID in separate pane hosts.
func (m *App) mountedRowRect(component ui.Component) (ui.Rect, bool) {
	id := component.ID()
	if m.rootHost != nil && m.rootHost.Component(id) == component {
		return m.rootHost.ScreenRect(id)
	}
	if m.panes.layout != nil {
		for _, window := range m.panes.layout.windows {
			host := window.frame.Host()
			if host.Component(id) != component {
				continue
			}
			r, ok := host.ScreenRect(id)
			x, y := window.fw.Position()
			r.X += x
			r.Y += y
			return r, ok
		}
	}
	return ui.Rect{}, false
}
