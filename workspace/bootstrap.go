package workspace

// bootstrap.go handles the backend session lifecycle for a workspace.
//
// The workspace owns all sessions for one project. This file provides:
// - Backend session creation and resumption
// - Conversation history hydration into the TUI
// - Message format conversion (sessiondb → TUI display format)
// - Workspace-scoped session listing and deletion
//
// The app layer creates a workspace and starts the TUI. It never touches
// session internals directly.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"crude/internal/damagedsession"
	"crude/workspace/agentstate"
	"crude/workspace/projectstore"
	"crude/workspace/subpane"
	"crude/workspace/transcript"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
)

// Bootstrap creates or resumes a backend session for this workspace.
// When resumeID is empty, a new session is created. Prefer leaving the
// launcher to call CreateSession/ResumeSession so multi-session works
// without a dummy session at startup.
func (w *Workspace) Bootstrap(cfg *session.Config, homeDir string, resumeID string) (*Session, error) {
	var fs *Session
	var err error

	if resumeID != "" {
		fs, err = w.ResumeSession(resumeID, cfg, homeDir)
		if err != nil {
			w.Logger.Warn("WORKSPACE", "resume_failed", "id", resumeID, "error", err.Error())
			return nil, fmt.Errorf("resume session: %w", err)
		}
	} else {
		fs, err = w.CreateSession(cfg, homeDir)
	}

	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}

	return fs, nil
}

// CreateSession creates a new AI conversation in this workspace.
// The session DB, logs, and reports are stored under the workspace folder.
func (w *Workspace) CreateSession(cfg *session.Config, homeDir string) (*Session, error) {
	op, err := w.prepareSessionLifecycle("", cfg, homeDir, false)
	if err != nil {
		return nil, err
	}
	result := op.Run(context.Background())
	if result.Err != nil {
		return nil, result.Err
	}
	w.installSessionLifecycle(result)
	return result.owner, nil
}

// ResumeSession loads an existing workspace-scoped session by ID.
func (w *Workspace) ResumeSession(sessionID string, cfg *session.Config, homeDir string) (*Session, error) {
	op, err := w.prepareSessionLifecycle(sessionID, cfg, homeDir, false)
	if err != nil {
		return nil, err
	}
	result := op.Run(context.Background())
	if result.Err != nil {
		return nil, result.Err
	}
	op.recordOpen(context.Background(), &result)
	w.installSessionLifecycle(result)
	return result.owner, nil
}

// addSession registers a frontend session in the canonical collections.
func (w *Workspace) addSession(fs *Session) {
	if fs.backend != nil {
		fs.backend.SetModelSwitchContext(w.appDefaults.UI.ModelSwitchContext)
	}
	w.Sessions = append(w.Sessions, fs)
	w.SessionsByID[fs.SessionID] = fs
}

// HydrateSession loads conversation history into the explicitly owned frontend
// session. Hydration restores saved state without reviving execution.
func (w *Workspace) HydrateSession(sessionID string) {
	frontend := w.SessionsByID[sessionID]
	if frontend == nil || frontend.backend == nil || frontend.hydrated || frontend.AgentID == "" {
		return
	}
	views := w.prepareSessionHydration(context.Background(), frontend, frontend.AgentID)
	w.installSessionHydration(frontend, views)
}

func (w *Workspace) prepareSessionHydration(ctx context.Context, frontend *Session, agentID string) []conversation.Message {
	var views []conversation.Message
	paged := false
	if frontend.backend.UsesIndexedArchive() {
		page, before, err := ReadArchivedChat(frontend.DB, frontend.SessionID, nil, 128)
		if err == nil {
			views, frontend.HistoryBefore, paged = page, before, true
		} else {
			w.Logger.Warn("WORKSPACE", "history_page_failed", "error", err.Error())
		}
	}
	if !paged {
		views = ConvertMessagesForDisplay(frontend.backend.MessagesWithMeta())
	}
	compactions := frontend.backend.CompactionRecords("")
	frontend.restoreContextCheckpoints(agentID, compactions)
	// What is older than the first page comes with the page it belongs to.
	var span chatSpan
	if frontend.HistoryBefore != nil {
		from, err := sessiondb.TranscriptTime(frontend.DB, *frontend.HistoryBefore)
		if err != nil {
			w.Logger.Warn("WORKSPACE", "history_page_time_failed", "error", err.Error())
		}
		span.from = from
	}
	views = w.hydrateRecoveryViews(views, frontend, span)
	views = appendChatRecords(views, span, compactions, frontend.backend.StatusRows())

	if db := frontend.DB; db != nil {
		if records, err := sessiondb.ListUsageRecords(db); err == nil {
			frontend.usageMu.Lock()
			frontend.usage = usageLedger{}
			for _, record := range records {
				frontend.usage.put(record)
			}
			frontend.usageMu.Unlock()
		} else {
			w.Logger.Warn("WORKSPACE", "usage_hydrate_failed", "error", err.Error())
		}
		if refs, err := sessiondb.LoadPromptReferences(db); err == nil && frontend.RefStore != nil {
			for _, ref := range refs {
				frontend.RefStore.AddExisting(ref)
			}
		}
	}
	var archived func(string) (bool, error)
	if frontend.HistoryBefore != nil {
		archived = func(id string) (bool, error) { return sessiondb.TranscriptHasMessage(frontend.DB, id) }
	}
	return orderRestoredTranscriptWithArchive(ctx, frontend.backend.CollaborationStore(), agentID, views, w.Logger, span, archived)
}

func (w *Workspace) installSessionHydration(frontend *Session, views []conversation.Message) {
	node := w.RegisterAgentRoot(frontend.AgentID)
	if node == nil || node.State == nil {
		return
	}
	if len(views) > 0 {
		for _, view := range views {
			node.State.Messages.AppendMessage(conversation.CloneMessage(view))
		}
		node.State.Messages.MarkStreamingToolsCancelled()
		node.State.Messages.MarkAllThinkingInterrupted()
	}
	// Prompts queued behind a compaction survive restart as pending rows; a
	// passive resume never runs them until the owner next admits input.
	if frontend.backend != nil {
		for _, queued := range frontend.backend.QueuedInputs() {
			node.State.Messages.AppendMessageIfAbsent(queuedInputMessage(queued.Input.InternalID, queued.Input, queued.QueuedAt))
		}
	}
	frontend.hydrated = true
	w.agentRevision++
}

// HydrateSubAgents rebuilds completed review and unfinished recovery surfaces
// under the root. Hydration never revives execution.
func (w *Workspace) HydrateSubAgents(parentID string) []string {
	if w == nil || w.AgentMgr == nil || w.PaneMgr == nil || w.AgentMgr.Node(parentID) == nil {
		return nil
	}
	frontendSession := w.sessionForAgent(parentID)
	if frontendSession == nil || frontendSession.backend == nil {
		return nil
	}
	snapshots := frontendSession.backend.CompletedSubAgentSnapshots()
	snapshots = append(snapshots, frontendSession.backend.PendingSubAgentSnapshots()...)
	return w.installPreparedSubAgents(parentID, frontendSession,
		prepareSubAgentViews(context.Background(), snapshots, frontendSession.backend.CollaborationStore(), w.Logger))
}

type preparedSubAgent struct {
	snapshot session.SubAgentSnapshot
	views    []conversation.Message
}

func prepareSubAgentViews(ctx context.Context, snapshots []session.SubAgentSnapshot, board *collaboration.Store, log Logger) []preparedSubAgent {
	prepared := make([]preparedSubAgent, 0, len(snapshots))
	for _, snapshot := range snapshots {
		// The result is historical evidence. The Board owns the current name.
		if board != nil {
			if child, err := board.Agent(ctx, string(snapshot.Result.AgentID)); err == nil {
				snapshot.Result.Name = child.Name
			}
		}
		views := ConvertMessagesForDisplay(snapshot.Messages)
		for _, record := range snapshot.Compactions {
			views = append(views, compactionRecordView(record))
		}
		views = orderRestoredTranscript(ctx, board, string(snapshot.Result.AgentID), views, log)
		prepared = append(prepared, preparedSubAgent{snapshot: snapshot, views: views})
	}
	return prepared
}

func (w *Workspace) installPreparedSubAgents(parentID string, frontendSession *Session, prepared []preparedSubAgent) []string {
	var hydrated []string
	for _, item := range prepared {
		snapshot := item.snapshot

		result := snapshot.Result
		id := string(result.AgentID)
		if id == "" || w.AgentMgr.Node(id) != nil {
			continue
		}
		label := result.Name
		if label == "" {
			label = CategoryDisplayName(result.Category)
		}
		if label == "" {
			label = id
		}
		pane := w.PaneMgr.Ensure(id, subpane.PaneAgent, label)
		paneViews := item.views
		for _, view := range paneViews {
			pane.Messages.AppendMessage(conversation.CloneMessage(view))
		}
		if len(pane.Messages.Messages()) == 0 && (result.SummaryGist != "" || result.ReportID != "") {
			content := result.SummaryGist
			if result.ReportID != "" {
				if content != "" {
					content += "\n\n"
				}
				content += fmt.Sprintf("Report: %s · revision %d", result.ReportID, result.ReportRevision)
			}
			pane.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: content, Time: time.Now()})
		}
		if result.DurationMs > 0 {
			pane.StartTime = time.Now().Add(-time.Duration(result.DurationMs) * time.Millisecond)
		}
		pane.TokenCount = result.PromptTokens + result.CompTokens
		pane.Status = string(result.Status)
		pane.Collapse()

		state := agentstate.New(id, pane.Messages, w.Logger)
		state.Completed = true
		state.Status = string(result.Status)
		if state.Status == "" {
			state.Status = "completed"
		}
		if snapshot.Recovery != nil {
			state.Completed = false
			state.Recovery = *snapshot.Recovery
			state.Status = string(snapshot.Recovery.State)
			pane.Status = state.Status
			pane.Messages.UpdateRecovery(*snapshot.Recovery)
		}
		model := snapshot.Model
		if model == "" {
			model = frontendSession.backend.ModelName()
		}
		node := w.AgentMgr.AddSubAgent(id, parentID, label, model, result.Category, state)
		if node == nil {
			w.PaneMgr.Remove(id)
			continue
		}
		frontendSession.restoreContextCheckpoints(id, snapshot.Compactions)
		hydrated = append(hydrated, id)
	}
	return hydrated
}

// ── Backend Session Accessors

// BackendSession returns the underlying backend for the specified session.
func (w *Workspace) BackendSession(sessionID string) *session.Session {
	if frontend := w.SessionsByID[sessionID]; frontend != nil {
		return frontend.backend
	}
	return nil
}

// HandleSettingsSaveForSession is the serialized, synchronous domain path.
// UI callers prepare on their owner thread, run off-thread, then apply the result.
func (w *Workspace) HandleSettingsSaveForSession(sessionID string, settings setting.Settings) error {
	operation, err := w.PrepareSessionSettingsSave(sessionID, settings)
	if err != nil {
		return err
	}
	result := operation.Run()
	w.ApplySessionSettingsResult(result)
	return result.Err
}

// WorkspaceAgentDefaults returns the effective defaults shown by the
// persistent settings dialog.
func (w *Workspace) WorkspaceAgentDefaults() setting.Agents {
	if w.sessionCfg == nil {
		return setting.Agents{}
	}
	return session.ConfigToSettings(w.sessionCfg).Agents
}

// applyProviderSettings installs provider connection defaults without changing any
// existing session's selected account. Persistence belongs to SaveAppSettings.
func (w *Workspace) applyProviderSettings(settings setting.App) {
	if w.sessionCfg == nil {
		return
	}
	w.sessionCfg.Accounts = cloneAccounts(settings.Accounts)
}

// HandleFetchModels lists models for an explicitly selected account. It never
// borrows the active tab's credentials or another account's default.
func (w *Workspace) HandleFetchModels(providerID, accountID, baseURL, standardID string) ([]setting.ModelEntry, error) {
	return w.PrepareAccountModels(providerID, accountID, baseURL, standardID)(context.Background())
}

// HandleCompactForAgent compacts only the session captured when the slash
// command was submitted.
func (w *Workspace) HandleCompactForAgent(agentID string) conversation.CompactResultMsg {
	prepared, result := w.PrepareCompactForAgent(agentID, nil)
	if prepared.Run == nil {
		return result
	}
	return prepared.Run()
}

// AgentCommands returns the slash commands that the agent program behind an
// agent offers. It can read a file, so shells call it from a command.
func (w *Workspace) AgentCommands(agentID string) []conversation.AgentCommand {
	if w == nil {
		return nil
	}
	sess := w.sessionForAgent(agentID)
	if sess == nil || sess.backend == nil {
		return nil
	}
	return sess.backend.AgentCommands(agentID)
}

// PrepareCompactForAgent registers lifecycle ownership synchronously so the
// TUI can paint and cancel the operation before its tea.Cmd begins I/O.
func (w *Workspace) PrepareCompactForAgent(agentID string, target *collaboration.Agent) (session.PreparedCompaction, conversation.CompactResultMsg) {
	const unavailable = "This agent has no open session. Context was not compacted."
	if w == nil || w.AgentMgr == nil {
		return session.PreparedCompaction{}, conversation.CompactResultMsg{Error: unavailable}
	}
	node := w.AgentMgr.Node(agentID)
	if node == nil {
		return session.PreparedCompaction{}, conversation.CompactResultMsg{Error: unavailable}
	}
	if sess := w.sessionForAgent(agentID); sess != nil && sess.backend != nil {
		var prepared session.PreparedCompaction
		var result conversation.CompactResultMsg
		if target != nil {
			if target.ID != agentID || (node.Parent != nil) != (target.ParentID != "") {
				return session.PreparedCompaction{}, conversation.CompactResultMsg{Error: unavailable}
			}
			prepared, result = sess.backend.PrepareControlledCompaction(*target)
		} else if node.Parent != nil {
			return session.PreparedCompaction{}, conversation.CompactResultMsg{Error: "Child agents compact their context automatically. Run /compact in the main agent tab."}
		} else {
			prepared, result = sess.backend.PrepareCompaction(agentID)
		}
		if prepared.Run == nil && result.OperationID != "" {
			w.MarkCompactionQueued(agentID, result.OperationID)
		}
		return prepared, result
	}
	return session.PreparedCompaction{}, conversation.CompactResultMsg{Error: unavailable}
}

// MarkCompactionQueued retains the turn's current activity and Stop target.
func (w *Workspace) MarkCompactionQueued(agentID, operationID string) {
	if node := w.AgentMgr.Node(agentID); node != nil {
		node.State.Messages.UpdateTurnStatus(transcript.TurnStatus{Phase: conversation.CompactionQueued, OperationID: operationID})
		w.agentRevision++
	}
}

// humanName is how the human appears to people and agents: their username.
// The event's OriginHuman, not the name, tells models it is the user.
func (w *Workspace) humanName() string {
	if w.Username != "" {
		return w.Username
	}
	return "user"
}

// PlanModeForAgent reports Plan mode of the session that owns agentID.
func (w *Workspace) PlanModeForAgent(agentID string) bool {
	sess := w.sessionForAgent(agentID)
	return sess != nil && sess.backend != nil && sess.backend.PlanMode()
}

// PrepareSetPlanMode resolves the owning session on the workspace owner; the
// returned persistence runs off it. Plan mode applies from the next turn.
func (w *Workspace) PrepareSetPlanMode(agentID string, enabled bool) (func() error, error) {
	sess := w.sessionForAgent(agentID)
	if sess == nil || sess.backend == nil {
		return nil, errors.New("no session owns this agent")
	}
	backend := sess.backend
	return func() error { return backend.SetPlanMode(enabled) }, nil
}

// SetPlanModeForAgent is PrepareSetPlanMode run in place, for callers already
// off the owner thread.
func (w *Workspace) SetPlanModeForAgent(agentID string, enabled bool) error {
	run, err := w.PrepareSetPlanMode(agentID, enabled)
	if err != nil {
		return err
	}
	return run()
}

// ReviewOverrideForAgent reads the approval preference of the owning session.
func (w *Workspace) ReviewOverrideForAgent(id string) string {
	if owner := w.sessionForAgent(id); owner != nil && owner.backend != nil {
		return owner.backend.ReviewOverride()
	}
	return ""
}

// PrepareAgentReview captures the exact session before the worker changes it.
func (w *Workspace) PrepareAgentReview(id, sessionID, mode string) func(context.Context) error {
	owner := w.sessionForAgent(id)
	if owner == nil || owner.SessionID != sessionID || owner.backend == nil {
		return nil
	}
	backend := owner.backend
	return func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return backend.SetReviewOverride(mode)
	}
}

// PrepareChildConnection captures the child's own parent and session, never
// the active tab's root configuration.
func (w *Workspace) PrepareChildConnection(id, sessionID string, choice conversation.TurnIdentity) func(context.Context) error {
	node, owner := w.AgentMgr.Node(id), w.sessionForAgent(id)
	if owner == nil || owner.SessionID != sessionID || owner.backend == nil || node == nil || node.Parent == nil || node.State == nil || node.State.TurnIdentity.Generation != choice.Generation {
		return nil
	}
	backend, parent := owner.backend, node.Parent.ID
	return func(ctx context.Context) error { return backend.ConfigureChildConnection(ctx, parent, id, choice) }
}

// SetYoloForAgent updates the owning session's live safety policy.
func (w *Workspace) SetYoloForAgent(agentID string, enabled bool) bool {
	if sess := w.sessionForAgent(agentID); sess != nil && sess.backend != nil {
		sess.backend.SetYolo(enabled)
		return sess.backend.YoloEnabled() == enabled
	}
	return false
}

// YoloForAgent reports the owning session's current live safety policy.
func (w *Workspace) YoloForAgent(agentID string) bool {
	if sess := w.sessionForAgent(agentID); sess != nil && sess.backend != nil {
		return sess.backend.YoloEnabled()
	}
	return false
}

// AgentTurnActive reports the backend lifecycle for the session owning agentID.
func (w *Workspace) AgentTurnActive(agentID string) bool {
	if sess := w.sessionForAgent(agentID); sess != nil && sess.backend != nil {
		return sess.backend.IsTurnActive()
	}
	if w.AgentMgr != nil {
		if node := w.AgentMgr.Node(agentID); node != nil && node.State != nil {
			return node.State.IsActive()
		}
	}
	return false
}

// CancelSubAgent cancels a specific sub-agent by ID.
func (w *Workspace) CancelSubAgent(agentID string) {
	sess := w.sessionForAgent(agentID)
	if sess == nil || sess.backend == nil {
		return
	}
	runner := sess.backend.SubAgentRunner()
	if runner != nil {
		if handle, ok := runner.Manager().Active(turnloop.AgentID(agentID)); ok {
			handle.Cancel()
		}
	}
}

// CancelAgent requests cancellation for one exact runtime generation. Submission
// is not proof the control applied; the owner publishes the authoritative outcome.
func (w *Workspace) CancelAgent(agentID string) {
	if w == nil || agentID == "" {
		return
	}
	if frontend := w.SessionsByAgent[agentID]; frontend != nil && frontend.backend != nil {
		frontend.backend.CancelCompaction(agentID)
	}
	w.cancelAgentTurn(agentID, 0)
}

// CancelAgentWork routes a Stop from the current workspace state. An exclusive
// session compaction is independent of the model turn. Turn-owned compaction
// stops with the turn, and an accepted request waiting for that turn may follow it.
func (w *Workspace) CancelAgentWork(agentID string) bool {
	node := w.AgentMgr.Node(agentID)
	if node == nil || node.State == nil {
		return false
	}
	active := node.State.ActiveCompaction
	if active.OperationID != "" && agentstate.IsSessionCompactionTrigger(active.Trigger) {
		owner := w.SessionsByAgent[agentID]
		return owner != nil && owner.backend != nil && owner.backend.CancelCompactionOperation(agentID, active.OperationID)
	}
	return w.cancelAgentTurn(agentID, node.State.TurnIdentity.Generation)
}

func (w *Workspace) cancelAgentTurn(agentID string, generation uint64) bool {
	// Never look up a root's current run after cancellation. That slot can
	// already belong to a replacement when the audit event is published.
	var run collaboration.Run
	stopped := false
	if frontend := w.SessionsByAgent[agentID]; frontend != nil && frontend.backend != nil && frontend.AgentID == agentID {
		stopped, run = frontend.backend.CancelOrchestrator(agentID, generation)
		if !stopped || run.ID == "" || w.Collaboration == nil {
			return stopped
		}
	} else {
		// Children receive the versioned journal control on their own runtime.
		if w.Collaboration == nil {
			return false
		}
		participant, err := w.Collaboration.Agent(context.Background(), agentID)
		if err != nil || participant.ParentID == "" || participant.CurrentRunID == "" {
			return false
		}
		run, err = w.Collaboration.Run(context.Background(), participant.CurrentRunID)
		if err != nil || run.AgentID != agentID || run.State.Terminal() {
			return false
		}
	}
	_, err := w.Collaboration.Publish(context.Background(), collaboration.PublishRequest{
		SenderID:       "human",
		SenderName:     w.humanName(),
		IdempotencyKey: fmt.Sprintf("human-control:%s:cancel:%d", run.ID, run.Version),
		RecipientIDs:   []string{agentID},
		Origin:         collaboration.OriginHuman,
		Kind:           collaboration.EventLifecycleControl,
		Body:           "Cancel requested by the user.",
		RunID:          run.ID,
		References: []collaboration.Reference{{
			Kind: "control", ID: "cancel", Revision: int(run.Version),
		}},
	})
	if err != nil && w.Logger != nil {
		w.Logger.Warn("WORKSPACE", "stop_control_publish_failed", "agent_id", agentID, "run_id", run.ID, "error", err.Error())
	}
	return stopped || err == nil
}

// SubmitAgentInput registers a cancellable turn with the owning backend before
// the TUI projects the optimistic user message.
func (w *Workspace) SubmitAgentInput(agentID string, input provider.UserInput) bool {
	if w == nil || w.Collaboration == nil || agentID == "" {
		return false
	}
	participant, err := w.Collaboration.Agent(context.Background(), agentID)
	if err != nil || participant.ParentID != "" || participant.CurrentRunID != "" ||
		participant.State != collaboration.AgentAvailable ||
		participant.Presence != collaboration.RuntimeAttached {
		return false
	}
	if sess := w.SessionsByID[participant.SessionID]; sess != nil && sess.backend != nil {
		return sess.backend.SubmitInput(agentID, input)
	}
	return false
}

const (
	InputAdmissionAccepted            = session.InputAdmissionAccepted
	InputAdmissionRejected            = session.InputAdmissionRejected
	InputAdmissionPreservationPending = session.InputAdmissionPreservationPending
	InputAdmissionQueued              = session.InputAdmissionQueued
	InputAdmissionSteered             = session.InputAdmissionSteered
)

// PrepareAgentInputAdmission reserves an exact owner/generation without I/O.
// Frontends call it while handling the submit gesture, then run the matching
// commit in a command before projecting or clearing the accepted draft.
func (w *Workspace) PrepareAgentInputAdmission(agentID string, input provider.UserInput, draftRevision uint64) (*session.InputAdmissionIntent, error) {
	if w == nil || agentID == "" {
		return nil, session.ErrInputSessionUnavailable
	}
	frontend := w.SessionsByAgent[agentID]
	if frontend == nil || frontend.backend == nil {
		return nil, session.ErrInputSessionUnavailable
	}
	return frontend.backend.PrepareInputAdmission(agentID, input, draftRevision)
}

// CommitAgentInputAdmission performs the durable publication off the UI thread.
func (w *Workspace) CommitAgentInputAdmission(ctx context.Context, intent *session.InputAdmissionIntent) session.InputAdmissionResult {
	if w == nil || intent == nil {
		return session.InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: session.InputAdmissionPreLocalRejection,
			Err: fmt.Errorf("input admission intent is unavailable")}
	}
	frontend := w.SessionsByAgent[intent.AgentID]
	if frontend == nil || frontend.backend == nil {
		return session.InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: session.InputAdmissionPreLocalRejection,
			Err: fmt.Errorf("input owner is unavailable")}
	}
	return frontend.backend.CommitInputAdmission(ctx, intent)
}

// SteerAgent publishes genuine human steering to one exact active run. Durable
// delivery, epoch fencing and context admission are owned by Collaboration.
func (w *Workspace) SteerAgent(agentID string, input provider.UserInput) bool {
	_, accepted, _ := w.AdmitAgentSteering(agentID, input)
	return accepted
}

// AdmitAgentSteering distinguishes a confirmed no-effect refusal from an
// unavailable/uncertain persistence result. Only the former permits the shell
// to route an unchanged send gesture through ordinary input admission.
func (w *Workspace) AdmitAgentSteering(agentID string, input provider.UserInput) (session.InputAdmissionReceipt, bool, error) {
	if w == nil || w.Collaboration == nil || agentID == "" || input.InternalID == "" {
		return session.InputAdmissionReceipt{}, false, nil
	}
	// Only a live turn takes steering. Ask the runtime first: an idle agent
	// answers without the database, which many starting agents keep busy.
	live := w.sessionForAgent(agentID)
	if live == nil || live.backend == nil {
		return session.InputAdmissionReceipt{}, false, nil
	}
	generation, ok := live.backend.SteerableTurn(agentID)
	if !ok {
		return session.InputAdmissionReceipt{}, false, nil
	}
	participant, err := w.Collaboration.Agent(context.Background(), agentID)
	if err != nil {
		if errors.Is(err, collaboration.ErrNotFound) {
			return session.InputAdmissionReceipt{}, false, nil
		}
		return session.InputAdmissionReceipt{}, false, err
	}
	if participant.State != collaboration.AgentAvailable ||
		participant.Presence != collaboration.RuntimeAttached ||
		participant.CurrentRunID == "" {
		return session.InputAdmissionReceipt{}, false, nil
	}
	run, err := w.Collaboration.Run(context.Background(), participant.CurrentRunID)
	if err != nil {
		return session.InputAdmissionReceipt{}, false, err
	}
	if run.AgentID != agentID || run.RuntimeEpoch != participant.RuntimeEpoch || run.State.Terminal() {
		return session.InputAdmissionReceipt{}, false, nil
	}
	references := []collaboration.Reference{{Kind: "history_message", ID: input.InternalID}}
	for _, id := range input.ReferenceIDs {
		if id != "" {
			references = append(references, collaboration.Reference{Kind: "prompt_reference", ID: id})
		}
	}
	if input.QuestionID != "" {
		references = append(references, collaboration.Reference{Kind: "question", ID: input.QuestionID})
	}
	owner := w.sessionForAgent(agentID)
	if owner == nil || owner.backend == nil {
		return session.InputAdmissionReceipt{}, false, nil
	}
	published, err := owner.backend.PublishHumanSteering(context.Background(), agentID, collaboration.PublishRequest{
		SenderID:        "human",
		SenderName:      w.humanName(),
		IdempotencyKey:  "human-steering:" + agentID + ":" + input.InternalID,
		RecipientIDs:    []string{agentID},
		Origin:          collaboration.OriginHuman,
		Kind:            collaboration.EventHumanSteering,
		Body:            input.Text,
		RequestID:       participant.CurrentRequestID,
		RunID:           participant.CurrentRunID,
		References:      references,
		InputContext:    input.ContextParts,
		AttachmentSpans: input.AttachmentSpans,
	})
	if err != nil {
		if errors.Is(err, collaboration.ErrUnavailable) {
			return session.InputAdmissionReceipt{}, false, nil
		}
		return session.InputAdmissionReceipt{}, false, err
	}
	if node := w.AgentMgr.Node(agentID); node != nil && node.State != nil {
		var labels []string
		if owner := w.SessionForAgent(agentID); owner != nil && owner.RefStore != nil {
			for _, id := range input.ReferenceIDs {
				if ref, ok := owner.RefStore.Reference(id); ok && ref.Active() {
					labels = append(labels, ref.DisplayName())
				}
			}
		}
		node.State.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: input.InternalID,
			Role: conversation.RoleUser, Origin: provider.OriginHumanSteering, Content: input.DisplayContent(),
			ReferenceLabels: labels, Attachments: inputAttachmentTargets(owner, input), Time: published.Event.CreatedAt, PendingSteering: true})
		w.agentRevision++
	}
	return session.InputAdmissionReceipt{SessionID: owner.SessionID, AgentID: agentID, InputID: input.InternalID,
		TurnGeneration: generation, OwnerEpoch: participant.RuntimeEpoch, AcceptedAt: published.Event.CreatedAt,
		EventID: published.Event.ID, RunID: published.Event.RunID}, true, nil
}

// CloseAgent is the synchronous entry point for a local workspace. The core
// runs the same operation on a worker and applies its result on the owner.
func (w *Workspace) CloseAgent(agentID string) {
	if op := w.PrepareAgentClose(agentID); op != nil {
		op.Run()
		w.ApplyAgentClose(op)
	}
}

// AgentCloseOperation captures the exact runtime and registry for a close.
// Closing a root joins the session before publishing its saved history.
type AgentCloseOperation struct {
	private     *SessionClear
	agentID     string
	owner       *Session
	database    *DB
	root        string
	registryOp  string
	registryErr error
}

// PrepareAgentClose captures ownership before stopping the agent. The core
// keeps session opens fenced until ApplyAgentClose releases the old owner.
func (w *Workspace) PrepareAgentClose(agentID string) *AgentCloseOperation {
	op := w.captureAgentClose(agentID)
	if op == nil {
		return nil
	}
	if w.AgentMgr.Node(agentID).Parent != nil {
		w.CancelSubAgent(agentID)
		return op
	}
	// Closing an owner is not a user Stop of its compaction. Keep any
	// acknowledged, unstarted input for passive resume.
	if op.owner != nil && op.owner.backend != nil {
		op.owner.backend.CancelCompaction("")
	}
	w.cancelAgentTurn(agentID, 0)
	return op
}

func (w *Workspace) captureAgentClose(agentID string) *AgentCloseOperation {
	node := w.AgentMgr.Node(agentID)
	if node == nil {
		return nil
	}
	op := &AgentCloseOperation{agentID: agentID, database: w.WorkspaceDB, root: w.RootPath}
	if node.Parent != nil {
		return op
	}
	op.owner = w.sessionForAgent(agentID)
	if op.owner != nil && op.owner.Incognito {
		op.private = w.incognitoClear(op.owner.SessionID)
	}
	return op
}

// PrepareUnusedAgentClose captures a newly created root without issuing Stop.
// The backend must still prove emptiness under its admission lease.
func (w *Workspace) PrepareUnusedAgentClose(id string) *AgentCloseOperation {
	owner := w.SessionsByAgent[id]
	if !owner.UnusedRoot(w.AgentMgr.Node(id)) || owner.backend == nil ||
		owner.RefStore != nil && len(owner.RefStore.ListReferences()) != 0 {
		return nil
	}
	return w.captureAgentClose(id)
}

// RunIfUnused joins only an unstarted agent. A refusal leaves it live.
func (op *AgentCloseOperation) RunIfUnused(ctx context.Context) bool {
	if op.owner.backend.CloseUnused(ctx) != nil {
		return false
	}
	op.finish(nil)
	return true
}

// Run joins the captured root session, then mirrors its final on-disk state.
// A child does not own its parent's session or registry entry.
func (op *AgentCloseOperation) Run() {
	if op.owner == nil {
		return
	}
	openDB := op.owner.DB
	if backend := op.owner.backend; backend != nil {
		backend.Close()
		openDB = nil
	}
	op.finish(openDB)
}

func (op *AgentCloseOperation) finish(openDB *sql.DB) {
	if op.private != nil {
		op.registryOp = "incognito_cleanup_failed"
		op.registryErr = op.private.eraseIncognito(context.Background())
		return
	}
	persistSessionRegistry(op.database, op.root, op.owner, openDB, func(operation string, err error) {
		if err != nil {
			op.registryOp, op.registryErr = operation, err
		}
	})
}

// ApplyAgentClose removes the exact closed session from the live inventory.
// Reopening its saved row must hydrate from disk, not reuse the stopped owner.
func (w *Workspace) ApplyAgentClose(op *AgentCloseOperation) bool {
	node := w.AgentMgr.Node(op.agentID)
	if node == nil {
		return false
	}
	if node.Parent != nil {
		return op.owner == nil
	}
	if w.sessionForAgent(op.agentID) != op.owner {
		return false
	}
	delete(w.SessionsByAgent, op.agentID)
	if owner := op.owner; owner != nil {
		w.noteRegistryErr(op.registryOp, op.registryErr)
		owner.AgentID = ""
		if w.SessionsByID[owner.SessionID] == owner {
			delete(w.SessionsByID, owner.SessionID)
		}
		w.Sessions = slices.DeleteFunc(w.Sessions, func(s *Session) bool { return s == owner })
	}
	return true
}

// ResolveConfirmation sends a request-correlated permission response to the
// owning orchestrator.
func (w *Workspace) ResolveConfirmation(agentID, blockID, choice string) bool {
	prompt, pending := w.agentPrompts[agentID]
	if !pending || !prompt.AcceptsConfirmation(blockID, choice) {
		return false
	}
	return w.resolveAgentBlock(agentID, conversation.BlockResponse{
		RequestID: blockID,
		Outcome:   conversation.BlockAnswered,
		Value:     choice,
	})
}

// ResolveQuestion sends formatted question answers to the owning orchestrator.
// The human may skip any question, so an unanswered entry is reported as such
// rather than failing the whole response. references lists each answer's
// attachments by answer key; the run turns them into tool-result content.
func (w *Workspace) ResolveQuestion(agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) bool {
	if input, open := w.OpenQuestionAnswer(agentID, blockID, answers, questions, references, cancelled); open {
		return w.deliverQuestionAnswer(agentID, input)
	}
	if cancelled {
		return w.resolveAgentBlock(agentID, conversation.BlockResponse{
			RequestID: blockID,
			Outcome:   conversation.BlockUserCancelled,
		})
	}
	text, ok := formatQuestionAnswers(answers, questions)
	if !ok {
		return w.resolveAgentBlock(agentID, conversation.BlockResponse{
			RequestID: blockID,
			Outcome:   conversation.BlockValidationError,
			Detail:    "no questions were answered",
		})
	}
	reply := conversation.BlockResponse{RequestID: blockID, Outcome: conversation.BlockAnswered, Value: text}
	for i := range reply.HumanAnswers {
		reply.HumanAnswers[i] = answers[strconv.Itoa(i+1)]
	}
	reply.HumanReferences = answerReferences(references)
	return w.resolveAgentBlock(agentID, reply)
}

// answerReferences copies the attachment identities of the first four
// answers, in answer order; questions are limited to four.
func answerReferences(references map[string][]string) [4][]string {
	var out [4][]string
	for i := range out {
		if ids := references[strconv.Itoa(i+1)]; len(ids) > 0 {
			out[i] = slices.Clone(ids)
		}
	}
	return out
}

// formatQuestionAnswers renders the model-visible question result. Questions
// come back in payload order, and one the human left unanswered reads as
// "(no answer)" so the model can tell a deliberate skip from a missing entry.
func formatQuestionAnswers(answers, questions map[string]string) (string, bool) {
	if len(answers) == 0 {
		return "", false
	}
	var response strings.Builder
	for i := 1; i <= len(answers); i++ {
		key := fmt.Sprintf("%d", i)
		answer := strings.TrimSpace(answers[key])
		if answer == "" {
			answer = "(no answer)"
		}
		if i > 1 {
			response.WriteString("\n\n")
		}
		if question := questions[key]; question != "" {
			fmt.Fprintf(&response, "Q%d: %s\nA%d: %s", i, question, i, answer)
		} else {
			fmt.Fprintf(&response, "A%d: %s", i, answer)
		}
	}
	return response.String(), true
}

// RejectQuestion reports a frontend validation failure without attributing it
// to the user. The model receives actionable feedback and can retry the tool.
func (w *Workspace) RejectQuestion(agentID, blockID, detail string) bool {
	if w.questionIsOpen(agentID, blockID) {
		return w.relayQuestionAnswer(agentID, blockID, "Crude", "Crude could not show your question: "+detail)
	}
	return w.resolveAgentBlock(agentID, conversation.BlockResponse{
		RequestID: blockID,
		Outcome:   conversation.BlockValidationError,
		Detail:    detail,
	})
}

func (w *Workspace) resolveAgentBlock(agentID string, response conversation.BlockResponse) bool {
	if w == nil || w.AgentMgr == nil || response.RequestID == "" {
		return false
	}
	root := w.AgentMgr.OrchestratorFor(agentID)
	if root == nil {
		return false
	}
	sess := w.sessionForAgent(root.ID)
	if sess == nil || sess.backend == nil {
		return false
	}
	if !sess.backend.ResolveBlock(agentID, response) {
		return false
	}
	// The exact backend decision is already accepted. Publish its semantic
	// acknowledgement now; a later event cannot clear a replacement block.
	w.ApplyAgentEvent(agentstate.Event{AgentID: agentID, Type: "blocking_complete", Data: map[string]string{"block_id": response.RequestID}})
	return true
}

// SessionForAgent returns the session that owns the exact agent or its root.
func (w *Workspace) SessionForAgent(agentID string) *Session {
	return w.sessionForAgent(agentID)
}

func (w *Workspace) sessionForAgent(agentID string) *Session {
	if w == nil || agentID == "" {
		return nil
	}
	if w.AgentMgr != nil {
		if root := w.AgentMgr.OrchestratorFor(agentID); root != nil {
			agentID = root.ID
		}
	}
	if sess := w.SessionsByAgent[agentID]; sess != nil {
		return sess
	}
	for _, sess := range w.Sessions {
		if sess != nil && sess.AgentID == agentID {
			return sess
		}
	}
	return nil
}

// RecordAgentUsage applies a request-keyed provider usage event to its owner.
func (w *Workspace) RecordAgentUsage(agentID string, data any) (statuscenter.UsageSummary, bool) {
	return w.recordAgentUsage(agentID, data)
}

// AgentUsage returns the token usage of one agent.
func (w *Workspace) AgentUsage(agentID string) (statuscenter.UsageSummary, bool) {
	return w.UsageSummary(agentID, statuscenter.UsageThisAgent)
}

// ── Session List / Delete (workspace-scoped)

// SessionRegistryReader captures the durable owners of the sidebar registry.
// A worker can read it without touching live agents or opening session DBs.
func (w *Workspace) SessionRegistryReader() func(context.Context) ([]sessiondb.SessionMeta, error) {
	db, board := w.WorkspaceDB, w.Collaboration
	return func(ctx context.Context) ([]sessiondb.SessionMeta, error) {
		if db == nil {
			return nil, nil
		}
		metas, err := db.listSessions(ctx)
		if err != nil || len(metas) == 0 || board == nil {
			return metas, err
		}
		children, err := board.SessionChildren(ctx)
		if err != nil {
			return nil, err
		}
		for i := range metas {
			for _, child := range children[metas[i].ID] {
				metas[i].HistoryChildren = append(metas[i].HistoryChildren, sessiondb.SavedSubagent{
					ID: child.ID, ParentID: child.ParentID, Name: child.Name, CreatedAt: child.CreatedAt, RunState: string(child.RunState),
				})
			}
		}
		return metas, nil
	}
}

// ListSessions returns session metadata for this workspace only.
func (w *Workspace) ListSessions() []sessiondb.SessionMeta {
	if w.WorkspaceDB == nil {
		return nil
	}
	registered, err := w.WorkspaceDB.ListSessions()
	if err != nil {
		w.Logger.Warn("WORKSPACE", "list_sessions_failed", "error", err.Error())
		return nil
	}

	// Enrich registry entries with live metadata from each session DB.
	metas := make([]sessiondb.SessionMeta, 0, len(registered))
	for _, r := range registered {
		m := w.enrichSessionMeta(r)
		if m.ID != "" {
			metas = append(metas, m)
		}
	}
	return metas
}

// enrichSessionMeta fills in fields that live in the workspace session database.
//
// When neither path has a session DB, the registry row is marked db_missing
// (not DELETE'd) so a path-construction bug or transient absence cannot
// destroy the user's index. Reappearance clears the flag on a later enrich.
func (w *Workspace) enrichSessionMeta(r sessiondb.SessionMeta) sessiondb.SessionMeta {
	if r.Damaged {
		return r
	}
	dbPath, err := projectstore.SessionDBPath(w.RootPath, r.ID)
	if err != nil {
		return r
	}
	if _, err := os.Stat(dbPath); err != nil {
		_ = w.WorkspaceDB.MarkSessionDBMissing(r.ID, true)
		w.Logger.Warn("WORKSPACE", "session_db_missing", "id", r.ID, "path", dbPath)
		return sessiondb.SessionMeta{}
	}

	db, err := sessiondb.OpenAndMigrate(dbPath)
	if err != nil {
		return r
	}
	defer func() { _ = db.Close() }()

	m, err := sessiondb.LoadMeta(db)
	if err != nil {
		return r
	}
	totalCost, _ := sessiondb.LoadCumulativeCost(db)
	m.RoundCount, _ = sessiondb.CountAssistantRounds(db)
	m.HistoryTitle, m.HistorySummary, m.HistoryOutcome = r.HistoryTitle, r.HistorySummary, r.HistoryOutcome
	m.LastUsedAt = r.LastUsedAt
	m.NameChosen, m.Pinned = r.NameChosen, r.Pinned
	// Preserve the model/provider from the registry if the DB is empty.
	if m.Model == "" {
		m.Model = r.Model
	}
	if m.Provider == "" {
		m.Provider = r.Provider
	}
	// DB is present; clear any prior missing mark (reversible).
	_ = w.WorkspaceDB.MarkSessionDBMissing(r.ID, false)
	// Write enriched metadata back to workspace_sessions so the registry
	// stays self-consistent without requiring enrichment on every list.
	_ = w.WorkspaceDB.UpdateSessionMeta(r.ID, m.TurnCount, m.MessageCount,
		nullStr(&m.FirstPrompt), nullStr(&m.LastPrompt), totalCost)
	return m
}

// DeleteSession removes a session from this workspace.
func (w *Workspace) DeleteSession(sessionID string) {
	if w.WorkspaceDB == nil || damagedsession.Check(filepath.Join(w.WorkspaceDir, "sessions", sessionID+".db")) != nil {
		return
	}
	if err := w.WorkspaceDB.ForgetSession(sessionID); err != nil {
		w.Logger.Warn("WORKSPACE", "delete_registry_failed", "id", sessionID, "error", err.Error())
	}

	dbPath, err := projectstore.SessionDBPath(w.RootPath, sessionID)
	if err == nil {
		_ = os.Remove(dbPath)
	}
	sdir, err := projectstore.SessionDir(w.RootPath, sessionID)
	if err == nil {
		_ = os.RemoveAll(sdir)
	}
}

// StartOrchestrator starts the backend orchestrator for the specified session.
// Returns the orchestrator's channels, or an error.
func (w *Workspace) StartOrchestrator(sessionID string, sender session.EventSender) (*session.Orchestrator, error) {
	frontend := w.SessionsByID[sessionID]
	if frontend == nil || frontend.backend == nil {
		return nil, fmt.Errorf("session %q has no backend", sessionID)
	}
	orch, err := frontend.backend.NewOrchestrator(sender)
	if err == nil && orch != nil {
		frontend.AgentID = orch.ID
		if w.SessionsByAgent == nil {
			w.SessionsByAgent = make(map[string]*Session)
		}
		w.SessionsByAgent[orch.ID] = frontend
		w.RegisterAgentRoot(orch.ID)
	}
	return orch, err
}

// ── Message Conversion

func compactionRecordView(record sessiondb.CompactionRecord) conversation.Message {
	phase := "compaction_" + record.State
	detail := record.Error
	if record.State == sessiondb.CompactionCompleted && detail == "" {
		detail = transcript.CompactionDetail(record.Audit, record.AfterTokens)
	}
	stageName := record.StageName
	switch stageName {
	case "intent":
		stageName = "Extracting intent"
	case "work":
		stageName = "Distilling work"
	case "state":
		stageName = "Capturing state"
	case "continuation":
		stageName = "Preparing continuation"
	}
	timestamp := record.UpdatedAt
	if !record.EndedAt.IsZero() {
		timestamp = record.EndedAt
	}
	return conversation.Message{
		InternalID:             record.OperationID,
		Role:                   conversation.RoleStatus,
		Content:                detail,
		Time:                   timestamp,
		ProviderID:             record.ProviderID,
		AccountID:              record.AccountID,
		ModelID:                record.ModelID,
		LifecycleProvider:      record.Writer,
		LifecyclePhase:         phase,
		LifecycleOperationID:   record.OperationID,
		LifecycleTrigger:       record.Trigger,
		LifecycleStageName:     stageName,
		LifecycleStageIndex:    record.StageIndex,
		LifecycleCompleted:     record.CompletedStages,
		LifecycleStageCount:    record.StageCount,
		LifecycleRetryAttempt:  record.RetryAttempt,
		LifecycleRetryLimit:    record.RetryLimit,
		LifecycleBeforeTokens:  record.BeforeTokens,
		LifecycleAfterTokens:   record.AfterTokens,
		LifecycleContextWindow: record.ContextWindow,
	}
}

// canonicalizeToolSnapshotForDisplay makes a persisted tool snapshot displayable:
// the session stores the raw argument summary (agent.FormatToolArgs), while the
// live conversation stores the compact label SummarizeToolArgs derives from that
// same string. Rows label themselves from the view's ToolArgs, so hydration must
// run the identical helper; otherwise a resumed session prints raw arguments
// ("pattern: func main path: tui/tools") where the live row printed the label
// ("func main" in tui/tools).
func canonicalizeToolSnapshotForDisplay(snapshot *conversation.Message) {
	if snapshot == nil || snapshot.Role != "tool" || snapshot.ToolArgs == "" {
		return
	}
	if snapshot.ToolName == "write_stdin" {
		if snapshot.ToolInput == "" {
			snapshot.ToolArgs, snapshot.ToolInput = tools.StdinOperands(snapshot.ToolArgs)
		}
		return
	}
	if tools.RetainsStructuredToolInput(snapshot.ToolName) && snapshot.ToolInput == "" {
		snapshot.ToolInput = snapshot.ToolArgs
	}
	snapshot.ToolArgs = agentstate.SummarizeToolArgs(snapshot.ToolName, snapshot.ToolArgs)
}

// ConvertMessagesForDisplay converts persisted backend messages into the
// workspace-owned view data consumed by frontends.
func ConvertMessagesForDisplay(msgs []sessiondb.MessageWithMeta) []conversation.Message {
	var result []conversation.Message

	batchArgsByCallID := parallelBatchArguments(msgs)
	retained := retainedAttachmentIdentities(msgs)

	for _, mm := range msgs {
		if mm.Meta.SnapshotVersion > 0 {
			for _, snapshot := range mm.Meta.Snapshots {
				// Old output rows used the final save's timestamp. The exact
				// immutable record can establish an earlier acceptance, but
				// must never replace a separately observed display time.
				if (mm.Msg.Role == "assistant" || mm.Msg.Role == "tool") &&
					mm.FirstAcceptedAt > 0 && mm.FirstAcceptedAt < mm.CreatedAt &&
					!snapshot.Time.IsZero() && snapshot.Time.UnixNano() == mm.CreatedAt {
					snapshot.Time = time.Unix(0, mm.FirstAcceptedAt)
				}
				if snapshot.ToolName == "multi_tool_use.parallel" && snapshot.ToolInput == "" {
					snapshot.ToolInput = batchArgsByCallID[snapshot.ToolID]
				}
				snapshot.ReferenceLabels = append([]string(nil), snapshot.ReferenceLabels...)
				snapshot.Attachments = slices.Clone(snapshot.Attachments)
				if snapshot.Role == conversation.RoleUser && len(snapshot.Attachments) == 0 {
					var exact []attachment.Target
					for _, target := range retained[snapshot.InternalID] {
						if slices.Contains(snapshot.ReferenceLabels, target.Label) && strings.Count(snapshot.Content, target.Label) == 1 {
							exact = append(exact, target)
						}
					}
					snapshot.Attachments = attachment.Locate(snapshot.Content, exact)
				}
				canonicalizeToolSnapshotForDisplay(&snapshot)
				result = append(result, snapshot)
			}
		}
		// Rows without a canonical snapshot are provider-context envelopes;
		// they never enter the visible transcript or its geometry.
	}

	return result
}

// retainedAttachmentIdentities reads only the exact input-owned preparation
// envelope. Each text part starts with the producer's reference header; payload
// prose (including forged nested headers) is never searched for identities.
func retainedAttachmentIdentities(msgs []sessiondb.MessageWithMeta) map[string][]attachment.Target {
	out := make(map[string][]attachment.Target)
	for _, mm := range msgs {
		m := mm.Msg
		inputID := m.ReferenceInputID()
		if inputID == "" {
			continue
		}
		for _, part := range m.Content.Parts() {
			if part.Type != "text" || !strings.HasPrefix(part.Text, "Reference [") {
				continue
			}
			header, _, _ := strings.Cut(part.Text, "\n")
			name, suffix, ok := strings.Cut(strings.TrimPrefix(header, "Reference "), "] (")
			if !ok {
				continue
			}
			id, _, ok := strings.Cut(suffix, "):")
			if !ok || id == "" || strings.ContainsAny(id, " \t\n\r()") {
				continue
			}
			out[inputID] = append(out[inputID], attachment.Target{ReferenceID: id, Label: name + "]"})
		}
	}
	return out
}

func parallelBatchArguments(msgs []sessiondb.MessageWithMeta) map[string]string {
	batchArgs := make(map[string]string)
	for _, mm := range msgs {
		for _, tc := range mm.Msg.ToolCalls {
			if mm.Msg.Role == "assistant" && tc.ID != "" && tc.Function.Name == "multi_tool_use.parallel" {
				batchArgs[tc.ID] = tc.Function.Arguments
			}
		}
	}
	return batchArgs
}

func nullStr(ns *sql.NullString) string {
	if ns == nil || !ns.Valid {
		return ""
	}
	return ns.String
}
