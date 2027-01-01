package coreclient

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/commandrun"
	"crude/workspace/subpane"
	"crude/workspace/transcript"

	"crude/core/coreprotocol"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

// WorkspaceView is a shell-owned read projection, not a workspace runtime.
// InstallSnapshot and ApplyChanges must run on the shell's serialized UI thread.
// Reads (including paint) perform no RPC, storage access or semantic reduction.
type WorkspaceView struct {
	Client                                   *Client
	ID, RootPath, Username, InitialModelName string
	StartTime                                time.Time
	Logger                                   workspace.Logger
	AgentMgr                                 *agentstate.Manager
	PaneMgr                                  *subpane.PaneManager
	Sessions                                 []*workspace.Session
	SessionsByID, SessionsByAgent            map[string]*workspace.Session
	InitialSettings                          setting.Settings
	revision                                 uint64
	agents                                   map[string]agentstate.Snapshot
	rollups                                  map[usageRollup]statuscenter.UsageSummary
	appSettings                              setting.App
	connectionIssues                         map[string]string
}

// usageRollup names one total over several agents. The header reads it on every
// frame, so the view keeps it until an agent's own usage changes.
type usageRollup struct {
	agent string
	scope statuscenter.UsageScope
}

func NewWorkspaceView(client *Client, snapshot coreprotocol.WorkspaceSnapshot) (*WorkspaceView, error) {
	v := &WorkspaceView{Client: client, AgentMgr: agentstate.NewManager(), PaneMgr: subpane.NewPaneManager(),
		SessionsByID: make(map[string]*workspace.Session), SessionsByAgent: make(map[string]*workspace.Session),
		agents: make(map[string]agentstate.Snapshot)}
	if err := v.InstallSnapshot(snapshot); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *WorkspaceView) Revision() uint64 { return v.revision }

func (v *WorkspaceView) Revisions() map[string]uint64 {
	result := make(map[string]uint64, len(v.agents))
	for _, node := range v.AgentMgr.AllNodes() {
		result[node.ID] = node.State.Messages.Version()
	}
	return result
}

// InstallSnapshot reconciles a resynchronization without replacing surviving
// session, node, state, reference-cache or conversation identities. Like
// every replica install it takes ownership of its freshly decoded argument;
// copying transcripts here would put that cost on the UI goroutine.
func (v *WorkspaceView) InstallSnapshot(snapshot coreprotocol.WorkspaceSnapshot) error {
	if snapshot.ID == "" || v.ID != "" && snapshot.ID != v.ID {
		return fmt.Errorf("%w: wrong workspace", ErrResync)
	}
	if snapshot.Revision < v.revision {
		return fmt.Errorf("%w: stale snapshot", ErrResync)
	}
	changes := coreprotocol.AgentChangesResult{Revision: snapshot.Revision}
	seen := make(map[string]bool)
	for _, agent := range snapshot.Agents {
		if seen[agent.ID] {
			return fmt.Errorf("%w: duplicate agent", ErrResync)
		}
		seen[agent.ID] = true
		order := make([]string, len(agent.Messages))
		for i, message := range agent.Messages {
			order[i] = message.InternalID
		}
		changes.Agents = append(changes.Agents, coreprotocol.AgentDelta{State: agent, Conversation: transcript.Delta{
			Reset: true, Revision: agent.ConversationRevision, Order: order, Upserts: agent.Messages}})
	}
	for id := range v.agents {
		if !seen[id] {
			changes.Removed = append(changes.Removed, id)
		}
	}
	if err := v.validateChanges(changes); err != nil {
		return err
	}
	sessionIDs := make(map[string]bool)
	for _, s := range snapshot.Sessions {
		if s.ID == "" || sessionIDs[s.ID] || s.AgentID != "" && !seen[s.AgentID] {
			return fmt.Errorf("%w: invalid session", ErrResync)
		}
		sessionIDs[s.ID] = true
	}
	for _, a := range snapshot.Agents {
		if a.SessionID != "" && !sessionIDs[a.SessionID] {
			return fmt.Errorf("%w: missing session", ErrResync)
		}
	}
	detached := snapshot
	v.ID, v.RootPath, v.Username, v.StartTime = detached.ID, detached.Root, detached.Username, detached.StartedAt
	v.InitialSettings = setting.Settings{Theme: detached.Settings.Theme, Editor: detached.Settings.Editor, UI: detached.Settings.UI}
	v.appSettings = v.InitialSettings.AppPart()
	v.installSessions(detached.Sessions)
	if _, err := v.installChanges(changes); err != nil {
		return err
	}
	v.InitialModelName = ""
	if len(v.Sessions) > 0 {
		v.InitialModelName = v.Sessions[0].Settings.Effective.Model
	}
	return nil
}

// InstallSessions reconciles the session set without transcripts, retaining
// surviving session identities and their reference replicas. It takes
// ownership of snapshots.
func (v *WorkspaceView) InstallSessions(snapshots []coreprotocol.SessionSnapshot) error {
	ids := make(map[string]bool)
	for _, s := range snapshots {
		if s.ID == "" || ids[s.ID] {
			return fmt.Errorf("%w: invalid session", ErrResync)
		}
		ids[s.ID] = true
	}
	v.installSessions(snapshots)
	v.rebindSessions()
	return nil
}

func (v *WorkspaceView) installSessions(snapshots []coreprotocol.SessionSnapshot) {
	ids := make(map[string]bool, len(snapshots))
	sessions := make([]*workspace.Session, 0, len(snapshots))
	v.connectionIssues = make(map[string]string)
	for _, s := range snapshots {
		ids[s.ID] = true
		if s.ConnectionIssue != "" {
			v.connectionIssues[s.ID] = s.ConnectionIssue
		}
		owner := v.SessionsByID[s.ID]
		if owner == nil {
			owner = workspace.NewReplicaSession(s.ID, nil)
			v.SessionsByID[s.ID] = owner
		}
		v.installSession(owner, s, v.InitialSettings)
		owner.HistoryBefore = s.HistoryBefore
		sessions = append(sessions, owner)
	}
	for id := range v.SessionsByID {
		if !ids[id] {
			delete(v.SessionsByID, id)
		}
	}
	v.Sessions = sessions
	for _, s := range sessions {
		s.AgentState = nil
		if node := v.AgentMgr.Node(s.AgentID); node != nil {
			s.AgentState = node.State
		}
	}
}

// rebindSessions recomputes agent ownership after a session-set change.
func (v *WorkspaceView) rebindSessions() {
	v.SessionsByAgent = make(map[string]*workspace.Session, len(v.agents))
	for id, a := range v.agents {
		if s := v.SessionsByID[a.SessionID]; s != nil {
			v.SessionsByAgent[id] = s
		}
	}
}

// ApplyChanges installs committed facts exactly once. Conversation revisions
// fence missed token publications; a bad batch is rejected before installation.
// ApplyChanges installs an exclusively owned batch; the caller must not use
// or share changes afterwards.
func (v *WorkspaceView) ApplyChanges(changes coreprotocol.AgentChangesResult) ([]string, error) {
	if changes.Revision <= v.revision {
		return nil, nil
	}
	changes.Removed = v.expandRemoved(changes.Removed)
	for _, delta := range changes.Agents {
		if delta.State.SessionID != "" && v.SessionsByID[delta.State.SessionID] == nil {
			return nil, fmt.Errorf("%w: unknown session", ErrResync)
		}
	}
	if err := v.validateChanges(changes); err != nil {
		return nil, err
	}
	return v.installChanges(changes)
}

func (v *WorkspaceView) expandRemoved(ids []string) []string {
	removed := make(map[string]bool)
	var visit func(*agentstate.Node)
	visit = func(node *agentstate.Node) {
		if node == nil || removed[node.ID] {
			return
		}
		removed[node.ID] = true
		for _, child := range node.Children {
			visit(child)
		}
	}
	for _, id := range ids {
		visit(v.AgentMgr.Node(id))
		removed[id] = true
	}
	result := make([]string, 0, len(removed))
	for id := range removed {
		result = append(result, id)
	}
	sort.Strings(result)
	return result
}

func (v *WorkspaceView) validateChanges(changes coreprotocol.AgentChangesResult) error {
	parents := make(map[string]string, len(v.agents)+len(changes.Agents))
	for id, agent := range v.agents {
		parents[id] = agent.ParentID
	}
	removed := make(map[string]bool)
	for _, id := range changes.Removed {
		removed[id] = true
		delete(parents, id)
	}
	seen := make(map[string]bool)
	for _, delta := range changes.Agents {
		a := delta.State
		if a.ID == "" || seen[a.ID] || removed[a.ID] {
			return fmt.Errorf("%w: invalid agent membership", ErrResync)
		}
		seen[a.ID] = true
		if old, exists := v.agents[a.ID]; exists && old.ParentID != a.ParentID {
			return fmt.Errorf("%w: agent reparented", ErrResync)
		}
		parents[a.ID] = a.ParentID
		d := delta.Conversation
		current := uint64(0)
		if node := v.AgentMgr.Node(a.ID); node != nil {
			current = node.State.Messages.Version()
		}
		if d.Revision != a.ConversationRevision || d.Revision < current || !d.Reset && d.BaseRevision != current || d.Reset && d.Order == nil {
			return fmt.Errorf("%w: conversation revision for %s", ErrResync, a.ID)
		}
		conversation := transcript.New()
		if node := v.AgentMgr.Node(a.ID); node != nil {
			conversation = node.State.Messages
		}
		if err := conversation.ValidateDelta(d); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrResync, a.ID, err)
		}
	}
	for id := range parents {
		path := make(map[string]bool)
		for p := id; p != ""; p = parents[p] {
			if path[p] {
				return fmt.Errorf("%w: cyclic agent tree", ErrResync)
			}
			path[p] = true
			// p is present (we got here by following a parent), so it is
			// its parent that must exist in the tree. A non-empty parent
			// that is itself unknown means p is the orphaned agent.
			parent := parents[p]
			if parent != "" {
				if _, exists := parents[parent]; !exists {
					return fmt.Errorf("%w: missing parent %s for %s", ErrResync, parent, p)
				}
			}
		}
	}
	return nil
}

func (v *WorkspaceView) installChanges(changes coreprotocol.AgentChangesResult) ([]string, error) {
	// Ownership transfers with the batch: it was decoded from the wire by the
	// fetch goroutine and nothing else references it, so installing it
	// requires no copy of the transcript on the UI goroutine.
	deltas := changes.Agents
	changed := append([]string(nil), changes.Removed...)
	for _, id := range changes.Removed {
		v.AgentMgr.Remove(id)
		v.PaneMgr.Remove(id)
		delete(v.agents, id)
		v.rollups = nil
	}
	// Parents need not precede children on the wire.
	pending := append([]coreprotocol.AgentDelta(nil), deltas...)
	for len(pending) != 0 {
		next := pending[:0]
		for _, delta := range pending {
			a := delta.State
			if a.ParentID != "" && v.AgentMgr.Node(a.ParentID) == nil {
				next = append(next, delta)
				continue
			}
			node := v.AgentMgr.Node(a.ID)
			if node == nil {
				state := agentstate.New(a.ID, nil, v.Logger)
				if a.ParentID == "" {
					node = v.AgentMgr.AddOrchestrator(a.ID, state)
				} else {
					node = v.AgentMgr.AddSubAgent(a.ID, a.ParentID, a.Label, a.Model, a.Category, state)
				}
			}
			if err := node.State.Messages.InstallDelta(delta.Conversation); err != nil {
				return nil, err
			}
			node.Label, node.Model, node.Category = a.Label, a.Model, a.Category
			node.PendingConnection = a.PendingConnection
			node.State.InstallSnapshot(a)
			pane := v.PaneMgr.Ensure(a.ID, subpane.PaneAgent, a.Label)
			pane.Messages = node.State.Messages
			pane.Title, pane.Done, pane.Status = a.Label, a.Completed, a.Status
			if a.Usage.InputTotal.Known && a.Usage.Output.Known {
				pane.TokenCount = int(a.Usage.InputTotal.Value + a.Usage.Output.Value)
			}
			// Bodies belong only to Conversation, not a second retained snapshot.
			a.Messages = nil
			if old := v.agents[a.ID]; old.SessionID != a.SessionID || old.ParentID != a.ParentID || !reflect.DeepEqual(old.Usage, a.Usage) {
				v.rollups = nil
			}
			v.agents[a.ID] = a
			changed = append(changed, a.ID)
		}
		pending = next
	}
	v.revision = changes.Revision
	v.SessionsByAgent = make(map[string]*workspace.Session, len(v.agents))
	for id, a := range v.agents {
		if s := v.SessionsByID[a.SessionID]; s != nil {
			v.SessionsByAgent[id] = s
		}
	}
	for _, session := range v.Sessions {
		session.AgentState = nil
		if node := v.AgentMgr.Node(session.AgentID); node != nil {
			session.AgentState = node.State
		}
	}
	return changed, nil
}

// LoadAppSettings returns a copy of the app settings with detached theme pointers.
func (v *WorkspaceView) LoadAppSettings() setting.App {
	result := v.appSettings
	result.Theme = cloneTheme(result.Theme)
	return result
}

func cloneTheme(theme setting.Theme) setting.Theme {
	for _, p := range []**int{&theme.PadTop, &theme.PadBottom, &theme.PadLeft, &theme.PadRight} {
		if *p != nil {
			value := **p
			*p = &value
		}
	}
	return theme
}

// AppDefaults returns the app settings with the default workspace analysis.
func (v *WorkspaceView) AppDefaults() setting.App {
	value := v.LoadAppSettings()
	value.Analysis = setting.DefaultWorkspaceAnalysis()
	return value
}
func (v *WorkspaceView) SessionForAgent(id string) *workspace.Session { return v.SessionsByAgent[id] }

// AgentActivity returns a copy of the agent's activity, its plan included.
func (v *WorkspaceView) AgentActivity(id string) statuscenter.AgentActivityView {
	result := v.agents[id].Activity
	if result.Plan != nil {
		plan := *result.Plan
		plan.Steps, plan.Current = slices.Clone(plan.Steps), slices.Clone(plan.Current)
		if plan.Next != nil {
			next := *plan.Next
			plan.Next = &next
		}
		result.Plan = &plan
	}
	return result
}

// AgentModelIdentity returns the root's selected configuration or a
// child's own producing connection, including its reasoning level.
func (v *WorkspaceView) AgentModelIdentity(id string) conversation.TurnIdentity {
	a, ok := v.agents[id]
	if !ok {
		return conversation.TurnIdentity{}
	}
	identity := a.TurnIdentity
	if a.ParentID == "" {
		if s := v.SessionForAgent(id); s != nil {
			identity.ModelID, identity.ProviderID, identity.AccountID = s.Settings.Effective.Model, s.Settings.Effective.ProviderID, s.Settings.Effective.AccountID
			identity.ThinkingEffort = s.Settings.Effective.ThinkingEffort
		}
	}
	return identity
}
func (v *WorkspaceView) AgentTurnActive(id string) bool {
	node := v.AgentMgr.Node(id)
	return node != nil && node.IsActive()
}

// ReviewOverrideForAgent follows the session root even after a child-only delta.
func (v *WorkspaceView) ReviewOverrideForAgent(id string) string {
	if root := v.AgentMgr.OrchestratorFor(id); root != nil {
		return v.agents[root.ID].ReviewOverride
	}
	return ""
}

// ShellRights returns the access state of this agent, never its parent.
func (v *WorkspaceView) ShellRights(id string) commandrun.AccessView { return v.agents[id].ShellAccess }

// YoloForAgent reads the session root even when a child's last delta predates
// a change of policy in another shell.
func (v *WorkspaceView) YoloForAgent(id string) bool {
	root := v.AgentMgr.OrchestratorFor(id)
	return root != nil && v.agents[root.ID].Yolo
}

func (v *WorkspaceView) AcceptsConfirmation(agentID, blockID, choice string) bool {
	prompt := v.agents[agentID].Prompt
	return prompt != nil && prompt.AcceptsConfirmation(blockID, choice)
}

func (v *WorkspaceView) PlanModeForAgent(id string) bool { return v.agents[id].PlanMode }

// PromptFor returns the decision that the agent waits for, or else its oldest
// open question, if any.
func (v *WorkspaceView) PromptFor(id string) (agentstate.Prompt, bool) {
	if prompt := cmp.Or(v.agents[id].Prompt, v.agents[id].Question); prompt != nil {
		return *prompt, true
	}
	return agentstate.Prompt{}, false
}

// OpenQuestion returns the oldest question of an agent that waits for the person
// while the agent goes on, and how many wait.
func (v *WorkspaceView) OpenQuestion(id string) (*agentstate.Prompt, int) {
	return v.agents[id].Question, v.agents[id].Questions
}

// PlanReviewForAgent returns a copy of the agent's plan review.
func (v *WorkspaceView) PlanReviewForAgent(id string) (conversation.PlanReview, bool) {
	if review := v.agents[id].PlanReview; review != nil {
		out := conversation.PlanReview{Revisions: slices.Clone(review.Revisions)}
		for i := range out.Revisions {
			out.Revisions[i].Comments = slices.Clone(out.Revisions[i].Comments)
			out.Revisions[i].Evidence = slices.Clone(out.Revisions[i].Evidence)
		}
		return out, true
	}
	return conversation.PlanReview{}, false
}

// GoalForAgent returns the goal of an agent, if it has one.
func (v *WorkspaceView) GoalForAgent(id string) (conversation.Goal, bool) {
	if goal := v.agents[id].Goal; goal != nil {
		return *goal, true
	}
	return conversation.Goal{}, false
}

// LoopsForAgent returns the review loops of an agent.
func (v *WorkspaceView) LoopsForAgent(id string) []conversation.Loop {
	return slices.Clone(v.agents[id].Loops)
}

func (v *WorkspaceView) AgentNameFor(id string) string { return v.agents[id].Label }

// UsageSummary rolls up disjoint agent summaries. Context and model selection
// always remain local to the inspected agent, even for a session/subtree total.
func (v *WorkspaceView) UsageSummary(id string, scope statuscenter.UsageScope) (statuscenter.UsageSummary, bool) {
	a, exists := v.agents[id]
	if !exists {
		return statuscenter.UsageSummary{}, false
	}
	result := a.Usage
	result.Models = slices.Clone(result.Models)
	result.Scope = scope
	if scope == statuscenter.UsageThisAgent {
		return result, result.Requests > 0
	}
	if kept, ok := v.rollups[usageRollup{id, scope}]; ok {
		return kept, kept.Requests > 0
	}
	result.Requests, result.Turns, result.AgentTurns, result.Models = 0, 0, 0, nil
	result.TurnsKnown = true
	result.Cost = statuscenter.CostValue{Known: true, Confidence: statuscenter.ConfidenceMeasured}
	values := []*statuscenter.UsageValue{&result.InputTotal, &result.UncachedInput, &result.CacheRead, &result.CacheWrite, &result.Output, &result.Reasoning}
	for _, value := range values {
		*value = statuscenter.UsageValue{Known: true, Confidence: statuscenter.ConfidenceMeasured}
	}
	ids := make([]string, 0, len(v.agents))
	for key := range v.agents {
		ids = append(ids, key)
	}
	sort.Strings(ids)
	for _, key := range ids {
		other := v.agents[key]
		selected := false
		switch scope {
		case statuscenter.UsageSession:
			selected = other.SessionID == a.SessionID
		case statuscenter.UsageSubtree:
			for p := key; p != ""; p = v.agents[p].ParentID {
				if p == id {
					selected = true
					break
				}
			}
		}
		if !selected || other.Usage.Requests == 0 {
			continue
		}
		u := other.Usage
		result.Requests += u.Requests
		result.Turns += u.Turns
		result.AgentTurns += u.AgentTurns
		result.TurnsKnown = result.TurnsKnown && u.TurnsKnown
		sources := []statuscenter.UsageValue{u.InputTotal, u.UncachedInput, u.CacheRead, u.CacheWrite, u.Output, u.Reasoning}
		for i, source := range sources {
			values[i].Value += source.Value
			values[i].Known = values[i].Known && source.Known
			values[i].Confidence = combineConfidence(values[i].Confidence, source.Confidence)
		}
		result.Cost.USD += u.Cost.USD
		result.Cost.Known = result.Cost.Known && u.Cost.Known
		result.Cost.Confidence = combineConfidence(result.Cost.Confidence, u.Cost.Confidence)
		if result.Cost.Source == "" {
			result.Cost.Source = u.Cost.Source
		} else if result.Cost.Source != u.Cost.Source {
			result.Cost.Source = "mixed"
		}
		for _, model := range u.Models {
			found := false
			for i := range result.Models {
				m := &result.Models[i]
				if m.ModelID == model.ModelID && m.ProviderID == model.ProviderID && m.AccountID == model.AccountID {
					m.Requests += model.Requests
					m.Turns += model.Turns
					m.AgentTurns += model.AgentTurns
					m.TurnsKnown = m.TurnsKnown && model.TurnsKnown
					m.Cost.USD += model.Cost.USD
					m.Cost.Known = m.Cost.Known && model.Cost.Known
					m.Cost.Confidence = combineConfidence(m.Cost.Confidence, model.Cost.Confidence)
					found = true
					break
				}
			}
			if !found {
				result.Models = append(result.Models, model)
			}
		}
	}
	if v.rollups == nil {
		v.rollups = make(map[usageRollup]statuscenter.UsageSummary)
	}
	v.rollups[usageRollup{id, scope}] = result
	return result, result.Requests > 0
}

func combineConfidence(a, b statuscenter.ValueConfidence) statuscenter.ValueConfidence {
	if a == statuscenter.ConfidenceUnknown || b == statuscenter.ConfidenceUnknown {
		return statuscenter.ConfidenceUnknown
	}
	if b > a {
		return b
	}
	return a
}

// SessionConnectionIssue is the core's repair reason for an open session.
func (v *WorkspaceView) SessionConnectionIssue(sessionID string) string {
	return v.connectionIssues[sessionID]
}

// SessionSettingsRevision fences the next settings mutation for a session.
func (v *WorkspaceView) SessionSettingsRevision(sessionID string) uint64 {
	return v.SessionsByID[sessionID].SettingsRevision()
}
