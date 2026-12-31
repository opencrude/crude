package shellport

import (
	"context"
	"crude/agent/sessionimport"
	"crude/internal/network"
	"crude/types/usertext"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/eventbus"
	"crude/workspace/fileops"
	"crude/workspace/gitrepo"
	"crude/workspace/livedoc"
	"crude/workspace/pathbrowse"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/types/accounting"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/commandrun"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
	"crude/workspace/terminalruntime"
)

func (l *local) CreateFile(path string) fileops.ResultMsg {
	return l.ws.CreateFile(path)
}

func (l *local) CreateFolder(path string) fileops.ResultMsg {
	return l.ws.CreateFolder(path)
}

func (l *local) RenamePath(oldPath, newPath string) fileops.ResultMsg {
	return l.ws.RenamePath(oldPath, newPath)
}

func (l *local) CopyPath(oldPath, newPath string) fileops.ResultMsg {
	return l.ws.CopyPath(oldPath, newPath)
}

func (l *local) DeletePath(ctx context.Context, path string, progress func(string)) fileops.ResultMsg {
	if err := ctx.Err(); err != nil {
		return fileops.ResultMsg{Op: fileops.OpDelete, Path: path, Err: err}
	}
	if progress != nil {
		progress("Deleting")
	}
	return l.ws.DeletePath(path)
}

func (l *local) ApplyWorkspaceEdit(edits []fileops.Edit) fileops.ResultMsg {
	return l.ws.ApplyWorkspaceEdit(edits)
}

func (l *local) StartProjectSearch(query string, opts fileio.ProjectSearchOptions) uint64 {
	return l.ws.StartProjectSearch(query, opts)
}

func (l *local) CancelProjectSearch() {
	l.ws.CancelProjectSearch()
}

func (l *local) SetEventBus(bus *eventbus.Bus) {
	l.ws.SetEventBus(bus)
}

func (l *local) SwitchProject(projectDir string) error {
	return l.ws.SwitchProject(projectDir)
}

func (l *local) TakeStartupIssues() []statuscenter.OperationIssue {
	return l.ws.TakeStartupIssues()
}

func (l *local) LastRegistryError() error {
	return l.ws.LastRegistryError()
}

func (l *local) SetEventSender(sender session.EventSender) {
	l.ws.SetEventSender(sender)
}

func (l *local) PreviewGitDiscard(ctx context.Context, change gitrepo.Change) (gitrepo.DiscardPreview, error) {
	return l.ws.PreviewGitDiscard(ctx, change)
}

func (l *local) DiscardGitReviewed(ctx context.Context, preview gitrepo.DiscardPreview) (string, error) {
	return l.ws.DiscardGitReviewed(ctx, preview)
}

func (l *local) DiscardGitHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) (string, error) {
	return l.ws.DiscardGitHunk(ctx, comparison, hunk)
}

func (l *local) ResolveGitConflict(ctx context.Context, path, fingerprint string, choices []gitrepo.ConflictChoice) (string, error) {
	return l.ws.ResolveGitConflict(ctx, path, fingerprint, choices)
}

func (l *local) PrepareCommitMessageWriter() (CommitMessageWriter, error) {
	writer, err := l.ws.PrepareCommitMessageWriter()
	if err != nil {
		return nil, err
	}
	return writer, nil
}

func (l *local) LoadAppSettings() setting.App {
	return l.ws.LoadAppSettings()
}

func (l *local) AnalysisSettings() setting.WorkspaceAnalysis {
	return l.ws.EffectiveAnalysisSettings()
}

func (l *local) DesktopPresencePreferences() (int, bool) {
	s := l.ws.EffectiveAppSettings().UI.DesktopNotifications
	return s.AwayMinutesOrDefault(), s.Active()
}

func (l *local) AppDefaults() setting.App {
	return l.ws.AppDefaults()
}

func (l *local) LoadWorkspaceOverrides() setting.WorkspaceOverrides {
	return l.ws.LoadWorkspaceOverrides()
}

func (l *local) WorkspaceAgentDefaults() setting.Agents {
	return l.ws.WorkspaceAgentDefaults()
}

func (l *local) SaveAccountChange(change setting.AccountChange) error {
	return l.ws.SaveAccountChange(change)
}

func (l *local) AllAccounts() map[string]provider.Account {
	return l.ws.AllAccounts()
}

func (l *local) AccountName(accountID string) string { return l.ws.AccountName(accountID) }
func (l *local) AccountProtocol(accountID string) string {
	return l.ws.AccountProtocol(accountID)
}

func (l *local) PreparePreferencesSave(scope setting.Scope, edits []setting.Edit, _ ...uint64) func() workspace.PreferencesSaveResult {
	return l.ws.PreparePreferencesSave(scope, edits)
}

func (l *local) ApplyPreferencesSave(result workspace.PreferencesSaveResult) {
	l.ws.ApplyPreferencesSave(result)
}

func (l *local) PrepareAccountModels(templateID string, accountID, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error) {
	return l.ws.PrepareAccountModels(templateID, accountID, baseURL, standardID)
}

func (l *local) PrepareDraftAccountModels(account provider.Account, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error) {
	return l.ws.PrepareDraftAccountModels(account, baseURL, standardID)
}

func (l *local) PrepareOpenRouterDirectory(account provider.Account, model string) func(context.Context) (provider.OpenRouterDirectory, error) {
	return l.ws.PrepareOpenRouterDirectory(account, model)
}

func (l *local) RedeemChatGPTCode(ctx context.Context, code provider.ChatGPTCode) (*provider.OAuthCredentials, error) {
	return provider.RedeemChatGPTCode(l.ws.Route().Context(ctx), code)
}

func (l *local) PrepareProxyCheck(_ setting.Scope, proxy *network.Proxy) func(context.Context) (network.CheckResult, error) {
	return l.ws.PrepareProxyCheck(proxy)
}

func (l *local) PreparePlanUsage(accountID string, read accounting.PlanRead) func(context.Context) (accounting.PlanUsage, error) {
	return l.ws.PreparePlanUsage(accountID, read)
}

func (l *local) PrepareAgentSessions(accountID string) func(context.Context) ([]session.AgentSession, error) {
	return l.ws.PrepareAgentSessions(accountID)
}

func (l *local) PreparePlanReset(accountID, requestID, offerID string) func(context.Context) (accounting.PlanResetResult, error) {
	return l.ws.PreparePlanReset(accountID, requestID, offerID)
}

func (l *local) AdvanceAgentState(now time.Time) workspace.AgentReduction {
	return l.ws.AdvanceAgentState(now)
}

func (l *local) AgentActivity(agentID string) statuscenter.AgentActivityView {
	return l.ws.AgentActivity(agentID)
}

func (l *local) AgentModelIdentity(agentID string) conversation.TurnIdentity {
	return l.ws.AgentModelIdentity(agentID)
}

func (l *local) AgentTurnActive(agentID string) bool {
	return l.ws.AgentTurnActive(agentID)
}

func (l *local) UsageSummary(agentID string, scope statuscenter.UsageScope) (statuscenter.UsageSummary, bool) {
	return l.ws.UsageSummary(agentID, scope)
}

func (l *local) ReviewOverrideForAgent(id string) string { return l.ws.ReviewOverrideForAgent(id) }
func (l *local) PrepareAgentReview(id, sessionID, mode string) func(context.Context) error {
	return l.ws.PrepareAgentReview(id, sessionID, mode)
}
func (l *local) PrepareChildConnection(id, sessionID string, choice conversation.TurnIdentity) func(context.Context) error {
	return l.ws.PrepareChildConnection(id, sessionID, choice)
}

func (l *local) ShellRights(id string) commandrun.AccessView { return l.ws.ShellManager(id).Rights() }
func (l *local) DecideShellAccess(context.Context, commandrun.AccessDecision) (terminalruntime.Info, error) {
	return terminalruntime.Info{}, usertext.InputError("Open a connected Crude window to change shell access.")
}
func (l *local) YoloForAgent(agentID string) bool {
	return l.ws.YoloForAgent(agentID)
}

func (l *local) PlanModeForAgent(agentID string) bool {
	return l.ws.PlanModeForAgent(agentID)
}

func (l *local) SetPlanModeForAgent(agentID string, enabled bool) error {
	return l.ws.SetPlanModeForAgent(agentID, enabled)
}

func (l *local) PlanReviewForAgent(agentID string) (conversation.PlanReview, bool) {
	return l.ws.PlanReviewForAgent(agentID)
}

func (l *local) ReadPlanEvidence(ctx context.Context, agentID string, revision int, digest string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	run, err := l.ws.PrepareReadPlanEvidence(agentID, revision, digest)
	if err != nil {
		return "", err
	}
	return run()
}

func (l *local) AgentCommands(ctx context.Context, agentID string) ([]conversation.AgentCommand, error) {
	return l.ws.AgentCommands(agentID), ctx.Err()
}

func (l *local) OpenPlanRevision(agentID string, revision int) (string, error) {
	return l.ws.OpenPlanRevision(agentID, revision)
}

func (l *local) EditPlanComment(agentID string, edit conversation.PlanCommentEdit) error {
	return l.ws.EditPlanComment(agentID, edit)
}

func (l *local) SettlePlanReview(agentID string, settle conversation.PlanReviewSettle) (conversation.PlanReviewSettlement, error) {
	return l.ws.SettlePlanReview(agentID, settle)
}

func (l *local) GoalForAgent(agentID string) (conversation.Goal, bool) {
	return l.ws.GoalForAgent(agentID)
}

func (l *local) GoalAction(agentID, action, objective string) (conversation.Goal, bool, error) {
	return l.ws.GoalAction(agentID, action, objective)
}

func (l *local) LoopsForAgent(agentID string) []conversation.Loop {
	return l.ws.LoopsForAgent(agentID)
}

func (l *local) LoopAction(agentID, action, id, task string, interval time.Duration) error {
	return l.ws.LoopAction(agentID, action, id, task, interval)
}

func (l *local) SetYoloForAgent(agentID string, enabled bool) bool {
	return l.ws.SetYoloForAgent(agentID, enabled)
}

func (l *local) ApplyAgentEvent(evt agentstate.Event) workspace.AgentReduction {
	return l.ws.ApplyAgentEvent(evt)
}

func (l *local) ApplyAgentStatusEvent(evt agentstate.Event) {
	l.ws.ApplyAgentStatusEvent(evt)
}

func (l *local) AppendAgentMessages(id string, messages []conversation.Message, stopped bool) bool {
	return l.ws.AppendAgentMessages(id, messages, stopped)
}

func (l *local) RegisterAgentRoot(id string) *agentstate.Node {
	return l.ws.RegisterAgentRoot(id)
}

func (l *local) ForgetAgentInventory(id string) {
	l.ws.ForgetAgentInventory(id)
}

func (l *local) SyncAgentStatusInventory() {
	l.ws.SyncAgentStatusInventory()
}

func (l *local) CancelAgent(agentID string) {
	l.ws.CancelAgentWork(agentID)
}

func (l *local) CloseAgent(agentID string) {
	l.ws.CloseAgent(agentID)
}

func (l *local) PrepareUnusedAgentClose(agentID string) (func(context.Context) bool, func() bool) {
	op := l.ws.PrepareUnusedAgentClose(agentID)
	if op == nil {
		return nil, nil
	}
	return op.RunIfUnused, func() bool {
		if !l.ws.ApplyAgentClose(op) {
			return false
		}
		l.ws.ForgetAgentInventory(agentID)
		return true
	}
}

func (l *local) BeginAgentCancellation(id string) bool {
	return l.ws.BeginAgentCancellation(id)
}

func (l *local) SteerAgent(agentID string, input provider.UserInput) bool {
	return l.ws.SteerAgent(agentID, input)
}

func (l *local) ResolveQuestion(agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) bool {
	return l.ws.ResolveQuestion(agentID, blockID, answers, questions, references, cancelled)
}

func (l *local) RejectQuestion(agentID, blockID, detail string) bool {
	return l.ws.RejectQuestion(agentID, blockID, detail)
}

func (l *local) ResolveConfirmation(agentID, blockID, choice string) bool {
	return l.ws.ResolveConfirmation(agentID, blockID, choice)
}

func (l *local) PrepareAgentRecovery(agentID, incidentID string, generation uint64) func() error {
	return l.ws.PrepareAgentRecovery(agentID, incidentID, generation)
}

func (l *local) PrepareCancelAgentRecovery(agentID, incidentID string, generation uint64) func() error {
	return l.ws.PrepareCancelAgentRecovery(agentID, incidentID, generation)
}

func (l *local) RejectAgentRecoveryCancellation(id, incident string) {
	l.ws.RejectAgentRecoveryCancellation(id, incident)
}

func (l *local) PrepareAsyncCommandTermination(agentID string, ref commandrun.Ref) (func() error, error) {
	return l.ws.PrepareAsyncCommandTermination(agentID, ref)
}

func (l *local) PrepareOpenCommandView(agentID string, ref commandrun.Ref, owner terminalruntime.Controller, cols, rows int) (func(context.Context) (terminalruntime.Info, error), error) {
	return l.ws.PrepareOpenCommandView(agentID, ref, owner, cols, rows)
}

func (l *local) PrepareCompactForAgent(agentID string) (session.PreparedCompaction, conversation.CompactResultMsg) {
	return l.ws.PrepareCompactForAgent(agentID, nil)
}

func (l *local) HydrateSubAgents(parentID string) []string {
	return l.ws.HydrateSubAgents(parentID)
}

func (l *local) PrepareAgentInputAdmission(agentID string, input provider.UserInput, draftRevision uint64) (*session.InputAdmissionIntent, error) {
	return l.ws.PrepareAgentInputAdmission(agentID, input, draftRevision)
}

func (l *local) CommitAgentInputAdmission(ctx context.Context, intent *session.InputAdmissionIntent) session.InputAdmissionResult {
	return l.ws.CommitAgentInputAdmission(ctx, intent)
}

func (l *local) ApplyAgentInputAdmission(intent *session.InputAdmissionIntent, result session.InputAdmissionResult, input provider.UserInput, labels []string) bool {
	return l.ws.ApplyAgentInputAdmission(intent, result, input, labels)
}

func (l *local) PrepareSkillInput(ctx context.Context, agentID, id, arguments string) (provider.UserInput, error) {
	return l.ws.PrepareSkillInput(ctx, agentID, id, arguments)
}

func (l *local) CapabilityAction(ctx context.Context, action captypes.Action) (captypes.Snapshot, []captypes.Entry, string, error) {
	return l.ws.CapabilityAction(ctx, action)
}

func (l *local) CapabilityRuntimeSnapshot(ctx context.Context) (captypes.Snapshot, error) {
	return l.ws.CapabilityRuntimeSnapshot(ctx)
}

func (l *local) CapabilitySnapshot(ctx context.Context) (captypes.Snapshot, error) {
	return l.ws.CapabilitySnapshot(ctx)
}

func (l *local) ApplyHistoryRestoreChoices(ctx context.Context, planID string, choices []localhistory.RestoreChoice) (localhistory.RestoreResult, error) {
	result, err := l.ws.ApplyHistoryRestoreChoices(ctx, planID, choices)
	if err == nil && result.SessionID != "" {
		err = l.ws.AppendHistoryRestoreEvent(result)
	}
	return result, err
}

func (l *local) BoardSnapshot(ctx context.Context, query, thread string, since, snapshot int64) (workspace.BoardSnapshot, error) {
	return l.ws.BoardSnapshot(ctx, query, thread, since, snapshot)
}

func (l *local) MarkBoardRead(ctx context.Context, through int64) error {
	return l.ws.MarkBoardRead(ctx, through)
}

func (l *local) SessionForAgent(agentID string) *workspace.Session {
	return l.ws.SessionForAgent(agentID)
}

func (l *local) ListSessions() []sessiondb.SessionMeta {
	return l.ws.ListSessions()
}

func (l *local) NewAgentSession() *workspace.NewSessionResult {
	return l.ws.NewAgentSession()
}

func (l *local) NewSelectedSession(selection workspace.InvocationSelection, incognito bool) *workspace.NewSessionResult {
	return l.ws.NewSelectedSession(selection, incognito)
}

func (l *local) EnsureErrandSession() *workspace.NewSessionResult {
	return l.ws.EnsureErrandSession()
}

func (l *local) OpenAgentSession(sessionID string) *workspace.NewSessionResult {
	return l.ws.OpenAgentSession(sessionID)
}

func (l *local) ForkAgentSession(sessionID string) *workspace.NewSessionResult {
	return l.ws.ForkAgentSession(sessionID)
}

func (l *local) ImportAgentSession(accountID, model, agentSession string) *workspace.NewSessionResult {
	return l.ws.ImportAgentSession(accountID, model, agentSession)
}

func (l *local) BackendSession(sessionID string) *session.Session {
	return l.ws.BackendSession(sessionID)
}

func (l *local) SessionConnectionIssue(sessionID string) error {
	return l.ws.SessionConnectionIssue(sessionID)
}

func (l *local) PrepareMultiAgentToggle(sessionID string) (*workspace.SessionSettingsOperation, error) {
	return l.ws.PrepareMultiAgentToggle(sessionID)
}

func (l *local) PrepareSessionCapabilityToggle(sessionID, id string, enabled bool) (*workspace.SessionSettingsOperation, error) {
	return l.ws.PrepareSessionCapabilityToggle(sessionID, id, enabled)
}

func (l *local) PrepareSessionSettingsSave(sessionID string, settings setting.Settings) (*workspace.SessionSettingsOperation, error) {
	return l.ws.PrepareSessionSettingsSave(sessionID, settings)
}

func (l *local) PrepareSessionSettingsReset(sessionID string) (*workspace.SessionSettingsOperation, error) {
	return l.ws.PrepareSessionSettingsReset(sessionID)
}

func (l *local) ApplySessionSettingsResult(result workspace.SessionSettingsResult) bool {
	return l.ws.ApplySessionSettingsResult(result)
}

func (l *local) SearchMemoryEpisodes(ctx context.Context, query string, limit int) ([]memory.Episode, error) {
	return l.ws.SearchMemoryEpisodes(ctx, query, limit)
}

func (l *local) SearchMemories(ctx context.Context, query memory.ListQuery) ([]memory.ScoredRecord, error) {
	return l.ws.SearchMemories(ctx, query)
}

func (l *local) InspectMemory(ctx context.Context, id string) (workspace.MemoryDetail, error) {
	return l.ws.InspectMemory(ctx, id)
}

func (l *local) PinMemory(ctx context.Context, id string, expectedRevision int64, pinned bool) error {
	return l.ws.PinMemory(ctx, id, expectedRevision, pinned)
}

func (l *local) DeleteMemory(ctx context.Context, targets []memory.RevisionRef) error {
	return l.ws.DeleteMemory(ctx, targets)
}

func (l *local) DeleteMemoryEpisode(ctx context.Context, ids []string) error {
	return l.ws.DeleteMemoryEpisode(ctx, ids)
}

func (l *local) CorrectMemory(ctx context.Context, replacement memory.Record) (memory.Record, error) {
	return l.ws.CorrectMemory(ctx, replacement)
}

func (l *local) CatalogExecutionFiles(ctx context.Context, id string, hidden bool) (pathbrowse.Catalog, error) {
	return livedoc.CatalogExecutionFiles(ctx, l.ws.Executions, l.ws.RootPath, id, pathbrowse.Request{IncludeHidden: hidden})
}

func (l *local) HistoryPage(ctx context.Context, q sessionimport.Query) (sessionimport.Page, error) {
	return l.ws.HistoryPage(ctx, q)
}

func (l *local) HistoryRead(ctx context.Context, entry sessionimport.Entry) (workspace.HistoryPreview, error) {
	return l.ws.HistoryRead(ctx, entry)
}

func (l *local) ImportHistory(request workspace.HistoryImportRequest) *workspace.NewSessionResult {
	return l.ws.ImportHistory(request)
}

func (l *local) HistoryBrowse(ctx context.Context, q sessionimport.Query) (sessionimport.IndexPage, error) {
	return l.ws.HistoryDiscovery().Browse(ctx, q)
}

func (l *local) HistoryFolders(ctx context.Context, q sessionimport.Query) (sessionimport.FolderPage, error) {
	return l.ws.HistoryDiscovery().Folders(ctx, q)
}

func (l *local) HistoryRefresh(ctx context.Context) (sessionimport.RefreshResult, error) {
	return l.ws.HistoryDiscovery().Refresh(ctx)
}

func (l *local) HistoryLatest(ctx context.Context, e sessionimport.Entry) (workspace.HistoryOpening, error) {
	return l.ws.PrepareHistoryLatest(e)(ctx)
}
func (l *local) HistorySave(ctx context.Context, in workspace.HistorySaveRequest) (workspace.HistorySaved, error) {
	save, err := l.ws.PrepareHistorySave(in)
	if err != nil {
		return workspace.HistorySaved{}, err
	}
	return save(ctx)
}

func (l *local) SetHistoryContinuation(ctx context.Context, in workspace.HistoryContinuationRequest) (workspace.HistoryContinuationResult, error) {
	op, err := l.ws.PrepareHistoryContinuation(in)
	if err != nil {
		return workspace.HistoryContinuationResult{}, err
	}
	out := op.RunContext(ctx)
	if out.Err != nil {
		return workspace.HistoryContinuationResult{}, out.Err
	}
	l.ws.ApplySessionSettingsResult(out)
	return workspace.HistoryContinuationResult{SessionID: in.SessionID, Revision: out.Snapshot.Revision}, nil
}

func (l *local) ErrandPolicy() setting.ErrandPolicy { return l.ws.ErrandPolicy() }

func (l *local) EnsureAutomaticErrandSession(generation uint64) *workspace.NewSessionResult {
	return l.ws.EnsureAutomaticErrandSession(generation)
}
