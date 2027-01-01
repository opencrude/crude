package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/historyruntime"
	"crude/workspace/pathbrowse"

	"crude/workspace/docsave"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/termstream"
	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/hostterm"
	"crude/tui/perf"
	"crude/tui/rendering"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/boardbrowser"
	"crude/tui/screens/codeactions"
	"crude/tui/screens/confirmation"
	"crude/tui/screens/connectionpopover"
	"crude/tui/screens/decision"
	"crude/tui/screens/diffview"
	"crude/tui/screens/editorchanges"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/screens/findinfiles"
	"crude/tui/screens/inlay"
	"crude/tui/screens/largeview"
	"crude/tui/screens/launcher"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/memorybrowser"
	"crude/tui/screens/navdrawer"
	"crude/tui/screens/navigation"
	"crude/tui/screens/notebookview"
	"crude/tui/screens/operationissue"
	"crude/tui/screens/pdfview"
	"crude/tui/screens/problems"
	"crude/tui/screens/question"
	"crude/tui/screens/sceneview"
	"crude/tui/screens/sessionsettings"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/screens/textoverlay"
	"crude/tui/screens/updatework"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/tui/viewstate"
	"crude/tui/voicecall"
	"crude/tui/window"
	"crude/tui/wm"
	"crude/types/accounting"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
)

func (m *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if raw, ok := msg.(uv.UnknownOscEvent); ok && strings.HasPrefix(string(raw), dropPrefix) {
		return m, m.desktopCommand(m.receiveTerminalDrop(string(raw)))
	}
	if m.outgoingInput(msg) {
		return m, nil
	}
	m.notePress(msg)
	defer m.syncSoftKeyboard(msg)
	if frame, ok := msg.(drawerFrameMsg); ok {
		if frame.screen != m.drawer.screen {
			return m, nil
		}
		m.drawer.framePending = false
		m.advanceDrawer(time.Now())
		m.presentImmediateFrame()
		return m, m.drawer.nextFrame()
	}
	if frame, ok := msg.(sideDragFrameMsg); ok {
		return m, m.advanceSideDrag(frame)
	}
	if frame, ok := msg.(touchMoveFrameMsg); ok {
		return m, m.advanceTouched(frame)
	}
	if frame, ok := msg.(pickScrollMsg); ok {
		return m, m.advancePickScroll(frame)
	}
	if m.stopTouched(msg) {
		return m, nil
	}
	var priorInput tea.Cmd
	switch msg.(type) {
	case tea.BlurMsg, tea.MouseClickMsg:
		priorInput = m.flushTagInput()
		m.editor.abbreviation.cancelRequest()
	case tea.PasteMsg:
		priorInput = tea.Batch(m.flushTagInput(), m.interruptEditorAutomation(true))
	}
	if m.composer.input.MentionActive() {
		recipient := m.activeAgentTabID()
		defer func() {
			_, blurred := msg.(tea.BlurMsg)
			if (blurred || m.focusTarget() != FocusInput || m.activeAgentTabID() != recipient) &&
				m.composer.input.DismissMentions() && m.rootHost != nil {
				m.rootHost.MarkLayout()
			}
		}()
	}
	if reply, ok := msg.(tea.ClipboardMsg); ok {
		m.terminalPasteAnswer(reply)
		return m, nil
	}
	if paste, pasted := msg.(tea.PasteMsg); pasted {
		m.supersedeSSHPaste()
		// One decode for every text owner: composer, fields, editor, terminals.
		msg = tea.PasteMsg{Content: ui.PastedLineBreaks(paste.Content)}
	}
	m.cancelTreeRevealOnInput(msg)
	switch msg.(type) {
	case tea.BlurMsg:
		m.setTerminalBlurred(true)
	case tea.FocusMsg:
		m.setTerminalBlurred(false)
	}
	if _, blurred := msg.(tea.BlurMsg); blurred {
		m.closeEditorGhost()
		m.closeEditorSnippet()
		m.closeSignatureHelp()
		m.closeCompletionPopup()
		m.closeDiagnosticDetail()
		m.clearDiagHoverPopup()
	}
	if _, pasted := msg.(tea.PasteMsg); pasted {
		m.closeCompletionPopup()
	}
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseReleaseMsg, tea.PasteMsg:
		// Record real input before routing it to any surface. Background
		// requests and maintenance wait for this same shell-wide pause.
		m.LastInteractionTime = time.Now()
		m.noteOrigin(msg)
	}
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseReleaseMsg, tea.PasteMsg, tea.FocusMsg:
		// Input and a return to the window are presence.
		m.observeDesktopPresence(time.Now(), true)
	case tea.BlurMsg, TickMsg:
		m.observeDesktopPresence(time.Now(), false)
	}
	m.syncEditorGhost()
	m.syncEditorSnippet()
	defer m.invalidateMessageRegions(msg)
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg, tea.BlurMsg:
		m.setWheelHost(nil)
	}
	m.syncMemoryBrowserLifecycle()
	m.captureToolView()
	previousView := m.activity.toolLayout.Views[m.activity.view.ID()]
	previousEditor := m.logicalEditorFocus()
	previousMode := m.editor.settings.AutoSave
	model, command := m.updateWithPixelMotion(msg)
	if _, moving := msg.(tea.MouseMotionMsg); moving && (m.viewer.measureDropGrid || m.viewer.kittyOffer) {
		command = tea.Batch(command, m.followOutgoing())
	}
	command = tea.Batch(priorInput, command, m.menus.command, m.drawer.nextFrame())
	m.menus.command = nil
	command = tea.Batch(command, m.readEarlierChatOnScroll(msg))
	// A resize can reveal History without a tab action or a new snapshot.
	if m.git.panel != nil && !m.git.log.started && !m.git.log.waiting && m.git.panel.HistoryVisible() && m.gitPanelOpen() {
		command = tea.Batch(command, m.syncGitLog())
	}
	if m.git.panel != nil && m.git.panel.TakeHistoryPageRequest() {
		command = tea.Batch(command, m.readGitLog(true))
	}
	command = tea.Batch(command, m.drainGitCommitDetails(), m.drainGitProjectFolder(), m.drainGitRecovery(), m.drainGitBranchFacts())
	if m.tree.reveal != nil && !m.treeRevealCurrent(m.tree.reveal) {
		m.cancelTreeReveal()
	}
	command = tea.Batch(command, m.settings.drainSurfaceCommands())
	command = tea.Batch(command, m.drainTerminalCommands())
	command = tea.Batch(command, m.continueRemoteWorkspaceSwitch())
	command = tea.Batch(command, m.syncSelectionFormatting())
	command = tea.Batch(command, m.drainLiveEditorCommands())
	command = tea.Batch(command, m.drainEditorSyntaxCommands())
	command = tea.Batch(command, m.drainComparisonGeometry())
	command = tea.Batch(command, m.drainGitChanges())
	command = tea.Batch(command, m.drainGitSyntax())
	command = tea.Batch(command, m.drainComparisonSearch())
	command = tea.Batch(command, m.drainCoreRestartStartup())
	command = tea.Batch(command, m.syncLocalDiffFreshness())
	m.refreshAutomaticSignaturePosition(msg)
	m.syncSignatureHelp()
	m.syncDiagnosticPopups()
	m.syncProblemsEdit()
	m.syncSourcePopovers()
	m.syncSymbolHover()
	command = tea.Batch(command, m.syncPointerTooltip(msg))
	command = tea.Batch(command, m.drainAutomaticSignatureHelp())
	m.syncCodeActions()
	m.syncNavigation()
	if m.find.inFiles != nil || m.find.preview != nil {
		command = tea.Batch(command, m.syncFileSearchPreview())
	}
	m.releaseAbsorbedViews()
	m.syncNavigationHistory()
	m.observePhonePlace()
	command = tea.Batch(command, m.syncCompletion())
	command = tea.Batch(command, m.autoCompletionCmd(time.Now()))
	command = tea.Batch(command, m.syncSuggestion(time.Now()))
	command = tea.Batch(command, m.syncAskSends())
	m.syncPlanDecision()
	command = tea.Batch(command, m.syncInlayHints())
	command = tea.Batch(command, m.syncSemanticTokens())
	command = tea.Batch(command, m.syncOccurrences())
	m.syncEditorGhost()
	m.syncEditorSnippet()
	m.syncMemoryBrowserLifecycle()
	m.closePassedSettings()
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseReleaseMsg:
		m.captureToolView()
		if !reflect.DeepEqual(previousView, m.activity.toolLayout.Views[m.activity.view.ID()]) {
			m.savedViews.version++
		}
	}
	command = tea.Batch(command, m.noteViewMemoryChange())
	m.showNextOperationIssue()
	if previousMode == setting.AutoSaveEditorFocusChange && m.editor.settings.AutoSave == previousMode && previousEditor != nil &&
		previousEditor.IsOpen() && previousEditor != m.logicalEditorFocus() && m.editor.dirtyPromptPath == "" {
		command = tea.Batch(command, m.requestEditorSave(previousEditor, docsave.FocusOut, false))
	}
	m.syncPDFResidency()
	command = tea.Batch(command, m.finishCoreRestartUpdate(), m.syncImageResidency())
	if m.viewer.ready != nil {
		command = tea.Batch(command, m.acceptDesktopWindow())
	}
	return model, m.desktopCommand(command)
}

func (m *App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.placeDesktopDrop(msg) {
		return m, nil
	}
	if notebookview.IsMessage(msg) {
		// Kernel answers and events, pictures and figures of a notebook tab.
		m.applyNotebookMessage(msg)
		return m, nil
	}
	rawKey, _ := msg.(tea.KeyPressMsg)
	msg = ui.NormalizeKeyMsg(msg)
	if key, ok := msg.(tea.KeyPressMsg); ok {
		// Modified Escape is not Back, Cancel, or Stop. Keep it out of
		// every shell control's Escape ladder, but preserve it for a PTY.
		if ui.IsModifiedEscape(key) {
			if m.terminalOwnsKeys() {
				return m.dispatchTerminalKey(key)
			}
			return m, nil
		}
		if prompt := m.editor.reload; prompt != nil {
			if handled, cmd := m.confirmModalInput(editorReloadOverlay, key, false, prompt.activate); handled {
				return m, cmd
			}
		}
		if top := m.overlayHost.Top(); top != nil {
			if top.ID == desktopDropOverlay {
				_, cmd := m.confirmModalInput(top.ID, key, false, m.chooseDesktopDrop)
				return m, cmd
			}
			if activate := m.oneShotConfirms[top.ID]; activate != nil {
				_, cmd := m.confirmModalInput(top.ID, key, false, activate)
				return m, cmd
			}
		}
		if prompt := m.webLink; prompt != nil {
			if handled, cmd := m.confirmModalInput(webLinkOverlay, key, false, prompt.activate); handled {
				return m, cmd
			}
		}
		if prompt := m.editor.diskConflict; prompt != nil {
			if handled, cmd := m.confirmModalInput(diskConflictOverlay, key, false, func(index int) tea.Cmd { return m.resolveDiskConflict(prompt, index) }); handled {
				return m, cmd
			}
		}
		if handled, cmd := m.suggestionConsentInput(key); handled {
			return m, cmd
		}
		if prompt := m.editor.liveConflict; prompt != nil {
			if handled, cmd := m.confirmModalInput(liveConflictOverlay, key, false, func(index int) tea.Cmd { return m.activateLiveConflict(prompt, index) }); handled {
				return m, cmd
			}
		}
		if prompt := m.hub.cleanup; prompt != nil {
			if handled, cmd := m.confirmModalInput(hubCleanupOverlay, key, false, prompt.activate); handled {
				return m, cmd
			}
		}
	}
	if handled, cmd := m.handleUntitledOverwriteInput(msg); handled {
		return m, cmd
	}
	if handled, cmd := m.handleHistorySafetyConfirmInput(msg); handled {
		return m, cmd
	}
	if cmd, handled := m.handleTerminalImageMessage(msg); handled {
		return m, cmd
	}
	if handled, cmd := m.HandleRemoteMessage(msg); handled {
		return m, cmd
	}
	onboardingHandled, onboardingCmd := m.handleOnboardingMessage(msg)
	if onboardingHandled {
		return m, onboardingCmd
	}
	if handled, cmd := m.handleWorkspaceTrustMessage(msg); handled {
		return m, cmd
	}
	projectToolsHandled, projectToolsCmd := m.handleProjectToolsMessage(msg)
	if projectToolsHandled {
		return m, projectToolsCmd
	}
	if handled, cmd := m.handlePreferencePromptInput(msg); handled {
		return m, cmd
	}
	if handled, cmd := m.handleEditorRecoveryBrowserMessage(msg); handled {
		return m, cmd
	}
	if handled, cmd := m.handleWorkspaceSwitchInput(msg); handled {
		return m, cmd
	}
	var cmds []tea.Cmd
	if projectToolsCmd != nil {
		cmds = append(cmds, projectToolsCmd)
	}
	if onboardingCmd != nil {
		cmds = append(cmds, onboardingCmd)
	}
	coalescePresentation := false
	switch msg.(type) {
	case tea.MouseMotionMsg, interactiveFrameMsg, TickMsg:
	case AgentMsg, turnloop.AgentEvent, terminalruntime.ChangedMsg, terminalProjectionMsg, shellport.TerminalFrameMsg, markdownlive.PictureMsg, picturesReadyMsg:
		coalescePresentation = true
	default:
		m.presentImmediateFrame()
	}

	// Any live input makes the following window expected work in the perf
	// sentinel: repaints during interaction are the product working, not a
	// degenerate loop.
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		perf.NoteActivity()
	}

	// Mutations are processed for every message. High-rate pointer/stream/PTY
	// presentation is coalesced by frameGate. Host generations independently
	// retain source damage until a frame actually paints it.

	switch msg := msg.(type) {
	case windowHandoffMsg:
		return m, m.finishDesktopWindow(msg)
	case dragCrossedMsg:
		return m, m.takeOutgoing(msg.drag)
	case dragFinishedMsg:
		return m, m.finishOutgoing(msg)
	case entryFolderOpenedMsg:
		if msg.owner == m.ws && m.workspaces.openingEntry == msg.owner {
			m.workspaces.openingEntry = nil
			if msg.err != nil {
				m.showOperationError("Could not open the folder", msg.err)
			} else {
				m.postEntryNotice("Opened "+m.entryName(m.ws.RootPath())+" as a workspace.", "Your open files and drafts stay here. Workspace settings now apply.", false)
			}
		}
		return m, nil
	case editorSnippetChoiceMsg:
		m.handleSnippetChoice(msg)
		return m, nil
	case editor.SelectionNoticeMsg:
		m.Feedback.NotifyInfo(msg.Message)
		return m, nil
	case editor.FormatSelectionMsg:
		if m.EditorState != nil && m.EditorState.Editor == msg.Editor && msg.Editor.ActionToken() == msg.Token {
			return m, m.requestSelectionFormat(msg.Editor)
		}
		return m, nil
	case selectionFormatResult:
		m.applySelectionFormatting(msg)
		return m, nil
	case editor.IndentationMenuMsg:
		if msg.Editor == m.EditorState.Editor {
			return m, m.openIndentationMenu(msg.Editor)
		}
		return m, nil
	case editorConfigResult:
		m.applyEditorConfiguration(msg)
		return m, nil
	case fileLanguageSavedMsg:
		m.applyFileLanguageSaved(msg)
		return m, nil
	case editor.RowsReadyMsg:
		msg.Apply()
		m.invalidatePreparedEditor(msg.Editor())
		return m, nil
	case tagKeyResult:
		return m, m.finishTagKey(msg.work, msg.item)
	case templateLookupResult:
		return m, m.applyTemplateLookup(msg)
	case templateInsertionResult:
		return m, m.applyTemplateInsertion(msg)
	case abbreviationResult:
		return m, m.applyAbbreviation(msg)
	case editor.SyntaxReadyMsg:
		m.applyEditorSyntax(msg)
		return m, nil
	case diffview.SearchReadyMsg:
		m.applyComparisonSearch(msg)
		return m, nil
	case comparisonGeometryMsg:
		m.applyComparisonGeometry(msg)
		return m, nil
	case shellport.ControlRequestMsg:
		return m, m.handleShellControl(msg)
	case coreRestartResultMsg:
		return m, m.applyCoreRestartResult(msg)
	case coreRestartPollMsg:
		return m, m.pollCoreRestart(msg)
	case shellControlDoneMsg:
		return m, m.finishShellControl(msg)
	case diagnosticControlDoneMsg:
		return m, m.finishDiagnosticControl(msg)
	case shellControlReplyMsg:
		if msg.err != nil {
			m.ws.Logger().Warn("CONTROL", "reply_failed", "error", msg.err.Error())
		}
		return m, nil
	case clientTreeDirectoryMsg:
		return m, m.applyClientTreeDirectory(msg)
	case treeReadsDueMsg:
		if m.Tree == nil || msg.reads != m.tree.reads || m.asyncIOStopped.Load() {
			return m, nil
		}
		return m, msg.reads.woke(msg.at, time.Now())
	case filetree.TreeRefreshMsg:
		if m.Tree == nil || msg.Model != m.Tree.Model {
			return m, nil
		}
		return m, tea.Batch(m.refreshTreeSearch([]coreprotocol.FileChange{{Resync: true}}), m.treeReader().want(nil, time.Now()))
	case treeSearchDueMsg:
		return m, m.rescanTreeSearch(msg)
	case treeMutationMsg:
		return m, m.applyTreeMutation(msg)
	case treeRevealDirectoryDone:
		return m, m.finishUserTreeReveal(msg)
	case shellport.ClientFilesChangedMsg:
		if msg.Owner == m.ws {
			return m, tea.Batch(m.applyCoreFileChanges(msg.Changes), m.reloadCoreModelFiles(msg.Changes))
		}
		return m, nil
	case clientProjectReplaceMsg:
		return m, m.applyClientProjectReplace(msg)
	case projectReplaceActionMsg:
		return m, m.handleProjectReplaceAction(msg)
	case projectReplaceAppliedMsg:
		return m, m.handleProjectReplaceApplied(msg)
	case liveEditorResult:
		m.applyLiveEditorResult(msg)
		return m, nil
	case untitledOverwritePrepared:
		m.applyUntitledOverwritePrepared(msg)
		return m, nil
	case untitledOverwriteResult:
		return m, m.applyUntitledOverwriteResult(msg)
	case liveConflictMsg:
		return m, m.applyLiveConflict(msg)
	case gitMessageEditorMsg:
		return m, m.applyGitMessageEditor(msg)
	case gitMergeDecisionMsg:
		return m, m.applyGitMergeDecision(msg)
	case gitConflictLoadedMsg:
		return m, m.applyGitConflictLoaded(msg)
	case gitConflictSavedMsg:
		return m, m.applyGitConflictSaved(msg)
	case editorRecoveryClearedMsg:
		m.applyEditorRecoveryCleared(msg)
		return m, nil
	case shellport.LiveDocumentsChangedMsg:
		return m, m.applyDocumentTopic(msg)
	case shellport.DocumentInsightMsg:
		m.applyDocumentInsight(msg)
		return m, nil
	case shellport.ReplicaChangesMsg:
		return m, m.applyReplicaChanges(msg)
	case initialChatProjectionReadyMsg:
		m.installInitialChatProjection(msg)
		return m, nil
	case earlierChatPageMsg:
		return m, m.installEarlierChat(msg)
	case lastChatTextMsg:
		m.applyLastChatText(msg)
		return m, nil
	case incognitoMsg:
		m.applyIncognito(msg)
		return m, nil
	case sessionClearPreviewMsg:
		m.showSessionClearPreview(msg)
		return m, nil
	case sessionClearedMsg:
		return m, m.applySessionCleared(msg)
	case remotePromptHistoryMsg:
		m.applyRemotePromptHistory(msg)
		return m, nil
	case perfSnapshotMsg:
		m.applyPerfSnapshot(msg)
		return m, nil
	case foreignSessionsMsg:
		m.applyForeignSessions(msg)
		return m, nil
	case menuModelsMsg:
		m.applyMenuModels(msg)
		return m, nil
	case ownProgramMsg:
		m.applyOwnProgram(msg)
		return m, nil
	case shellport.ErrandPolicyChangedMsg:
		if msg.Owner == m.ws {
			m.applySuggestionSettings(m.ws.LoadAppSettings().Prediction)
			m.forceFrame()
		}
		return m, nil
	case shellport.SettingsChangedMsg:
		m.syncHeaderUsage()
		effective := m.ws.LoadAppSettings()
		m.applyGitRepositoryMappings(effective.Git.Excluded)
		m.applySettingsPalette(effective)
		m.applyEditorSettings(effective.Editor)
		m.applySuggestionSettings(effective.Prediction)
		m.applyReadingSettings(effective)
		m.applySettingsShellInventory(effective)
		m.refreshSettingsAccounts(nil, effective.Accounts)
		m.refreshCleanSettings(nil)
		treeCmd := m.applyTreeHiddenSetting()
		// Auto Review may have been turned on or off: waiting confirmations
		// show or hide the choice that opens it.
		m.openNextAgentPrompt()
		if m.errand.ensureFailed {
			// Errand may have waited for an account or model. A settings
			// change is the user's chance to provide it.
			m.requestWorkspaceErrandEnsure()
		}
		// Desktop notifications may have been turned on, off or narrowed.
		m.reportDesktopPresence()
		return m, tea.Batch(treeCmd, m.syncDesktopNotice())
	case shellport.ReplicaFailureMsg:
		if msg.Owner == m.ws {
			if msg.Reloaded {
				// The replica reloads core state itself. A rejected update is a
				// protocol defect to diagnose, not a decision for the user.
				m.ws.Logger().Error("REMOTE", "replica_update_rejected", "operation", msg.Operation, "error", msg.Error)
			} else {
				m.showOperationFailure(msg.Operation+" failed", msg.Error)
			}
		}
		return m, nil
	case remoteWorkspaceReadyMsg:
		return m, m.applyRemoteWorkspace(msg)
	case planModeResultMsg:
		return m, m.applyPlanModeResult(msg)
	case planEvidenceReadMsg:
		m.applyPlanEvidenceRead(msg)
		return m, nil
	case planRevisionOpenedMsg:
		return m, m.applyPlanRevisionOpened(msg)
	case planCommentEditedMsg:
		return m, m.applyPlanCommentEdited(msg)
	case planSettledMsg:
		return m, m.applyPlanSettled(msg)
	case editor.ReviewCommentActivatedMsg:
		return m, m.editPlanComment(msg.Editor, msg.ID)
	case loopActionResultMsg:
		m.applyLoopActionResult(msg)
		return m, nil
	case goalActionResultMsg:
		m.applyGoalActionResult(msg)
		return m, nil
	case localSessionPreparedMsg:
		return m, m.openLocalSession(msg)
	case remoteSessionReadyMsg:
		cmd := m.applyRemoteSession(msg)
		return m, tea.Batch(cmd, m.continueStartupRestore())
	case agentSessionsMsg:
		return m, m.applyAgentSessions(msg)
	case unusedAgentClosedMsg:
		m.applyUnusedAgentClose(msg)
		return m, nil
	case askReferenceMsg:
		return m, m.applyAskReference(msg)
	case statuscenter.OperationIssueMsg:
		m.presentOperationIssue(msg.Issue)
		return m, nil
	case turnloop.AgentEvent:
		return m, m.handleAgentEnvelope(msg)
	case statuscenter.ResumeStartupMsg:
		return m, m.launcherResumeSession(msg.SessionID, nil)
	case statuscenter.RestoreStartupMsg:
		m.sessions.restoreQueue = append([]string(nil), msg.SessionIDs...)
		m.sessions.restoreGen = m.workspaces.switchGen.Load()
		return m, m.continueStartupRestore()
	case operationissue.ActionMsg:
		return m, m.handleOperationIssueAction(msg)
	case repairConfigLoadedMsg:
		return m, m.applyRepairConfigLoaded(msg)
	case pastedTextStoredMsg:
		m.applyPastedText(msg)
	case attachmentRenamedMsg:
		m.applyAttachmentRename(msg)
	case agentRenamedMsg:
		m.applyAgentRename(msg)
	case paneImageLoadedMsg:
		m.applyPaneImageLoaded(msg)
	case markdownview.RenderedMsg:
		m.applyMarkdownRendered(msg)
	case markdownlive.PictureMsg:
		m.applyLivePicture(msg)
	case largeview.Msg:
		return m, m.applyLargeMsg(msg)
	case sceneview.FrameMsg:
		if !m.applyNotebookFrame(msg) {
			m.applySceneFrame(msg)
		}
	case pdfview.NoteResult:
		if m.images.pictures.pdfs.ApplyNotes(msg) {
			m.rootHost.MarkLayout()
			m.forceFrame()
		}
		return m, nil
	case pdfview.Msg:
		return m, m.applyPDFMsg(msg)
	case pdfReloadDueMsg:
		m.startPDFReload(msg)
	case modelReloadDueMsg:
		return m, m.startModelReload(msg)
	case modelReloadedMsg:
		m.applyModelReloaded(msg)
	case picturesReadyMsg:
		m.applyPicturesReady(msg)
	case perfReportSavedMsg:
		return m, m.applyPerfReportSaved(msg)
	case attachmentWindowLoadedMsg:
		m.applyAttachmentWindow(msg)
	case desktopPathOpenedMsg:
		m.applyDesktopPathOpened(msg)
	case statusHydrateErrMsg:
		m.notifyStatus(statuscenter.SeverityWarning, "status", "Notification history unavailable", msg.Err.Error(), statuscenter.ResourceRef{Kind: statuscenter.ResourceWorkspace, ID: m.ws.RootPath()})
		return m, nil
	case workspace.StatusCenterHydratedMsg:
		m.syncWorkspacePanels()
		return m, tea.Batch(m.observeDesktopStatus(time.Now()), m.syncUpdate())
	case updateActionMsg:
		return m, m.applyUpdateAction(msg)
	case diagnosticsReportSavedMsg:
		return m, m.applyDiagnosticsReportSaved(msg)
	case bugFilesReadMsg:
		m.applyBugReportFiles(msg)
	case bugReportOpenedMsg:
		return m, m.applyBugReportOpened(msg)
	case updateRestartRecheckMsg:
		return m, m.syncUpdate()
	case updateWorkTickMsg:
		return m, m.applyUpdateWorkTick(msg)
	case updatework.ActionMsg:
		return m, m.handleUpdateWorkAction(msg)
	case shellport.PresenceChangedMsg:
		return m, m.applyDesktopElection(msg)
	case hostterm.ViewerMsg:
		m.setTouch(msg.Touch)
		return m, nil
	case hostterm.GestureMsg:
		if msg.Name == termstream.GestureBack {
			return m, m.deviceBack()
		}
		return m, m.handleGesture(msg)
	case hostterm.KeyboardMsg:
		m.setViewerKeyboard(msg.Shown)
		return m, nil
	case hostterm.RunOnMsg:
		m.refreshRunOn()
		return m, nil
	case hostterm.RoundTripMsg:
		return m, nil // the next frame reads it (connectionHealth)
	case navdrawer.ActionMsg:
		return m, m.runDrawerChoice(msg)
	case navdrawer.CloseMsg:
		if msg.Target == m.drawer.screen {
			m.closeNavigationDrawer()
		}
		return m, nil
	case desktopNoticeEventMsg:
		return m, m.applyDesktopNoticeEvent(msg)
	case desktopNoticeSettleMsg:
		m.flushDesktopNotice(msg, time.Now())
		return m, nil
	case agentResultFeedbackMsg:
		m.handleAgentResultFeedback(msg)
		return m, nil
	case statusoverview.NavigateMsg:
		return m, m.handleStatusOverviewNavigate(msg)
	case problems.OpenMsg:
		m.openProblem(msg)
		return m, nil
	case problems.ActionMsg:
		if msg.Action == problems.RefreshAction {
			return m, m.refreshProblems()
		}
		return m, m.handleStatusOverviewNavigate(statusoverview.NavigateMsg{Action: msg.Action})
	case statusoverview.MoreMsg:
		if msg.Target == nil {
			return m, nil
		}
		base, ok := m.mountedRowRect(msg.Target)
		if !ok {
			return m, nil
		}
		rect := msg.Target.ListBounds()
		rect.X += base.X
		rect.Y += base.Y
		return m, m.openRowMenu(rect, func(y int) bool { row, ok := msg.Target.ItemAtRow(y); return ok && row.ID == msg.Item.ID }, m.statusGroupMenu(msg.Target, msg.Item))
	case boardbrowser.RowMenuMsg:
		if msg.Target == nil || msg.Target != m.boardBrowser {
			return m, nil
		}
		rect, _ := m.mountedRowRect(msg.Target.RowTable())
		return m, m.openRowMenu(rect, func(y int) bool { row, ok := msg.Target.RowMenuAt(y); return ok && row.ID == msg.ID }, m.boardRowMenu(msg))
	case memorybrowser.RowMenuMsg:
		if msg.Target == nil || msg.Target != m.memoryBrowser {
			return m, nil
		}
		rect, _ := m.screenRectOf(msg.Target.CollectionID())
		return m, m.openRowMenu(rect, func(y int) bool { row, ok := msg.Target.RowMenuAt(y); return ok && row.ID == msg.ID }, m.memoryRowMenu(msg))
	case statusoverview.OpenMsg:
		return m, m.openStatusItem(msg)
	case statusoverview.MarkReadMsg:
		if m.ws != nil && m.ws.Status() != nil {
			m.ws.Status().MarkRead(msg.ID, true)
			m.syncStatusOverview()
		}
		return m, nil
	case statusoverview.CloseMsg:
		if m.overlayHost != nil {
			m.overlayHost.Close(ui.OverlayPromptHistory)
		}
		return m, nil
	case connectionpopover.ActionMsg:
		return m, m.handleConnectionHealthAction(msg)
	case persistentModelsMsg:
		m.applyPersistentModels(msg)
		return m, nil
	case agentChoiceMsg:
		m.applyAgentChoice(msg)
		return m, nil
	case shellheader.ActionMsg:
		switch msg.Action {
		case sessionSkills, shellheader.UsageAction, shellheader.CostAction, shellheader.AccessAction, shellheader.AgentAction, shellheader.AccountAction, shellheader.ModelAction, shellheader.EffortAction:
			return m, m.openAgentSelector(msg)
		case agentrail.ActionDetails:
			return m, m.toggleDetails(false)
		case "details.back":
			m.closeDetails()
		case "navigation.open":
			m.openNavigationMenu()
		case "navigation.back":
			m.leaveCompactNavigator()
		case "phone.chats":
			return m, m.showPhoneList(activityAgents)
		case "phone.files":
			return m, m.showPhoneList(activityFiles)
		case "phone.leave-page":
			return m, m.leavePhonePage()
		case "phone.save":
			return m, m.runCompactAction(msg.Action, msg.TargetID)
		case "phone.tools":
			return m, m.openPhoneFileTools()
		case "phone.review-tools":
			return m, m.openPhoneReviewTools()
		case "phone.settings":
			m.showSettingsNavigation(m.activeSettingsPage())
			return m, nil
		case "phone.session-settings-back":
			return m, m.backInSessionSettings()
		case "phone.panel-back":
			return m, m.backInPhonePanel()
		case termdock.ActionNew:
			return m, m.openNewTerminal()
		case "phone.terminal-menu":
			m.openTerminalControlMenu(m.terminals.dock.ActiveID())
			return m, nil
		case "phone.page-menu":
			return m, m.openPhonePageMenu()
		case "phone.settings-menu":
			return m, m.openPhoneSettingsMenu()
		case "phone.incognito":
			m.Feedback.NotifyInfo(incognitoNotice) // the app bar mask explains itself
		case shellheader.ConnectionAction, shellheader.ConnectionSignalAction:
			m.openConnectionHover(msg.Action)
		case "remotes":
			return m, m.OpenRemotes()
		case "panes":
			return m, m.openMainPaneMenu()
		case "nav.back", "nav.forward":
			return m, m.navigateHistory(msg.Action == "nav.back")
		case "notifications":
			return m, m.showWorkspacePage(workspacehub.TabNotices)
		case "agent.details":
			if id, ok := strings.CutPrefix(msg.TargetID, "agent:"); ok && id == m.activeAgentTabID() {
				return m, m.showAgentDetails(id)
			}
		case "terminal-controls":
			if _, _, current := m.activeHeaderContext(); current == msg.TargetID {
				if id, ok := strings.CutPrefix(current, "terminal:"); ok {
					return m, m.openMenuFor(m.headerActionRect(msg.Action), m.terminalContextMenu(id))
				}
			}
		case "viewer-position":
			if _, _, current := m.activeHeaderContext(); current != msg.TargetID {
				return m, nil
			}
			if pdf := m.activePDFView(); pdf != nil {
				pdf.AskPage()
				m.unfocus()
				m.rootHost.MarkLayout()
			} else if m.activeLargeView() != nil {
				m.openGoToLine()
			}
		case "editor-position", "editor-problems", "editor-blame":
			if ed := m.EditorState.Editor; ed != nil && msg.TargetID == "editor:"+m.EditorState.ActiveView {
				switch msg.Action {
				case "editor-position":
					cmd, _ := m.runEditorContextAction("edit.gotoLine")
					return m, cmd
				case "editor-problems":
					m.toggleWorkspacePanel(termdock.PanelProblems)
				case "editor-blame":
					if blame, ok := ed.BlameAtLine(ed.CursorLine()); ok && !blame.Uncommitted && blame.Hash != "" {
						copyCommit := m.copyBlameCommitItem(blame.Hash)
						copyCommit.Detail = blame.Hash
						return m, m.openMenuFor(m.headerActionRect(msg.Action), ui.QuickMenu(ed.CursorBlameSummary(), copyCommit))
					}
				}
			}
		case "editor-indentation":
			if m.EditorState.Editor != nil && msg.TargetID == "editor:"+m.EditorState.ActiveView {
				return m, m.openIndentationMenu(m.EditorState.Editor)
			}
		case "editor-encoding":
			if m.EditorState.Editor != nil && msg.TargetID == "editor:"+m.EditorState.ActiveView {
				return m, m.openEncodingMenu(m.EditorState.Editor)
			}
		case "editor-language":
			if m.EditorState.Editor != nil && msg.TargetID == "editor:"+m.EditorState.ActiveView {
				return m, m.openFileLanguageMenu(m.EditorState.Editor)
			}
		case "git":
			return m, m.toggleGitPanel()
		case "goal":
			return m, m.goalCommand(strings.TrimPrefix(msg.TargetID, "agent:"), "")
		case "loops":
			return m, m.loopCommand(strings.TrimPrefix(msg.TargetID, "agent:"), "")
		case "git-branch":
			return m, m.openBranchSwitcher()
		case "git-changes":
			return m, m.openGitChangesWindow()
		case "git-outgoing", "git-incoming":
			return m, m.showGitUnsynced(msg.Action == "git-incoming")
		case "workspace-path":
			return m, m.openWorkspacePathSwitcher()
		}
		return m, nil
	case suggestionWakeMsg:
		return m, nil
	case finishChangeMsg:
		return m, tea.Batch(m.applyFinishChange(msg)...)
	case suggestionResultMsg:
		m.applySuggestionResult(msg)
		return m, nil
	case suggestionStatusMsg:
		m.applySuggestionStatus(msg)
		return m, nil
	case shellfooter.ActionMsg:
		if m.phoneChrome() && m.details.open {
			m.closeDetails()
		}
		switch msg.Action {
		case voiceTalkAction:
			if msg.TargetID == m.voiceTarget() && m.voice.manual {
				return m, m.pressVoice(msg.Action)
			}
			return m, m.runCompactAction(msg.Action, msg.TargetID)
		case voiceTurnsAction:
			if msg.TargetID == m.voiceTarget() {
				return m, m.switchVoiceTurns()
			}
		case voiceFooterAction, voiceTurnAction:
			if msg.TargetID == m.voiceTarget() {
				if msg.Action == voiceFooterAction {
					m.stopVoice()
				} else if m.voice.manual {
					m.voice.post((*voicecall.Call).EndTurn)
				}
			}
		case "phone.files":
			return m, m.showPhoneList(activityFiles)
		case "phone.chats", "phone.agents":
			return m, m.showPhoneList(activityAgents)
		case "phone.edit", "phone.save", "phone.send", "phone.stop":
			return m, m.runCompactAction(msg.Action, msg.TargetID)
		case settingsFieldHelpAction:
			if page := m.settingsInputPage(); page != nil && string(page.ID()) == msg.TargetID {
				m.openSettingsFieldHelp(msg.Detail)
			}
		case "workspace":
			m.toggleWorkspacePanel(termdock.PanelWorkspace)
		case "workspace.notices":
			return m, m.showWorkspacePage(workspacehub.TabNotices)
		case "workspace.jobs":
			return m, m.showWorkspacePage(workspacehub.TabJobs)
		case "workspace.tools":
			return m, m.showWorkspacePage(workspacehub.TabTools)
		case "problems":
			m.toggleWorkspacePanel(termdock.PanelProblems)
		case readerGuestAction:
			return m, m.visitGuest(nil)
		case problemsChecksAction:
			m.openProblemChecks()
		case "terminals":
			m.toggleWorkspacePanel(termdock.PanelTerminal)
		case "git":
			return m, m.toggleGitPanel()
		case "performance":
			return m, m.togglePerformancePanel()
		case "footer-more":
			m.openFooterMenu()
		case updateFooterAction:
			return m, m.runUpdateAction(msg.TargetID)
		}
		return m, nil
	case interactiveFrameMsg:
		m.handleInteractiveFrame(msg)
		return m, nil
	case tea.WindowSizeMsg:
		initialSize := m.width == 0 || m.height == 0
		if logger := m.ws.Logger(); logger != nil {
			logger.Debug("UI", "resize", "width", msg.Width, "height", msg.Height)
		}
		m.width = msg.Width
		m.height = msg.Height
		m.viewer.screen.Resize(msg.Width, msg.Height, m.viewer.keyboard.Shown())
		if d := m.viewer.drop; d != nil && !d.placing {
			m.reviewDesktopDrop(d)
		}
		if m.compositor != nil {
			m.compositor.Resize(msg.Width, msg.Height)
		}
		if m.windowManager != nil {
			m.windowManager.ConstrainViewport(msg.Width, msg.Height)
			// A constrained menu keeps its preferred size. Refit it at its
			// anchor when the shell grows, without rebuilding its filter.
			if m.LastContextMenu != nil {
				m.fitContextMenuResults(0)
			}
			m.refreshUsageMenu()
			m.dockPhoneWindows()
			m.presentPhoneSheets()
		}
		if initialSize && m.ActiveSession != nil {
			if err := m.ActiveSessionConnectionIssue(); err != nil {
				m.showAccountRecovery(m.ActiveSession.SessionID, err.Error())
			}
		}
		if initialSize {
			for _, issue := range m.ws.TakeStartupIssues() {
				m.presentOperationIssue(issue)
			}
		}
		m.checkInitialWorkspaceTrust()
		// The shell surface is resized on the next View() frame by
		// renderShellToSurface (single full-screen surface).
		if !m.terminals.images.started {
			return m, m.probeTerminalImages()
		}
		return m, tea.Raw(terminalImageSizeQuery())

	case tea.TerminalWidthProfileMsg:
		m.applyTerminalWidthProfile(msg)
		if msg.Changed {
			m.refreshUsageMenu()
		}
	case tea.ModeReportMsg:
		m.handleHostBidiReport(msg)
	case tea.TerminalVersionMsg:
		m.handleTerminalVersion(msg)
	case docsave.Due:
		return m, m.handleAutosaveDue(msg)
	case editorSaveResultMsg:
		return m, m.handleEditorSaveResult(msg)
	case editorFormatOnlyResultMsg:
		m.handleEditorFormatOnlyResult(msg)
		return m, nil
	case projectFormatResultMsg:
		m.handleProjectFormatResult(msg)
		return m, nil
	case editorFormatResultMsg:
		return m, m.handleEditorFormatResult(msg)
	case localDiskResolvedMsg:
		return m, m.applyLocalDiskResolved(msg)
	case editorDiskResultMsg:
		m.applyEditorDisk(msg)
		return m, nil
	case diskNoticeFlushMsg:
		m.flushDiskNotices(msg)
		return m, nil
	case editor.NavigateAtMsg:
		return m, m.navigateAt(msg)
	case editor.BlameClick:
		return m, m.openBlameCommit(msg)
	case editorGitResolvedMsg:
		return m, m.applyEditorGitResolved(msg)
	case editor.InspectChangeMsg:
		if msg.Editor.IsOpen() && msg.Editor.Revision() == msg.Revision {
			m.inspectEditorChange(msg.Editor, msg.Line)
		}
		return m, nil
	case editorchanges.RevertMsg:
		m.revertEditorChange(msg.Target)
		return m, nil
	case editorchanges.CopyMsg:
		m.copyEditorChange(msg.Target)
		return m, nil
	case editorchanges.NavigateMsg:
		m.navigateEditorChanges(msg)
		return m, nil
	case localDiffPreparedMsg:
		m.applyLocalDiffPrepared(msg)
		return m, nil
	case localDiffRefreshMsg:
		return m, m.applyLocalDiffRefresh(msg)
	case tea.BlurMsg:
		m.cancelPointerCaptures()
		if m.editor.settings.AutoSave == setting.AutoSaveTerminalFocusLoss && m.editor.dirtyPromptPath == "" {
			var saves []tea.Cmd
			for _, tab := range m.EditorState.Tabs {
				if tab != nil && tab.Editor != nil && tab.Editor.Modified() {
					saves = append(saves, m.requestEditorSave(tab.Editor, docsave.FocusOut, false))
				}
			}
			return m, tea.Batch(saves...)
		}
		return m, nil

	case TickMsg:
		model, cmd := func() (tea.Model, tea.Cmd) { _ = msg; return m.handleTick() }()
		return model, tea.Batch(cmd, onboardingCmd, projectToolsCmd)
	case editor.PointerScrollMsg:
		return m, m.deliverPointerScroll(msg)

	case tea.KeyboardEnhancementsMsg:
		// Shortcut captions name the chord this terminal delivers; the answer
		// to the keyboard query can arrive after the first frame.
		ui.NoteKeyboardEnhancements(msg)
		return m, nil

	case tooltipDueMsg:
		m.handleTooltipDue(msg)
		return m, nil

	case tea.KeyPressMsg:
		return m.dispatchKeyPress(m.keyWithSymbolFallback(msg, ui.SymbolShortcutFallback(rawKey)))

	case tea.PasteMsg:
		if m.offerDesktopPaths(msg) {
			return m, nil
		}
		return m.dispatchPasteMsg(msg)

	case tea.MouseClickMsg:
		if logger := m.ws.Logger(); logger != nil {
			logger.Debug("UI", "mouse", "click", "x", msg.X, "y", msg.Y, "button", fmt.Sprintf("%d", msg.Button))
		}
		if m.settingsPromptOnTop() && msg.Button == tea.MouseRight {
			return m, nil
		}
		if m.focusedPopup() == nil {
			if cmd, ok := m.handleNavigationMouse(msg); ok {
				return m, cmd
			}
		}
		return m.dispatchMouseClick(msg)

	case tea.MouseWheelMsg:
		if m.settingsPromptOnTop() {
			return m, nil
		}
		if logger := m.ws.Logger(); logger != nil {
			logger.Debug("UI", "mouse", "wheel", "x", msg.X, "y", msg.Y, "button", fmt.Sprintf("%d", msg.Button))
		}
		return m.dispatchMouseWheel(msg)

	case tea.MouseMotionMsg:
		if m.settingsPromptOnTop() && m.windowManager != nil && !m.windowManager.IsDragging() {
			if prompt := m.overlayHost.Window(ui.OverlaySettingsPrompt); prompt != nil && !prompt.ContainsPoint(msg.Mouse().X, msg.Mouse().Y) {
				return m, nil
			}
		}
		model, cmd := m.dispatchMouseMotion(msg)
		return model, tea.Batch(cmd, m.requestCoalescedFrame(time.Now()))

	case tea.MouseReleaseMsg:
		if m.settingsPromptOnTop() && m.windowManager != nil && !m.windowManager.IsDragging() {
			return m, nil
		}
		// Same as MouseMotionMsg: let the release handler set
		// dirty when it actually does something visible.
		if logger := m.ws.Logger(); logger != nil {
			logger.Debug("UI", "mouse", "release", "x", msg.X, "y", msg.Y)
		}
		m.forceFrame()
		return m.dispatchMouseRelease(msg)

	case shellchat.SelectionTickMsg:
		if m.chat.screen != nil && m.rootHost != nil {
			host := m.hostFor(m.chat.screen.ID())
			host.Focus(m.chat.screen.ID())
			res := host.Handle(msg)
			if res.Cmd != nil {
				cmds = append(cmds, res.Cmd)
			}
		}

	}

	cmds = append(cmds, m.handleAppMessages(msg)...)
	if coalescePresentation {
		cmds = append(cmds, m.requestCoalescedFrame(time.Now()))
	}

	return m, tea.Batch(cmds...)
}

// invalidateMessageRegions publishes source mutations to the one damage owner.
// Unknown messages conservatively invalidate the shell. High-rate terminal
// publications and clock updates have bounded, explicit presentation owners;
// scheduling a frame itself is never a source mutation.
func (m *App) invalidateMessageRegions(msg tea.Msg) {
	if m.rootHost == nil || m.shell == nil {
		return
	}
	mark := func(c ui.Component) {
		if c != nil {
			m.rootHost.MarkComponentPaint(c.ID())
		}
	}
	switch msg := msg.(type) {
	case interactiveFrameMsg, workspaceActivityResultMsg, gitRepositoryCatalogMsg, gitRepositoryStatesMsg, markdownlive.PictureMsg:
		return // the result owner marks its changed surfaces
	case tea.KeyPressMsg:
		if m.terminalOwnsKeys() {
			// The focused terminal Host owns selection, blink and prediction
			// paint. Global terminal shortcuts own their layout/overlay damage.
			// Do not convert an admitted PTY key into a full shell repaint.
			return
		}
		m.rootHost.MarkPaint()
	case shellport.TerminalFrameMsg:
		if msg.Err != nil {
			m.rootHost.MarkPaint()
			return
		}
		// A grid publication may also change the tab title. Floating terminal
		// content is independently invalidated by its existing window owner.
		mark(m.shell.termDock)
		if s := m.terminals.screens[msg.ID]; s != nil {
			m.hostFor(s.ID()).MarkComponentPaint(s.ID())
		}
	case terminalProjectionMsg:
		if msg.err != nil {
			m.rootHost.MarkPaint()
			return
		}
		mark(m.shell.termDock)
		if s := m.terminals.screens[msg.command.ID]; s != nil {
			m.hostFor(s.ID()).MarkComponentPaint(s.ID())
		}
	case terminalruntime.ChangedMsg:
		// Only schedules the projection read; the result owns paint damage.
	case TickMsg:
		// Focused text controls (including the file-tree filter) own cursor
		// blink even when their surrounding slot has no clock-driven content.
		m.invalidateClockContent(time.Time(msg))
		mark(m.shell.header)
		mark(m.shell.footer)
		mark(m.shell.activity)
		mark(m.shell.termDock)
		// Agent/workspace lists have clock-driven activity. The file tree has
		// no clock presentation; its async refresh result invalidates normally.
		if m.activity.view != activityFiles {
			mark(m.shell.sidebar)
		}
	default:
		m.rootHost.MarkPaint()
	}
}

func (m *App) handleTick() (tea.Model, tea.Cmd) {
	var diskSyncCmd tea.Cmd
	now := time.Now()
	spinFrame := int(now.UnixMilli())
	m.SpinFrame = spinFrame
	m.noticeSlowSessionStart(now)
	m.drainTreeDeleteProgress()
	m.tickDesktopDrop(now)
	treeDragCmd, changed := m.tree.screen.TickDrag(now)
	if changed {
		m.rootHost.MarkLayout()
		m.forceFrame()
	}
	if large := m.activeLargeView(); large != nil {
		large.CheckDisk(now)
	}
	m.composer.input.SetSpinFrame(spinFrame)
	m.sampleVoiceLevels(now)
	m.tellVoiceWork(now)
	pauseCmd := tea.Batch(m.checkPause(now), m.checkGoodbye(now))
	m.refreshSessionBackgroundJobs(now)
	m.drainLSPDiagnostics()
	m.syncWorkspacePanels()
	m.tickTerminalCursors(now)
	if fw := m.windowManager.Focused(); fw != nil && !m.terminals.blurred {
		if animated, ok := fw.Content.(interface{ NeedsFrame() bool }); ok && animated.NeedsFrame() {
			fw.MarkContentDirty()
		}
	}
	var gitCmd tea.Cmd
	if m.editor.gitDue(now) {
		gitCmd = m.refreshEditorGitCmd()
	}
	// Header Git identity: the file and repository-metadata watchers arm a
	// debounced reconciliation read here, so the branch and change counts follow
	// the repository without the user opening the Git panel.
	var headerGitCmd tea.Cmd
	if m.gitSnapshotReady(now) {
		headerGitCmd = m.startGitSnapshotRead()
	}
	var treeGitCmd tea.Cmd
	const treeGitFallbackInterval = 15 * time.Second
	if m.tree.gitRefreshAt.IsZero() {
		m.tree.gitRefreshAt = now
	} else if now.Sub(m.tree.gitRefreshAt) >= treeGitFallbackInterval &&
		m.Tree != nil && m.Tree.Model != nil {
		// File and repository-metadata watchers are the fast path. This sparse
		// asynchronous reconciliation covers fsnotify overflow/dropped events
		// without polling Git on the update goroutine.
		treeGitCmd = m.Tree.Model.RefreshGitStatus()
		m.tree.gitRefreshAt = now
	}
	m.repaintAnimatingTabs()
	m.liveMotion(true)
	// Advance popup reveal animations (slide-in on open). Returns true while
	// any reveal is mid-flight so the frame keeps repainting until done.
	if m.advanceReveals(time.Now()) {
		if fw := m.windowManager.Focused(); fw != nil {
			fw.MarkContentDirty()
		}
	}
	m.ws.AdvanceAgentState(now)
	for _, n := range m.ws.AgentMgr().AllNodes() {
		if n.State != nil {
			m.syncAgentMessages(n.ID, false)
		}
	}
	m.subPaneProjections.TickAll(spinFrame)
	m.syncAgentWindowTabs()
	var diskCmds []tea.Cmd
	for _, tab := range m.EditorState.Tabs {
		if tab == nil || tab.Editor == nil {
			continue
		}
		if state := m.editor.saves[tab.Editor.BufferID()]; state != nil && state.inFlight {
			continue
		}
		if tab.Editor.DiskChanged() {
			diskCmds = append(diskCmds, m.refreshEditorDiskCmd(tab.Editor))
		}
	}
	diskSyncCmd = tea.Batch(diskCmds...)

	m.syncLanguageServerSettings()
	m.syncAgentStatusInventory()
	m.syncPerfAttention(now)
	perfCmd := tea.Batch(m.requestPerfSnapshot(false), m.pollWorkspaceHub())
	m.tickAgentPrompts(now)
	m.tickSessionDecision()
	m.closeFinishedStopPrompt()
	errandCmd := tea.Batch(m.workspaceErrandTick(now), m.foreignSessionsTick(now))
	activityCmd := m.workspaceActivityCmd(now)
	var launcherCmd tea.Cmd
	if m.capabilityObservationVisible() {
		launcherCmd = m.launcherCapabilitiesCmd(now)
	} else if m.launcher.capabilityCancel != nil {
		m.launcher.capabilityCancel()
		m.launcher.capabilityCancel = nil
		m.launcher.capabilitySequence++
	}

	perf.SentinelTick()
	return m, tea.Batch(m.tickDetails(now), treeDragCmd, diskSyncCmd, gitCmd, headerGitCmd, treeGitCmd, m.tickGitRepositoryCatalog(now), m.tickGitRepositoryStates(now), launcherCmd, perfCmd, errandCmd, activityCmd, pauseCmd, m.headerUsageTick(now), m.readChatAhead(), clockTickCmd(m.nextTickDelay(time.Now())))
}

// wantsFastTick reports whether the 16 ms streaming tick is justified right
// now: an agent/sub-pane is actively streaming, a workspace load is pending,
// or a popup reveal is mid-flight. An idle launcher does NOT qualify; it has no 60 Hz
// animation, and a permanent 16 ms tick there repaints full 160x40 frames
// (roughly a quarter CPU on an idle floating terminal).
func (m *App) wantsFastTick() bool {
	if m.tree.screen.Dragging() {
		return true
	}
	if m.viewer.ahead.busy {
		return true
	}
	// File operations own the footer's progress rule independently of agents.
	// Waiting for disk or the core must not put a visible animation on idle ticks.
	if m.treeDeleteProgress() != "" || m.viewer.drop != nil && (m.viewer.drop.cancel != nil || m.viewer.drop.probing) {
		return true
	}
	if m.headerScreen != nil {
		state := m.connectionHealth().brand
		if state == shellheader.ConnectionConnecting || state == shellheader.ConnectionReconnecting {
			return true
		}
	}
	if m.launcher.screen != nil && (m.launcher.screen.Loading() || m.launcher.screen.SessionStarting()) && m.launcherHostVisible() {
		return true
	}
	if m.activityListLoading() && m.sidebarHostVisible() {
		return true
	}
	// Running and stopping agents repaint at frame rate; an idle session
	// keeps the idle cadence.
	if m.anyAgentAnimating() {
		return true
	}
	// Dragged and settling tabs move, and status glyphs pulse, at frame rate.
	if m.panes.layout.tabsAnimating() || m.panes.layout.tabsPulsing() || m.liveMotion(false) {
		return true
	}
	// Long transcripts settle offscreen history a few milliseconds per frame.
	if m.subPaneProjections.AnyMaterializing() {
		return true
	}
	// Find counts a very long transcript a few milliseconds per frame.
	if m.find.chatFindPending() {
		return true
	}
	// Errand drafting a commit message animates its progress rule.
	if m.git.panel != nil && m.git.panel.Writing() && m.gitPanelOpen() {
		return true
	}
	if m.settingsAnimating() {
		return true
	}
	// A window showing continuous motion moves
	// at frame rate; a caret blink alone keeps the idle cadence.
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			if animated, ok := fw.Content.(ui.Animated); ok && animated.NeedsAnimation() {
				return true
			}
		}
	}
	// Popup reveal animations need the fast tick to render the slide-in.
	return len(m.reveals) > 0
}

func (m *App) handleAppMessages(msg tea.Msg) []tea.Cmd {
	var cmds []tea.Cmd

	if msg, ok := msg.(AgentMsg); ok {
		cmds = append(cmds, m.handleAgentEvent(AgentEventMsg(msg)))
	}

	switch msg := msg.(type) {
	case detailsFileMsg:
		m.applyDetailsFile(msg)
	case detailsChangesMsg:
		m.applyDetailsChanges(msg)
	case detailsHistoryMsg:
		m.applyDetailsHistory(msg)
	case inputAdmissionMsg:
		cmds = append(cmds, m.applyInputAdmission(msg))
	case chatPinnedMsg:
		m.applyChatPinned(msg)
	case treeMovePreview:
		m.confirmTreeMove(msg)
	case treeMoveResult:
		cmds = append(cmds, m.applyTreeMove(msg))
	case treeCopyResultMsg:
		cmds = append(cmds, m.applyTreeCopyResult(msg))
	case treeDeleteResultMsg:
		cmds = append(cmds, m.applyTreeDeleteResult(msg))
	case workspaceDeletePreviewMsg:
		m.applyWorkspaceDeletePreview(msg)
	case workspaceDeleteIntent:
		cmds = append(cmds, m.handleWorkspaceDeleteIntent(msg))
	case workspaceDeleteResultMsg:
		m.applyWorkspaceDeleteResult(msg)
	case sourceControlResultMsg:
		if cmd := m.applySourceControlResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case gitLFSMenuMsg:
		m.applyLFSMenu(msg)
	case gitRepositoryCatalogMsg:
		m.applyGitRepositoryCatalog(msg)
	case gitRepositoryStatesMsg:
		m.applyGitRepositoryStates(msg)
		if m.showingGitAllChanges() {
			cmds = append(cmds, m.tickGitRepositoryStates(time.Now()))
		}
	case gitCommonBranchesMsg:
		m.applyGitCommonBranches(msg)
	case gitGroupPlanMsg:
		m.applyGitGroupPlan(msg)
	case gitSetupResultMsg:
		cmds = append(cmds, m.applyGitSetupResult(msg))
	case gitGroupResultMsg:
		cmds = append(cmds, m.applyGitGroupResult(msg))
	case gitRepositorySelectedMsg:
		cmds = append(cmds, m.applyGitRepositorySelection(msg))
	case gitPushRemotesMsg:
		m.applyGitPushRemotes(msg)
	case gitPushPreviewMsg:
		m.applyGitPushPreview(msg)
	case gitPushConfigMsg:
		m.applyGitPushConfig(msg)
	case gitNewRemoteURLMsg:
		m.promptGitRemoteURL(msg.owner, msg.root, msg.name, true)
	case gitIgnoreMsg:
		m.applyGitIgnorePreview(msg)
	case gitRevisionCheckoutMsg:
		m.applyRevisionCheckout(msg)
	case gitRefListMsg:
		m.applyGitRefList(msg)
	case gitLogResultMsg:
		m.applyGitLogResult(msg)
	case gitBranchFactsMsg:
		m.applyGitBranchFacts(msg)
	case gitUnsyncedMsg:
		cmds = append(cmds, m.applyGitUnsynced(msg))
	case gitPullsMsg:
		m.applyGitPulls(msg)
	case gitLogAuthorsMsg:
		m.applyGitLogAuthors(msg)
	case gitProjectFolderMsg:
		m.applyGitProjectFolder(msg)
		return nil
	case gitCommitDetailsMsg:
		cmds = append(cmds, m.applyGitCommitDetails(msg))
	case gitCommitRefsMsg:
		m.applyGitCommitRefs(msg)
	case gitPatchReadMsg:
		m.applyGitPatchRead(msg)
	case gitSimpleConflictsMsg:
		cmds = append(cmds, m.applyGitSimpleConflicts(msg))
	case gitHelpReply:
		m.applyGitHelp(msg)
	case gitSearchResult:
		m.applyGitSearch(msg)
	case gitRecoveryPage:
		m.applyGitRecovery(msg)
	case gitFormatResult:
		cmds = append(cmds, m.applyGitFormat(msg))
	case gitReadMsg:
		cmds = append(cmds, m.applyGitRead(msg))
	case gitCommitActionPreviewMsg:
		cmds = append(cmds, m.applyGitCommitActionPreview(msg))
	case gitCommitWorkflowMsg:
		m.applyGitCommitWorkflow(msg)
	case gitRebasePlanMsg:
		cmds = append(cmds, m.applyGitRebasePlanMsg(msg))
	case gitLineHistoryLoadedMsg:
		cmds = append(cmds, m.applyGitLineHistory(msg))
	case gitWorktreeActionMsg:
		m.applyGitWorktreeAction(msg)
	case gitWorktreeManageReviewMsg:
		m.applyGitWorktreeManageReview(msg)
	case gitShelfMsg:
		m.applyGitShelf(msg)
	case gitFileChoicesMsg:
		m.applyGitFileChoices(msg)
	case gitWorkingRevisionMsg:
		m.applyGitWorkingRevision(msg)
	case gitBranchComparisonMsg:
		m.applyGitBranchComparison(msg)
	case editorGitAnnotationMsg:
		m.applyEditorGitAnnotation(msg)
	case clipboardAsyncRequestMsg:
		if cmd := m.clipboardAsyncCommand(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case clipboardAsyncResultMsg:
		if q := msg.terminalQuery; q != nil {
			cmds = append(cmds, func() tea.Msg { return q }, m.clipboardAsyncCommand(msg.request))
			break
		}
		if cmd := m.applyClipboardAsyncResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case clipboardAsyncImageStoredMsg:
		m.applyClipboardAsyncImageStored(msg)
	case composerDraftLoadedMsg:
		m.applyComposerDraft(msg)
	case promptHistoryRestoredMsg:
		m.applyPromptHistory(msg)
	case attachmentPreparedMsg:
		cmds = append(cmds, m.applyAttachmentPrepared(msg))
	case attachmentOpenedMsg:
		m.applyAttachmentOpened(msg)
	case promptHistorySavedMsg:
		if msg.store == m.composer.history {
			m.syncPromptRecall()
			if msg.err != nil {
				m.Feedback.NotifyFailure("Could not save the prompt history", msg.err)
			}
		}
	case composerDraftSavedMsg:
		m.onComposerDraftSaved(msg)
	case directoryAsyncResultMsg:
		m.applyDirectoryAsyncResult(msg)
	case ui.SearchDebouncedMsg:
		cmds = append(cmds, m.applyGitLogSearch(msg))
		if m.find.inFiles != nil {
			if cmd := m.find.inFiles.HandleSearchDebounced(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	case launcher.ActivateMsg:
		if m.launcher.screen == msg.Screen {
			cmds = append(cmds, m.handleLauncherActivate(msg))
		}
	case launcher.CommandMsg:
		if m.launcher.screen == msg.Screen {
			cmds = append(cmds, m.handleLauncherCommand(msg))
		}
	case workspaceActivityResultMsg:
		m.applyWorkspaceActivityResult(msg)
	case workspaceResourcesMsg:
		m.applyWorkspaceResources(msg)
	case unsavedDocumentsMsg:
		cmds = append(cmds, m.applyUnsavedDocuments(msg))
	case launcherWorkspacesMsg:
		// Async workspace listing. Apply only the newest kick, and only if
		// the launcher is still mounted (a session may have opened in the
		// meantime). Applying keeps the user's filter/selection: SetData
		// rebuilds items without resetting filter state.
		if msg.Gen != m.launcher.loadGen.Load() {
			break
		}
		m.applyWorkspaceListing(msg)
		m.rootHost.MarkLayout()
		m.rootHost.Layout()
	case workspaceTreeReadyMsg:
		m.applyWorkspaceTreeReady(msg)
	case workspace.LSPDiagnosticsMsg:
		m.handleLSPDiagnosticsUpdate(msg)
	case shellport.LSPDiagnosticsChangedMsg:
		if msg.Owner == m.ws {
			m.drainLSPDiagnostics()
		}
	case findinfiles.SearchRequestMsg:
		if m.find.inFiles != nil && m.find.inFiles.AcceptsSearch(msg.Screen, msg.Generation) {
			if c := m.find.fileLanding.catalog; c != nil && msg.Options.NamesOnly {
				cmds = append(cmds, m.rankGoToFiles(msg, c))
				break
			}
			m.find.inFilesRequest = m.ws.StartProjectSearch(msg.Query, msg.Options)
			m.find.inFilesGen = msg.Generation
			m.markProjectSearchDirty()
		}
	case findinfiles.SearchCancelMsg:
		if m.find.inFiles == msg.Screen {
			m.ws.CancelProjectSearch()
			m.find.inFilesRequest = 0
			m.find.inFilesGen = 0
		}
	case workspace.ProjectSearchCompletedMsg:
		if m.find.inFiles != nil && msg.Result.RequestID == m.find.inFilesRequest {
			m.find.inFiles.ApplySearchResults(
				m.find.inFilesGen,
				msg.Result.Matches,
				msg.Result.Err,
				msg.Result.Duration,
			)
			m.markProjectSearchDirty()
			m.find.inFilesRequest = 0
		}
	case commandOutputOpenedMsg:
		cmds = append(cmds, m.applyCommandOutputOpened(msg))
	case accessResultMsg:
		m.applyAccessResult(msg)
	case terminalCreatedMsg:
		cmds = append(cmds, m.applyTerminalCreated(msg))
	case gitCommitTestCreatedMsg:
		cmds = append(cmds, m.applyGitCommitTestCreated(msg))
	case terminalProjectionMsg:
		cmds = append(cmds, m.applyTerminalProjection(msg))
	case shellport.TerminalFrameMsg:
		cmds = append(cmds, m.applyTerminalFrame(msg))
	case terminalruntime.ChangedMsg:
		cmds = append(cmds, m.terminalRefresh(msg.ID))
	case terminalruntime.EffectsMsg:
		m.handleTerminalEffects(msg)
	case terminalruntime.ExitedMsg:
		m.handleTerminalExited(msg)
	case terminalruntime.TitleMsg:
		if info, ok := m.terminalInfo(msg.ID); ok {
			m.applyTerminalTitle(msg.ID, info.DisplayName())
		}
	case findinfiles.MenuMsg:
		if menu := m.searchResultMenu(msg.OpenMsg); menu != nil {
			cmds = append(cmds, m.openSearchRowMenu(msg.OpenMsg, menu))
		}
	case findinfiles.OpenMsg:
		if m.find.inFiles == nil || !m.find.inFiles.AcceptsSearch(msg.Screen, msg.Generation) {
			break
		}
		if msg.Position != nil && msg.Screen.SelectedFilePath() != msg.Match.Path {
			break
		}
		if cmd := m.openSearchLocation(msg.Match, msg.Position); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case findinfiles.CloseMsg:
		if m.find.inFiles == msg.Screen {
			m.closeFindInFiles()
		}
	case findinfiles.ReplaceMsg:
		if cmd := m.applyProjectReplace(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case memorybrowser.SearchMsg:
		cmds = append(cmds, m.handleMemoryBrowserSearch(msg))
	case memoryBrowserSearchResultMsg:
		m.applyMemoryBrowserSearch(msg)
	case memorybrowser.DetailMsg:
		cmds = append(cmds, m.handleMemoryBrowserDetail(msg))
	case memoryBrowserDetailResultMsg:
		m.applyMemoryBrowserDetail(msg)
	case memorybrowser.MutationMsg:
		cmds = append(cmds, m.handleMemoryBrowserMutation(msg))
	case memoryBrowserMutationResultMsg:
		cmds = append(cmds, m.applyMemoryBrowserMutation(msg))
	case memorybrowser.CancelMsg:
		m.handleMemoryBrowserCancel(msg)
	case textoverlay.CancelMsg:
		if overlay := m.sessionTextOverlay(); overlay != nil && msg.Target == overlay && msg.Epoch == overlay.OpenEpoch() {
			m.setMode(ModeChat)
		}
	case lspHoverResultMsg:
		m.handleLSPHoverResult(msg)
	case symbolHoverDueMsg:
		cmds = append(cmds, m.startSymbolHover(msg))
	case symbolHoverHideMsg:
		m.handleSymbolHoverHide(msg)
	case signatureHelpResultMsg:
		m.handleSignatureHelpResult(msg)
	case semanticDueMsg:
		cmds = append(cmds, m.startSemanticRequest(msg))
	case semanticResultMsg:
		cmds = append(cmds, m.handleSemanticResult(msg))
	case semanticReleasedMsg:
	case occurrenceDueMsg:
		cmds = append(cmds, m.startOccurrenceRequest(msg))
	case occurrenceResultMsg:
		m.handleOccurrenceResult(msg)
	case inlayDueMsg:
		cmds = append(cmds, m.startInlayRequest(msg))
	case inlayResultMsg:
		cmds = append(cmds, m.handleInlayResult(msg))
	case inlayInspectionMsg:
		m.handleInlayInspection(msg)
	case inlay.InspectMsg:
		cmds = append(cmds, m.inspectInlayHintCmd(msg))
	case inlay.BackMsg:
		m.backFromInlayInspection(msg)
	case inlay.CloseMsg:
		if s := m.lsp.inlayInspector; s != nil && s.screen == msg.Target {
			m.closeInlayInspector()
		}
	case inlayReleasedMsg:
		// Release only revokes ephemeral read evidence. Detach and core expiry
		// are independent backstops if the exact exchange could not complete.
		if msg.err != nil && m.ws != nil && m.ws.Logger() != nil {
			m.ws.Logger().Debug("LSP", "inlay_release_unconfirmed", "error", msg.err.Error())
		}
	case navigationResultMsg:
		m.handleNavigationResult(msg)
	case navigationTargetMsg:
		cmds = append(cmds, m.handleNavigationTarget(msg))
	case navigation.OpenMsg:
		cmds = append(cmds, m.openNavigationTarget(msg))
	case navigation.CloseMsg:
		if s := m.lsp.navigation; s != nil && s.screen == msg.Target {
			m.closeNavigation()
		}
	case codeActionListResultMsg:
		cmds = append(cmds, m.handleCodeActionListResult(msg))
	case codeActionPreparedMsg:
		cmds = append(cmds, m.handleCodeActionPrepared(msg))
	case codeactions.PrepareMsg:
		cmds = append(cmds, m.prepareCodeAction(msg))
	case codeactions.CloseMsg:
		cmds = append(cmds, m.closeCodeActionScreen(msg))
	case codeActionReleasedMsg:
		m.handleCodeActionReleased(msg)
	case codeActionURLResultMsg:
		m.handleCodeActionURLResult(msg)
	case lspDocumentSymbolsResultMsg:
		if m.acceptsLSPDocument(msg.generation, msg.filePath, msg.owner, msg.revision) {
			m.handleDocumentSymbolsResult(msg)
		}
	case lspRenameResultMsg:
		cmds = append(cmds, m.handleRenameResult(msg))
	case reviewedEditActionMsg:
		cmds = append(cmds, m.handleReviewedEditAction(msg))
	case reviewedEditAppliedMsg:
		m.handleReviewedEditApplied(msg)
	case reviewedEditReleasedMsg:
		m.handleReviewedEditReleased(msg)
	case reviewedEditCleanupMsg:
		m.handleReviewedEditCleanup(msg)
	case completionRetryDueMsg:
		cmds = append(cmds, m.startCompletionRequest(msg.owner))
	case completionResultMsg:
		cmds = append(cmds, m.handleCompletionResult(msg))
		cmds = append(cmds, m.syncCompletion())
	case completionReadMsg:
		m.handleCompletionRead(msg)
	case completionReleasedMsg:
		if msg.err != nil && msg.owner != nil && msg.owner.workspace == m.ws &&
			msg.owner.generation == m.workspaces.switchGen.Load() && msg.owner.sequence == m.lsp.completionSequence &&
			m.lsp.completion == nil {
			m.ws.Logger().Warn("LSP", "completion_release_unconfirmed", "error", msg.err.Error())
		}
	case ErrorMsg:
		m.ws.Logger().Debug("UI", "error", "msg", string(msg))
		m.Feedback.NotifyError(string(msg))
	case slashBackendResultMsg:
		m.handleSlashBackendResult(msg)
	case UpdateModelMsg:
		m.sessions.modelName = string(msg)
		m.ws.Logger().Debug("UI", "model_update", "model", string(msg))
	case OpenSettingsMsg:
		if log := m.ws.Logger(); log != nil {
			log.Info("UI", "open_session_settings")
		}
		m.openSessionSettings()
	case selectedSessionSettingsResult:
		m.applySelectedSessionSettings(msg)
	case rendering.ClipboardWriteMsg:
		cmds = append(cmds, m.clipboardCopyCommand(string(msg)))
	case editor.ClipboardPasteMsg:
		if m.ownsClipboardTargetEditor(msg.Editor) {
			cmds = append(cmds, m.beginEditorClipboardPaste(msg.Editor))
		}
	case HistoryMessagesMsg:
		m.hydrateActiveMessages(msg)
	case pickerPathSearchResultMsg:
		if cmd := m.applyPickerPathSearchResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case treePathSearchResultMsg:
		if cmd := m.applyTreePathSearchResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pickerLookupFailure:
		if msg.intent.ValidFor(m.FilePicker) {
			m.FilePicker.SetError(errors.New(msg.reason))
			m.markFilePickerDirty()
			m.Feedback.NotifyError(msg.reason)
		}
	case filepickerscreen.NavigateMsg:
		if !msg.ValidFor(m.FilePicker) {
			break
		}
		m.invalidatePathSearch(msg.Target)
		if msg.Resolve {
			cmds = append(cmds, m.resolvePickerPath(msg))
			break
		}
		if cmd := m.beginDirectoryAsyncLoadFor(msg.Target, msg.Path, msg.Intent()); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case filepickerscreen.LoadMsg:
		if !msg.ValidFor(m.FilePicker) {
			break
		}
		if cmd := m.beginDirectoryAsyncExpandFor(msg.Target, msg.Path, msg.Intent()); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case filepickerscreen.MenuMsg:
		if cmd := m.openFilePickerMenu(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case filepickerscreen.SortChangedMsg:
		m.rememberFilePickerSort(msg)
	case filepickerscreen.SearchMsg:
		if cmd := m.beginPickerPathSearch(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case filepickerscreen.CreateFolderMsg:
		if cmd := m.beginPickerCreateFolder(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pickerCreateFolderResultMsg:
		if cmd := m.applyPickerCreateFolderResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case filepickerscreen.ToggleMsg:
		if !msg.ValidFor(m.FilePicker) {
			break
		}
		if m.FilePicker.TogglePath(msg.Path) {
			m.markFilePickerDirty()
		}
	case filepickerscreen.SelectMsg:
		if !msg.ValidFor(m.FilePicker) {
			break
		}
		if msg.Save {
			m.submitUntitledSave(msg)
			break
		}
		m.invalidatePathSearch(msg.Target)
		m.invalidateDirectoryAsyncLoad(msg.Target)
		choice := m.settings.fileChoice
		report := m.bugReport
		forReport := report != nil && report.picking
		paneOwner := m.panes.filePicker
		remoteID := ""
		if remote := m.remoteFoldersFor(msg.Target); remote != nil {
			remoteID = remote.id
		}
		m.panes.filePicker = nil
		m.overlayHost.Close(ui.OverlayFilePicker)
		if choice != nil {
			if body := m.settingsOwner(choice.Target); body != nil && !msg.Folder && len(msg.Paths) == 0 && msg.Path != "" && body.AcceptsCertificateFile(*choice) {
				body.ApplyCertificateFile(*choice, msg.Path)
				m.markSettingsChanged(body)
			}
			break
		}
		if msg.Folder && remoteID != "" {
			// A folder on another computer opens there.
			cmds = append(cmds, m.switchRemoteBackend(remoteID, msg.Path))
		} else if msg.Folder {
			cmds = append(cmds, m.launcherOpenFolder(msg.Path))
		} else {
			paths := msg.Paths
			if len(paths) == 0 && msg.Path != "" {
				paths = []string{msg.Path}
			}
			if forReport {
				cmds = append(cmds, m.readBugReportFiles(report, paths))
				break
			}
			if paneOwner != nil {
				if paneOwner.generation == m.workspaces.switchGen.Load() {
					cmds = append(cmds, m.openPaneFilesChecked(context.Background(), paths, paneOwner.group, true))
				}
				break
			}
			target := m.composer.attachTarget
			m.composer.attachTarget = composerTarget{}
			cmds = append(cmds, m.attachFiles(target, paths))
		}
	case fileAttachmentsStoredMsg:
		m.applyFileAttachments(msg)
	case desktopFileResult:
		cmds = append(cmds, m.applyDesktopFile(msg))
	case desktopPointMsg:
		m.applyDesktopPoint(msg)
	case desktopOpenResult:
		cmds = append(cmds, m.applyDesktopOpen(msg))
	case mentionStoredMsg:
		m.applyStoredMention(msg)
	case agentCommandsMsg:
		m.applyAgentCommands(msg)
	case capabilityRevealMsg:
		cmds = append(cmds, m.applyCapabilityReveal(msg))
	case catalogSearchRows:
		if m.find.inFiles == msg.request.Screen && m.find.inFiles.AcceptsSearch(msg.request.Screen, msg.request.Generation) {
			m.find.inFiles.ApplySearchResults(msg.request.Generation, msg.rows, msg.err, 0)
			m.markProjectSearchDirty()
		}
	case fileSearchPreviewResult:
		m.applyFileSearchPreview(msg)
	case executionChatCatalogMsg:
		cmds = append(cmds, m.applyExecutionChatCatalog(msg.lookup))
	case chatFileResolvedMsg:
		cmds = append(cmds, m.applyChatFileResolved(msg))
	case webLinkOpenedMsg:
		m.applyWebLinkOpened(msg)
	case paneFilesOpenedMsg:
		cmds = append(cmds, m.applyPaneFilesOpened(msg))
	case filepickerscreen.CancelMsg:
		if msg.ValidFor(m.FilePicker) {
			m.invalidatePathSearch(msg.Target)
			m.invalidateDirectoryAsyncLoad(msg.Target)
			m.overlayHost.Close(ui.OverlayFilePicker)
		}
	case preferencesSavedMsg:
		cmds = append(cmds, m.applyPreferencesSaved(msg))
	case shellport.PreferencesSaveProgressMsg:
		m.applyPreferencesSaveProgress(msg)
	case rememberedChoiceSavedMsg:
		cmds = append(cmds, m.applyRememberedChoice(msg))
	case settingsShortcutResultMsg:
		m.applySettingsShortcut(msg)
	case recoveryRetryResultMsg:
		m.applyRecoveryRetryResult(msg)
	case recoveryCancelResultMsg:
		m.applyRecoveryCancelResult(msg)
	case settingsui.AccountChangeMsg:
		if m.settingsOwner(msg.Target) == nil {
			break
		}
		request := msg
		owner := m.ws
		generation := m.workspaces.switchGen.Load()
		cmds = append(cmds, func() tea.Msg {
			err := owner.SaveAccountChange(request.Change)
			var settings setting.App
			var refreshErr error
			if err == nil {
				if reader, ok := owner.(interface {
					RefreshOnboarding(context.Context) (setting.App, error)
				}); ok {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					settings, refreshErr = reader.RefreshOnboarding(ctx)
					cancel()
				} else {
					settings = owner.AppDefaults()
				}
				if refreshErr != nil {
					settings = setting.CloneApp(owner.AppDefaults())
					if settings.Accounts == nil {
						settings.Accounts = make(map[string]provider.Account)
					}
					if request.Change.After == nil {
						delete(settings.Accounts, request.Change.ID)
					} else {
						settings.Accounts[request.Change.ID] = provider.CloneAccount(*request.Change.After)
					}
				}
			}
			return settingsui.AccountChangeResultMsg{Target: request.Target, Change: request.Change, Settings: settings, Err: err, RefreshError: refreshErr, WorkspaceGeneration: generation}
		})
	case capabilitySnapshotMsg:
		m.applyCapabilitySnapshot(msg)
	case launcherCapabilitiesMsg:
		m.applyLauncherCapabilities(msg)
	case capabilityPickerResultMsg:
		m.applyCapabilityPickerResult(msg)
	case viewMemorySaveMsg:
		if msg.generation == m.workspaces.switchGen.Load() {
			m.savedViews.saveQueued = false
			cmds = append(cmds, m.saveViewMemoryCmd())
		}
	case viewMemorySavedMsg:
		if msg.generation == m.workspaces.switchGen.Load() {
			m.savedViews.saving = false
			if msg.err != nil {
				m.savedViews.failedVersion = msg.version
				if errors.Is(msg.err, viewstate.ErrNotReported) && !openWorkRefused(msg.err) {
					m.savedViews.unreported = true
					break
				}
				m.Feedback.NotifyFailure("Could not save your layout and view choices", msg.err)
			} else {
				m.savedViews.savedVersion = msg.version
			}
		}
	case capabilityPollMsg:
		if msg.generation == m.workspaces.switchGen.Load() {
			if _, exists := m.capabilities.operations[msg.sequence]; exists {
				cmds = append(cmds, m.capabilitySnapshotCmd(), m.capabilityPollCmd(msg.generation, msg.sequence))
			}
		}
	case capabilityContextMsg:
		if m.capabilityContextCurrent(msg) {
			m.draftModel(msg.owner.SessionID).InsertReference(msg.reference)
			m.persistComposerDraftFor(msg.owner)
		} else if msg.result.Err == nil {
			msg.result.Err = fmt.Errorf("composer ownership or draft changed; context was not attached")
		}
		if msg.result.Target == nil && msg.result.Err != nil {
			m.Feedback.NotifyFailure("Could not attach the context", msg.result.Err)
		}
		cmds = append(cmds, m.applyCapabilityResult(msg.result))
	case boardResultMsg:
		m.applyBoardResult(msg)
	case gitChangesLoadedMsg:
		cmds = append(cmds, m.applyGitChangesLoaded(msg))
	case gitSyntaxMsg:
		m.applyGitSyntax(msg)
	case gitReviewLoadedMsg:
		cmds = append(cmds, m.applyGitReviewLoaded(msg))
	case gitEvidenceMsg:
		m.applyGitEvidence(msg)
	case gitCommitDeltaMsg:
		m.git.applyCommitMessageDelta(msg)
	case voiceStatusMsg:
		cmds = append(cmds, m.applyVoiceStatus(msg))
	case voiceJobsMsg:
		cmds = append(cmds, m.applyVoiceJobs())
	case voiceJobTickMsg:
		cmds = append(cmds, m.voiceJobTick(msg))
	case voiceSpokeMsg:
		cmds = append(cmds, m.applyVoiceSpoke(msg))
	case voiceAnswerMsg:
		m.applyVoiceAnswer(msg)
	case voiceStopMsg:
		cmds = append(cmds, m.applyVoiceStop(msg))
	case voiceGoodbyeMsg:
		cmds = append(cmds, m.applyGoodbye(msg))
	case voiceLeaveMsg:
		if msg.seq == m.voice.seq {
			m.leaveCall()
		}
	case voiceNeedlessMsg:
		cmds = append(cmds, m.applyNeedlessWork(msg))
	case voiceMissedMsg:
		cmds = append(cmds, m.applyMissedWork(msg))
	case gitCommitWrittenMsg:
		cmds = append(cmds, m.applyCommitMessageWritten(msg))
	case gitDiscardPreviewMsg:
		if msg.generation != m.workspaces.switchGen.Load() || msg.sequence != m.git.discardSequence || m.git.discardPending == nil || m.git.discardPending.Path != msg.change.Path || !m.overlayHost.IsOpen(ui.OverlayTreeDelete) {
			break
		}
		if msg.err != nil {
			m.Feedback.NotifyFailure("Could not discard the changes", msg.err)
			m.overlayHost.Close(ui.OverlayTreeDelete)
			break
		}
		m.git.discardPreview = &msg.preview
		if window := m.overlayHost.Window(ui.OverlayTreeDelete); window != nil {
			frame := m.buildGitDiscardFrame(msg.change)
			width, height := frame.Measure(m.width, m.height)
			window.Content = frame
			window.SetSize(width, height)
			window.MarkContentDirty()
		}
	case settingsui.CapabilityRequestMsg:
		cmds = append(cmds, m.capabilityRequestCmd(msg))
	case settingsui.CapabilityResultMsg:
		if command := m.applyCapabilityResult(msg); command != nil {
			cmds = append(cmds, command)
		}
	case settingsui.CapabilitySearchTickMsg:
		if command := m.applyCapabilitySearchTick(msg); command != nil {
			cmds = append(cmds, command)
		}
	case settingsui.AccountChangeResultMsg:
		if msg.WorkspaceGeneration != m.workspaces.switchGen.Load() {
			break
		}
		if msg.Err != nil {
			what := "Could not save the account"
			if msg.Change.After == nil {
				what = "Could not remove the account"
			}
			m.Feedback.NotifyFailure(what, msg.Err)
		} else {
			if installer, ok := m.ws.(interface{ ApplyOnboarding(setting.App) }); ok {
				installer.ApplyOnboarding(msg.Settings)
			}
			m.resetHeaderUsage()
			m.refreshAllSessionSettingsProjections()
			if msg.RefreshError != nil {
				saved := "Account saved."
				if msg.Change.After == nil {
					saved = "Account removed."
				}
				m.Feedback.NotifyErrorDetail(usertext.Join(saved, "Crude could not reload Settings", usertext.Reason(msg.RefreshError)), usertext.Detail(msg.RefreshError))
			}
		}
		body := m.settingsOwner(msg.Target)
		if body != nil {
			cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
			if msg.Err == nil && msg.Change.After == nil {
				application, effective, overrides := m.settingsLayers()
				body.SetModel(msg.Target.AccountRemovedModel(application, effective, overrides, msg.Change.ID))
				m.bindSettingsServices(body)
				// A confirmed group removes its accounts one at a time.
				next, done := body.ContinueAccountRemovals()
				cmds = append(cmds, next)
				if done != "" && msg.RefreshError == nil {
					m.Feedback.NotifyInfo(done)
				}
			}
		}
		if msg.Err == nil {
			m.refreshSettingsAccounts(body, msg.Settings.Accounts)
			m.refreshCleanSettings(body)
		}
		cmds = append(cmds, m.continueOnboardingAccount(msg))
	case settingsui.PhoneFiltersMsg:
		if m.activeSettingsPage() != msg.Page {
			return nil
		}
		return []tea.Cmd{m.openPhoneSettingsCommands(msg.Page, "Filters", msg.Page.PhoneFilters())}
	case settingsui.ListMenuMsg:
		if m.activeSettingsPage() != msg.Page {
			return nil
		}
		return []tea.Cmd{m.openSettingsListMenu(msg)}
	case settingsui.CertificateFileMsg:
		body := m.settingsOwner(msg.Target)
		if body != nil && (body == m.activeSettingsPage() || m.settingsDeckOwnsFocus(body)) && body.AcceptsCertificateFile(msg) && !m.FilePicker.IsOpen() {
			root := m.ws.RootPath()
			if msg.Path != "" {
				root, _ = pathbrowse.SplitHostPath(msg.Path)
			}
			m.openPickerFor(root, filepickerscreen.ModeOpenFile, &msg)
		}
	case settingsui.RemoteAccessResultMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.ManageUsageMsg:
		if body := m.settingsOwner(msg.Target); body != nil && body.Record() == msg.AccountID && (body == m.activeSettingsPage() || m.settingsDeckOwnsFocus(body)) {
			cmds = append(cmds, m.openWebLink("https://chatgpt.com/settings/usage"))
		}
	case headerUsageResult:
		cmds = append(cmds, m.applyHeaderUsage(msg))
	case settingsui.ProxyCheckRequestMsg:
		request, check := msg, m.ws.PrepareProxyCheck(msg.Scope, msg.Proxy)
		cmds = append(cmds, func() tea.Msg {
			result, err := check(context.Background())
			return settingsui.ProxyCheckResultMsg{Target: request.Target, Generation: request.Generation, Result: result, Err: err}
		})
	case settingsui.ProxyCheckResultMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.PlanUsageRequestMsg:
		// Prepare captures the account on Update; only the command reads.
		request, read := msg, m.ws.PreparePlanUsage(msg.AccountID, accounting.PlanDetails)
		cmds = append(cmds, func() tea.Msg {
			usage, err := read(context.Background())
			result := settingsui.PlanUsageResultMsg{Target: request.Target, AccountID: request.AccountID, Generation: request.Generation, Usage: usage}
			if err != nil {
				result.Problem = planUsageProblem(err)
			}
			return result
		})
	case settingsui.PlanResetRequestMsg:
		request, redeem := msg, m.ws.PreparePlanReset(msg.AccountID, msg.RequestID, msg.OfferID)
		cmds = append(cmds, func() tea.Msg {
			outcome, err := redeem(context.Background())
			result := settingsui.PlanResetResultMsg{Target: request.Target, AccountID: request.AccountID, Generation: request.Generation, Result: outcome}
			if err != nil {
				result.Problem = planUsageProblem(err)
			}
			return result
		})
	case settingsui.PlanUsageResultMsg:
		if msg.Problem == "" && m.settingsOwner(msg.Target) != nil && msg.Target.AcceptsPlanUsage(msg) {
			m.loadHeaderUsage()
			for _, a := range m.errand.usage.accounts {
				if a.id == msg.AccountID {
					m.showHeaderUsage(a, msg.Usage, false)
					break
				}
			}
		}
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.PlanResetResultMsg:
		m.resetHeaderUsage()
		// A reset spends an account resource, so its outcome is announced
		// even when the Settings window that asked for it has closed.
		if msg.Problem != "" {
			m.Feedback.NotifyError(msg.Sentence())
		} else {
			m.Feedback.NotifyInfo(msg.Sentence())
		}
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.CodeToolsResultMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.LanguageServerControlMsg:
		cmds = append(cmds, m.controlLanguageServers(msg))
	case languageServerControlResult:
		// A closed Settings page drops its result; Problems has no page.
		if msg.owner == m.ws && msg.generation == m.workspaces.switchGen.Load() && (msg.target == nil || m.settingsOwner(msg.target) != nil) {
			if msg.err != nil {
				m.Feedback.NotifyErrorDetail(usertext.Join("Could not control the language servers", usertext.Reason(msg.err)), usertext.Detail(msg.err))
				if msg.target == nil {
					m.Feedback.NotifyInfo("Action unconfirmed. See Workspace.")
				}
			} else if msg.target == nil && msg.action == "restart" {
				m.Feedback.NotifyInfo("Language server restart requested.")
			} else if msg.target != nil {
				m.Feedback.NotifyInfo(languageServerControlAccepted(msg.action, msg.subject))
			}
			m.syncLanguageServerSettings()
		}
	case failedServerRestartResult:
		m.applyFailedServerRestart(msg)
	case settingsui.RowMenuMsg:
		cmds = append(cmds, m.openSettingsRowMenu(msg))
	case settingsui.LanguageToolFeedbackMsg:
		// A closed Settings page drops its result.
		if m.settingsOwner(msg.Target) != nil && msg.Text != "" {
			m.Feedback.NotifyInfo(msg.Text)
		}
	case settingsui.OpenProjectToolsMsg:
		if body := m.settingsOwner(msg.Target); body != nil && body.ProjectToolsRequestRelevant(msg) {
			cmds = append(cmds, m.requestProjectTools(msg.Selection, &msg))
		}
	case settingsui.RemoteAccessWatchMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.CategoriesMsg:
		if body := m.settingsOwner(msg.Target); body != nil && (m.activeSettingsPage() == body || m.settingsDeckOwnsFocus(body)) {
			m.showSettingsNavigation(body)
		}
	case settingsui.NavigateMsg:
		if m.settingsOwner(msg.Target) != nil {
			page, _ := m.openSettingsPage(msg.Page, msg.Record)
			if page != nil && msg.Field != "" {
				page.FocusField(msg.Field)
			}
		}
	case settingsAutoSaveMsg:
		cmds = append(cmds, m.applySettingsAutoSave(msg))
	case settingsui.ResetSectionMsg:
		if m.settingsOwner(msg.Target) == nil || msg.Target.Scope() != msg.Scope || !msg.Target.BeginPageReset(msg.Category) {
			break
		}
		label := "Page restored to built-in defaults"
		if msg.Scope == setting.ScopeWorkspace {
			label = "Workspace page choices cleared"
		}
		cmds = append(cmds, m.saveSettingsShortcut(msg.Scope, msg.Edits, label, msg.Target, msg.Category))
	case settingsui.CancelMsg:
		m.closeSettingsPage(msg.Target)
	case settingsui.PromptMsg:
		m.showSettingsPrompt(msg)
	case settingsui.ThemePreviewMsg:
		// The theme shows at once; the page saves it on its own.
		if m.settingsOwner(msg.Target) != nil && msg.Current() && (m.Theme == nil || m.Theme.Name != msg.Preset) {
			m.applyThemePreset(msg.Preset)
		}
	case settingsui.FramePreviewMsg:
		if m.settingsOwner(msg.Target) != nil {
			m.applyFramePreview(msg)
		}
	case settingsui.FetchOpenRouterMsg:
		if m.settingsOwner(msg.Target) == nil || msg.Context.Err() != nil {
			break
		}
		fetch := m.ws.PrepareOpenRouterDirectory(msg.Account, msg.ModelID)
		cmds = append(cmds, m.clientIOCommand(msg.Context, func(ctx context.Context) tea.Msg {
			directory, err := fetch(ctx)
			return settingsui.OpenRouterDirectoryMsg{Target: msg.Target, Generation: msg.Generation, Directory: directory, Failed: err != nil}
		}))
	case settingsui.OpenRouterDirectoryMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.FetchVoiceModelsMsg:
		host, ok := m.ws.(shellport.VoiceHost)
		if m.settingsOwner(msg.Target) == nil || !ok {
			break
		}
		request := msg
		cmds = append(cmds, m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
			models, err := host.VoiceModels(ctx, request.AccountID, request.Kind)
			answer := settingsui.VoiceModelsMsg{Target: request.Target, AccountID: request.AccountID, Kind: request.Kind, Generation: request.Generation, Models: models}
			if err != nil {
				answer.Problem = modelListProblem(err)
			}
			return answer
		}))
	case settingsui.VoiceModelsMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.FetchModelsMsg:
		if m.settingsOwner(msg.Target) == nil {
			break
		}
		request := msg
		fetch := m.ws.PrepareDraftAccountModels(request.Account, request.BaseURL, request.StandardID)
		cmds = append(cmds, m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
			models, err := fetch(ctx)
			if err != nil {
				return settingsui.ModelsErrorMsg{Target: request.Target, ProviderID: request.ProviderID, AccountID: request.AccountID, Generation: request.Generation, Error: modelListProblem(err)}
			}
			return settingsui.ModelsMsg{Target: request.Target, ProviderID: request.ProviderID, AccountID: request.AccountID, Generation: request.Generation, Models: models}
		}))
	case settingsui.ModelsMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case settingsui.ModelsErrorMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case setting.ModelCatalogUpdatedMsg:
		for _, body := range m.settings.pages {
			cmds = append(cmds, m.applyRemoteSettingsMessage(body.Model(), msg))
		}
	case workspaceAgentReportMsg:
		m.applyWorkspaceAgentReport(msg)
	case hubUsageMsg:
		m.applyWorkspaceUsage(msg)
	case hubStorageMsg:
		m.applyWorkspaceStorage(msg)
	case hubCleanupMsg:
		if cmd := m.applyWorkspaceCleanup(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historyEventsMsg:
		if cmd := m.applyHistoryEvents(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historyPreviewMsg:
		m.applyHistoryPreview(msg)
	case turnReviewMsg:
		m.applyTurnReview(msg)
	case historyReceiptsMsg:
		if cmd := m.applyHistoryReceipts(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historyscreen.PlanMsg:
		m.deliverRestoreState(msg, false)
	case historyApplyResultMsg:
		if cmd := m.applyHistoryResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historySafetyReadMsg:
		if cmd := m.applyHistorySafetyRead(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historySafetyResultMsg:
		if cmd := m.applyHistorySafetyResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historyscreen.AppliedMsg:
		m.deliverRestoreState(msg, true)
		if msg.Error == "" && msg.RequestID == "" {
			if cmd := m.applyHistoryRefresh(msg.Result); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if m.workspaceHubShown() {
				cmds = append(cmds, m.readHistoryEvents())
			}
			if msg.Warning != "" {
				m.Feedback.NotifyError(msg.Warning)
			}
			// Scoped restores expose their safety inverse on the canonical chat
			// boundary. A workspace snapshot has no conversation owner: retain
			// its real success view and Undo action instead of inventing one.
			if msg.Result.SessionID != "" && msg.Warning == "" && !msg.Incomplete {
				m.overlayHost.Close(ui.OverlayLocalHistory)
			}
		}
	case historyLatestMsg:
		if msg.Error != "" {
			m.Feedback.NotifyError(msg.Error)
		} else if cmd := m.openLocalHistoryForMessage(msg.SessionID, msg.MessageID, msg.AgentID); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historyCandidatesMsg:
		if msg.Error != "" {
			m.Feedback.NotifyError(msg.Error)
		} else if cmd := m.openHistoryCandidates(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case historyOperationMsg:
		if msg.Error != "" {
			m.Feedback.NotifyError(msg.Error)
		} else {
			m.Feedback.NotifyInfo(msg.Label)
		}
	case historyruntime.Status:
		if msg.Error != "" {
			m.ws.Logger().Error("HISTORY", "service_error", "error", msg.Error)
			m.Feedback.NotifyErrorDetail("Local History is not recording changes", msg.Error)
		}
	case settingsui.ChatGPTSignInResultMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
		if body := m.settingsOwner(msg.Target); body != nil {
			cmds = append(cmds, body.FinishSignIn(msg))
		}
	case settingsui.ChatGPTSignOutMsg:
		cmds = append(cmds, m.applyRemoteSettingsMessage(msg.Target, msg))
	case sessionsettings.SaveMsg:
		if log := m.ws.Logger(); log != nil {
			log.Info("CONFIG", "session_settings_save")
		}
		cmd, err := m.prepareSessionSettingsSave(msg)
		if err != nil {
			m.Feedback.NotifyFailure("Could not save the session settings", err)
			break
		}
		cmds = append(cmds, cmd)
	case sessionsettings.SaveAsWorkspaceMsg:
		if owner, _ := m.sessions.projections.projectionForSettings(msg.Target); owner == nil {
			m.Feedback.NotifyError("This session is closed. Open it to change its settings.")
			break
		}
		if msg.Settings.SessionMainAgent != "" {
			m.Feedback.NotifyError("Choose Main Agent before saving agent settings as workspace defaults")
			break
		}
		// Promote the current agent settings to workspace defaults so every
		// future agent (and new session) inherits them.
		if log := m.ws.Logger(); log != nil {
			log.Info("CONFIG", "session_settings_save_as_workspace")
		}
		edits := promotedSessionEdits(msg.Settings)
		cmds = append(cmds, m.saveSettingsShortcut(setting.ScopeWorkspace, edits, "Agent settings saved as workspace defaults", nil, 0))
	case sessionSettingsSaveResultMsg:
		if msg.workspace != m.ws || msg.generation != m.workspaces.switchGen.Load() {
			break
		}
		session, projection := m.sessions.projections.projectionForSettings(msg.target)
		if msg.result.Err != nil {
			if log := m.ws.Logger(); log != nil {
				log.Error("CONFIG", "save_error", "error", msg.result.Err.Error())
			}
			m.Feedback.NotifyFailure("Could not save the session settings", msg.result.Err)
		} else if m.ws.ApplySessionSettingsResult(msg.result) && projection != nil {
			current := msg.result.Snapshot.Effective
			if session.Settings != nil {
				m.refreshSessionSettingsProjection(session)
				current = session.Settings.Effective
			}
			if msg.target == m.sessionSettings() {
				m.sessions.modelName = current.Model
				m.sessions.settings = current
			}
			m.closeProjectionPanel(projection, sessionSettingsPanelID)
			m.Feedback.NotifyInfo("Session settings saved")
		}
	case sessionsettings.CancelMsg:
		if log := m.ws.Logger(); log != nil {
			log.Info("CONFIG", "session_settings_cancel")
		}
		_, projection := m.sessions.projections.projectionForSettings(msg.Target)
		if msg.Target != nil {
			msg.Target.RestoreSnapshot()
		}
		m.closeProjectionPanel(projection, sessionSettingsPanelID)
	case sessionsettings.ResetMsg:
		session, _ := m.sessions.projections.projectionForSettings(msg.Target)
		if session == nil {
			m.Feedback.NotifyError("This session is closed. Open it to change its settings.")
		} else {
			owner, generation := m.ws, m.workspaces.switchGen.Load()
			op, err := owner.PrepareSessionSettingsReset(session.SessionID)
			if err != nil {
				m.Feedback.NotifyFailure("Could not reset the session settings", err)
			} else {
				cmds = append(cmds, func() tea.Msg {
					return sessionSettingsSaveResultMsg{target: msg.Target, workspace: owner, generation: generation, result: op.Run()}
				})
			}
		}
	case sessionsettings.FetchModelsMsg:
		request := msg
		target := request.Target
		if _, projection := m.sessions.projections.projectionForSettings(target); projection == nil {
			break
		}
		// Resolve the selected account, including its endpoint/protocol overrides.
		// Template defaults must not overwrite the account during discovery.
		fetch := m.ws.PrepareAccountModels(request.ProviderID, request.AccountID, "", "")
		cmds = append(cmds, m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
			models, err := fetch(ctx)
			return sessionSettingsModelsResultMsg{target: target, providerID: request.ProviderID, accountID: request.AccountID, generation: request.Generation, models: models, err: err}
		}))
	case sessionSettingsModelsResultMsg:
		_, projection := m.sessions.projections.projectionForSettings(msg.target)
		if projection != nil {
			if msg.err != nil {
				msg.target.ApplyModelsErrorForAccount(msg.providerID, msg.accountID, msg.generation, modelListProblem(msg.err))
			} else {
				msg.target.ApplyModelsForAccount(msg.providerID, msg.accountID, msg.generation, msg.models)
			}
			projection.deckHost.MarkLayout()
		}
	case question.ResultMsg:
		if _, ok := m.ws.(shellport.QuestionReceipt); ok {
			cmd, err := m.prepareQuestionReply(msg.Target, msg.Result, false, "")
			if err != nil {
				m.Feedback.NotifyFailure("Could not send your answer", err)
			} else {
				cmds = append(cmds, cmd)
			}
		} else {
			m.resolveAgentQuestion(msg.Target, msg.Result, false)
		}
	case question.CancelMsg:
		if _, ok := m.ws.(shellport.QuestionReceipt); ok {
			cmd, err := m.prepareQuestionReply(msg.Target, question.Result{}, true, "")
			if err != nil {
				m.Feedback.NotifyFailure("Could not cancel the question", err)
			} else {
				cmds = append(cmds, cmd)
			}
		} else {
			m.resolveAgentQuestion(msg.Target, question.Result{}, true)
		}
	case questionReplyMsg:
		m.applyQuestionReply(msg)
	case confirmation.ResultMsg:
		if state := m.agents.promptForScreen(msg.Target); state != nil && state.request.operation == conversation.ModelSwitchOperation {
			cmds = append(cmds, m.resolveModelSwitch(state, msg.Choice, msg.Remember))
		} else {
			m.resolvePromptConfirmation(msg.Target, msg.Choice)
		}
	case confirmation.CancelMsg:
		m.cancelPromptConfirmation(msg.Target)
	case decision.ResultMsg:
		cmds = append(cmds, m.resolveSessionDecision(msg))
	case filetree.FileSelectedMsg:
		m.ws.Logger().Info("TREE", "file_selected", "path", msg.Path)
		cmd, err := m.openEditorTab(msg.Path)
		if err != nil {
			m.ws.Logger().Error("TREE", "open_editor_error", "error", err.Error())
		}
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		if !m.places.phone.opening || !m.phoneChrome() {
			m.unfocus()
			m.syncRenderFocus()
		}
	case filetree.EnterFilterModeMsg:
		m.ws.Logger().Debug("TREE", "enter_filter_mode")
		m.FocusStack.Clear()
		m.FocusStack.Push(FocusTree)
	case filetree.TreeRefreshDoneMsg:
		if msg.Err != nil {
			m.ws.Logger().Error("TREE", "refresh_error", "error", msg.Err.Error())
			m.Feedback.NotifyFailure("Could not refresh the file tree", msg.Err)
		}
		if msg.Err == nil && m.Tree != nil && m.Tree.Model == msg.Model {
			if cmd := msg.Model.RefreshGitStatus(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	case filetree.TreeGitRefreshMsg:
		if msg.Model == nil || m.Tree == nil || m.Tree.Model != msg.Model {
			break
		}
		m.tree.gitRefreshAt = time.Now()
		if msg.Err != nil {
			m.ws.Logger().Warn("GIT", "tree_status_refresh_failed", "error", msg.Err.Error())
		}
		if cmd := msg.Model.Update(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if m.tree.screen != nil {
			m.tree.screen.RefreshStatus()
		}
	}

	return cmds
}

func (m *App) ToggleSidebar() {
	if m.Tree.Model == nil {
		return
	}
	if m.compactShell() {
		m.toggleFocusTree()
		return
	}
	m.Tree.Visible = !m.Tree.Visible
	if m.Tree.Visible {
		// Revealing the sidebar must not steal launcher focus; Enter on the
		// welcome screen remains New Session. Use Ctrl+1 (view.focus.sidebar)
		// for an explicit tree-focus move. When an editor is already open and
		// nothing else owns the stack, focusing the tree is a reasonable default.
		if !m.launcherHostVisible() && m.EditorState.ActiveView != "" && m.FocusStack.Top() == FocusNone {
			m.FocusStack.Clear()
			m.FocusStack.Push(FocusTree)
		}
		m.Tree.Model.Update(filetree.TreeWidthMsg{Width: m.Tree.Width})
	} else {
		if m.FocusStack.Top() == FocusTree {
			m.FocusStack.Pop()
		}
	}
}

func (m *App) translateToLocalMouse(msg tea.Msg, fw *wm.FloatingWindow) tea.Msg {
	if fw == nil {
		return msg
	}
	winX, winY := fw.Position()
	bounds := fw.ContentBounds()
	offX := winX + bounds.X
	offY := winY + bounds.Y

	switch mm := msg.(type) {
	case tea.MouseClickMsg:
		mouse := mm.Mouse()
		return tea.MouseClickMsg{X: mouse.X - offX, Y: mouse.Y - offY, Button: mm.Button, Mod: mm.Mod}
	case tea.MouseMotionMsg:
		mouse := mm.Mouse()
		return tea.MouseMotionMsg{X: mouse.X - offX, Y: mouse.Y - offY, Button: mm.Button, Mod: mm.Mod}
	case tea.MouseReleaseMsg:
		mouse := mm.Mouse()
		return tea.MouseReleaseMsg{X: mouse.X - offX, Y: mouse.Y - offY, Button: mm.Button, Mod: mm.Mod}
	case tea.MouseWheelMsg:
		return tea.MouseWheelMsg{X: mm.X - offX, Y: mm.Y - offY, Button: mm.Button, Mod: mm.Mod}
	}
	return msg
}

// forwardNativeWindowContent routes a native event exactly once and returns
// the control's handled result. The shell can honor selection dismissal before
// its generic Escape-close rung without a second text-interaction path.
func (m *App) forwardNativeWindowContent(fw *wm.FloatingWindow, w *ui.WindowFrameWidget, localMsg tea.Msg) (tea.Cmd, bool) {
	if id, terminal := ui.TerminalIDFromOverlay(ui.OverlayID(fw.ID)); terminal && w.Host() != nil {
		// PTYs get all native terminal keys. Output windows have a separate
		// command reader and retain the focus the user puts there.
		if screen := m.terminals.screens[id]; screen != nil && w.Body() == screen {
			w.Host().Focus(screen.ID())
		}
	}
	result := w.Dispatch(localMsg)
	fw.MarkContentDirty()
	if result.Action != nil && result.Action.ID == "window.close" {
		return tea.Batch(result.Cmd, m.closePopupWindowByID(fw.ID)), result.Handled
	}
	if result.Action != nil {
		if cmd, ok := m.runProblemAction(result.Action.ID); ok {
			return tea.Batch(result.Cmd, cmd), true
		}
	}
	if result.Action != nil && result.Action.ID == "window.titleaction" {
		// Terminal and surface windows use the title action as their Dock button.
		if id, ok := ui.TerminalIDFromOverlay(ui.OverlayID(fw.ID)); ok {
			m.dockTerminal(id)
			return result.Cmd, result.Handled
		}
		if group, ok := paneGroupFromOverlay(ui.OverlayID(fw.ID)); ok {
			switch result.Action.Payload {
			case paneWindowNewTab:
				x, y := fw.Position()
				chrome := w.TitleChrome() // + is the first of the buttons
				rect := ui.Rect{X: x + chrome.ActionX, Y: y + chrome.Row, W: ui.TitleActionWidth, H: 1}
				return tea.Batch(result.Cmd, m.openMenuFor(rect, m.newTabMenu(group))), result.Handled
			case paneWindowMainTabs:
				m.moveWindowToMainTabs(group)
			default:
				m.dockPaneWindow(group)
			}
			return result.Cmd, result.Handled
		}
	}
	if result.Action != nil && result.Action.ID == ui.ActionTextPaste {
		target, _ := result.Action.Payload.(ui.ClipboardPasteTarget)
		deliver := nativePasteDelivery(target, func(pasted ui.EventResult) tea.Cmd {
			if m.windowManager == nil || m.windowManager.Window(fw.ID) != fw {
				return nil
			}
			fw.MarkContentDirty()
			return tea.Batch(pasted.Cmd, m.handleHostAction(windowScreenAction(fw, pasted.Action)))
		}, w.Host())
		return tea.Batch(result.Cmd, m.beginNativeClipboardPaste(target, fw, deliver)), result.Handled
	}
	result.Action = windowScreenAction(fw, result.Action)
	cmd := m.handleHostAction(result.Action)
	return tea.Batch(result.Cmd, cmd), result.Handled
}

func (m *App) forwardEventToWindowContent(fw *wm.FloatingWindow, msg tea.Msg) tea.Cmd {
	if fw == nil || fw.Content == nil {
		return nil
	}
	localMsg := m.translateToLocalMouse(msg, fw)
	if w, ok := fw.Content.(*ui.WindowFrameWidget); ok {
		cmd, _ := m.forwardNativeWindowContent(fw, w, localMsg)
		return cmd
	}
	// A drag that a ComponentWidget overlay's text field captured (find /
	// replace, palette filter, text prompt) keeps its motion and release in
	// that field until the button is released. Presses and keys keep their
	// overlay-specific owners.
	if cw, ok := fw.Content.(*ui.ComponentWidget); ok {
		switch localMsg.(type) {
		case tea.MouseWheelMsg:
			// Scrollable native popovers (including long pane-scope menus)
			// receive wheel by exact window hit, without pointer capture or
			// changing the focused shell owner.
			if cw.Host() == nil {
				return nil
			}
			result := cw.Host().Handle(localMsg)
			fw.MarkContentDirty()
			return result.Cmd
		case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		default:
			return nil
		}
		if cw.Host() == nil || !cw.Host().HasPointerCapture() {
			return nil
		}
		result := cw.Host().Handle(localMsg)
		fw.MarkContentDirty()
		return result.Cmd
	}
	if handler, ok := fw.Content.(interface{ HandleEvent(tea.Msg) tea.Cmd }); ok {
		cmd := handler.HandleEvent(localMsg)
		fw.MarkContentDirty()
		return cmd
	}
	return nil
}

func (m *App) handleAgentTabClose(index int) tea.Cmd {
	return m.closeMainTab(index, false)
}

// closeMainTab is the per-resource policy for both single and bulk closes.
// A batch closes only its targets and leaves navigation to the pane layout.
func (m *App) closeMainTab(index int, batch bool) tea.Cmd {
	tab, ok := m.Win.TabAt(index)
	if !ok || !tab.Closable || tab.Pinned && m.Win.TabCount() > 1 {
		return nil
	}
	// Release before a dirty-close modal captures its return focus. Otherwise
	// Cancel restores the tab control even though the close operation ended.
	m.releaseTabBarFocus()
	defer m.syncRootFocus()
	if tab.Resource.Kind == window.ResourceLocalDiff {
		m.removeLocalDiff(tab.ID, !batch)
		return nil
	}
	if tab.Resource.Kind == window.ResourceSettings {
		if !batch && m.isSettingsWindow(tab.Group) {
			return m.closeSettingsWindow(tab.Group)
		}
		if body := m.settings.tabs[tab.ID]; body != nil {
			return body.RequestClose().Cmd
		}
		return nil
	}
	if tab.Resource.Kind == window.ResourcePanel {
		if id, ok := terminalIDFromPanel(tab.Resource.ID); ok {
			if info, ok := m.terminalInfo(id); ok {
				m.placeTerminalInDock(info, false)
			}
			m.forceFrame()
			return nil
		}
		// Closing a surface's tab returns it to the dock, hidden.
		m.panes.setPlacement(tab.Resource.ID, placeDock)
		m.Win.CloseTabByID(tab.ID)
		m.handleTabSwitch()
		m.forceFrame()
		return nil
	}
	if tab.Resource.Kind == window.ResourceGitReview {
		m.removeGitReview(tab.ID, !batch)
		return nil
	}
	if isImageTab(&tab) {
		m.closeImageTab(tab.ID)
		return nil
	}
	if isModelTab(&tab) {
		m.closeModelTab(tab.ID)
		return nil
	}
	if isPDFTab(&tab) {
		m.closePDFTab(tab.ID)
		return nil
	}
	if isLargeTab(&tab) {
		return m.requestCloseLargeTab(tab.ID)
	}

	if m.isAgentTabTitle(tab.Title) {
		agentID := m.agentIDFromTabTitle(tab.Title)
		cmd := m.closeAgentTab(agentID, !batch)
		m.handleTabSwitch()
		m.showLauncherIfEmpty()
		return cmd
	}

	if m.isEditorTabTitle(tab.Title) {
		path := m.editorPathFromTabTitle(tab.Title)
		// Another view still shows the document: closing this one keeps all
		// text, history and unsaved edits, so no prompt is needed.
		if v := m.editorView(tab.ID); v != nil && len(m.documentViews(path)) > 1 {
			m.closeLinkedView(v)
			return nil
		}
		// If the tab has unsaved edits, prompt before destroying the buffer.
		// The prompt is the only gate: no mode or missing host may close a
		// dirty document silently. Otherwise close immediately.
		ed := m.EditorState.Editor
		if t, ok := m.EditorState.Tabs[path]; ok {
			ed = t.Editor
		}
		if ed != nil && ed.Modified() {
			m.showDirtyClosePrompt(path)
			return nil
		}
		m.closeEditorTabForce(path)
		return nil
	}

	m.Win.CloseTab(index)
	m.handleTabSwitch()
	m.showLauncherIfEmpty()
	return nil
}

// handleTabSwitch re-derives the active editor/agent view from the
// current window tab. Called on every tab change (open, close,
// switch). Both activeEditorView and activeAgentView are *always*
// cleared at the start so that closing the last tab correctly falls
// back to the launcher view; leaving them stale when no tab is
// active would break the renderer's region classification and cause
// Ctrl+Q to attempt a no-op close instead of quitting.
func (m *App) handleTabSwitch() {
	if m.voice.running() && m.voice.job == nil && m.voice.agentID != m.activeAgentTabID() {
		m.stopVoice()
	}
	prevEditorPath := m.EditorState.ActiveView
	prevEditor := m.EditorState.Editor
	prevAgentID := m.AgentView.ActiveID()
	m.releaseAbsorbedViews()
	m.noteLeavingPlace()
	defer m.syncNavigationHistory()
	defer m.bindMainPaneFocus()
	defer func() {
		if m.composer.attachmentOpen != nil && m.composer.attachmentOpen.agentID != m.AgentView.ActiveID() {
			m.composer.cancelAttachmentOpen()
		}
		if prevEditorPath != m.EditorState.ActiveView || prevEditor != m.EditorState.Editor {
			if prevEditor != nil {
				prevEditor.BreakUndoGroup()
			}
			if m.EditorState.Editor != nil {
				m.EditorState.Editor.BreakUndoGroup()
			}
		}
		if prevEditorPath != m.EditorState.ActiveView && m.ws.LSPMgr() != nil {
			path := ""
			if m.EditorState.ActiveView != "" && m.EditorState.Editor != nil && !isAttachmentWindowPath(m.EditorState.ActiveView) {
				path = m.EditorState.Editor.FilePath()
			}
			m.ws.LSPMgr().SetActiveFile(path)
		}
		if prevEditorPath != m.EditorState.ActiveView || prevEditor != m.EditorState.Editor || prevAgentID != m.AgentView.ActiveID() {
			m.closeCompletionPopup()
			m.closeOutlinePopup()
			m.closeNavigation()
		}
		// A chat search is bound to the conversation it describes, exactly as
		// the editor's window is bound to its buffer.
		if prevAgentID != m.AgentView.ActiveID() || m.EditorState.ActiveView != "" {
			m.closeChatFind()
		}
	}()
	defer m.openNextAgentPrompt()
	// Always reset before re-deriving. This is the single source of
	// truth for which view is active.
	m.EditorState.ActiveView, m.EditorState.ActiveTab = "", 0
	m.AgentView.ClearActive()

	activeTab := m.Win.ActiveTab()
	if activeTab == nil {
		// Closing the last tab returns to launcher. No editor owns the
		// view anymore, so a bound popover cannot stay mounted either.
		m.closeFindReplaceForTab(prevEditorPath, "")
		return
	}
	if activeTab.Resource.Kind == window.ResourceGitReview || activeTab.Resource.Kind == window.ResourceLocalDiff || activeTab.Resource.Kind == window.ResourcePanel || activeTab.Resource.Kind == window.ResourceSettings {
		if activeTab.Resource.Kind == window.ResourcePanel {
			m.syncWorkspacePanels()
		}
		if page := m.settings.tabs[activeTab.ID]; page != nil {
			m.settings.last = page
		}
		m.closeFindReplaceForTab(prevEditorPath, "")
		return
	}

	if m.isAgentTabTitle(activeTab.Title) {
		agentID := m.agentIDFromTabTitle(activeTab.Title)
		m.panes.lastAgent = agentID
		m.AgentView.SetActive(agentID)
		m.ActivateSessionByAgent(agentID)
		m.maybeHydrateComposerDraft()
		// Projection caches are source-version owned. Focus changes never make
		// retained message pixels stale; SyncFromWorkspace invalidates only rows
		// whose canonical conversation version changed.
		m.closeFindReplaceForTab(prevEditorPath, "")
		return
	}

	if m.isEditorTabTitle(activeTab.Title) {
		// The view's editor was created once when the view opened and lives
		// for the lifetime of the tab; switching never reloads the file.
		view := m.editorView(activeTab.ID)
		if view == nil {
			m.closeFindReplaceForTab(prevEditorPath, "")
			return
		}
		path := view.Path
		m.panes.lastEditorPath = path
		m.EditorState.ActiveView, m.EditorState.ActiveTab = path, view.Tab
		m.EditorState.Editor = view.Editor
		if prevEditor != view.Editor {
			m.closeFindReplaceForTab(prevEditorPath, "")
		} else {
			m.closeFindReplaceForTab(prevEditorPath, path)
		}
		if prevEditorPath != path || prevEditor != view.Editor {
			m.editor.markGitStaleNow()
		}
		return
	}

	// No tab recognized (e.g. launcher): the find/replace popover has no
	// owning editor view anymore, so it cannot stay open.
	m.closeFindReplaceForTab(prevEditorPath, "")
}

// openFilePicker opens Attach files for one composer. The chosen files
// attach to that draft, even when another draft gains focus meanwhile.
func (m *App) openFilePicker(target composerTarget) {
	root := m.ws.RootPath()
	if root == "" {
		root, _ = m.workingDir()
	}
	m.openPicker(root, filepickerscreen.ModeFile)
	m.composer.attachTarget = target
}

func (m *App) openPicker(root string, mode filepickerscreen.Mode) {
	m.openPickerFor(root, mode, nil)
}

func (m *App) openPickerFor(root string, mode filepickerscreen.Mode, choice *settingsui.CertificateFileMsg) {
	// A picker for this workspace ends folder navigation on another computer.
	m.releaseRemoteFolders()
	m.panes.filePicker = nil
	m.composer.attachTarget = composerTarget{}
	if m.FilePicker == nil {
		m.FilePicker = filepickerscreen.New(m.Theme)
	}
	m.invalidatePathSearch(m.FilePicker)
	m.invalidateDirectoryAsyncLoad(m.FilePicker)
	m.overlayHost.Close(ui.OverlayFilePicker)
	m.FilePicker.Open(root, mode, nil)
	m.settings.fileChoice = choice
	if choice != nil {
		m.FilePicker.ChooseSingleFile()
	}
	cmd := m.beginDirectoryAsyncLoad(m.FilePicker, root)
	m.setMode(ModeFilePicker)
	m.runDetachedAsyncCmd(cmd)
}

func pickerEntries(entries []pathbrowse.DirectoryEntry) []filepickerscreen.Entry {
	result := make([]filepickerscreen.Entry, 0, len(entries))
	for _, entry := range entries {
		result = append(result, filepickerscreen.Entry{Name: entry.Name, Path: entry.Path, IsDir: entry.IsDir, ModTime: entry.ModTime, Size: entry.Size})
	}
	return result
}

func (m *App) workingDir() (string, error) {
	return os.Getwd()
}

func tickCmd() tea.Cmd { return clockTickCmd(agentstate.IdleTickInterval) }

func clockTickCmd(delay time.Duration) tea.Cmd {
	return tea.Tick(delay, func(at time.Time) tea.Msg { return TickMsg(at) })
}

// Model pickers show the core's explanation, not its protocol fault code.
// planUsageProblem is the user sentence of a failed plan usage read or
// reset. The core sends a complete sentence; a transport failure does not.
func planUsageProblem(err error) string {
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
		return fault.Message
	}
	if problem, ok := errors.AsType[provider.PlanUsageError](err); ok {
		return problem.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The account did not answer in time. Try again."
	}
	return "Crude cannot reach the core. Try again."
}

func modelListProblem(err error) string {
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
		return fault.Message
	}
	return err.Error()
}
