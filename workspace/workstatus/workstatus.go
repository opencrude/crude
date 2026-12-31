// Package workstatus retains operation, issue and notice projections per workspace.
package workstatus

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"crude/types/statuscenter"
)

const (
	statusNotificationLimit  = 1000
	statusRetention          = 30 * 24 * time.Hour
	statusPersistQueueLimit  = 2048
	statusOperationLimit     = 500
	statusOperationRetention = 24 * time.Hour
)

// Logger receives the issues and notices presented to the user.
type Logger interface {
	Info(tag, msg string, pairs ...any)
	Warn(tag, msg string, pairs ...any)
	Error(tag, msg string, pairs ...any)
}

type statusPersistKind uint8

const (
	persistNotice statusPersistKind = iota
	persistDeleteNotice
)

type statusPersistRequest struct {
	kind   statusPersistKind
	notice statuscenter.NotificationRecord
	id     string
}

// Center owns workspace-scoped status projections that do not belong to
// any renderer. Resource owners still own their actual lifecycle; this center
// retains immutable summaries, operations, issues, and notification history.
type Center struct {
	mu              sync.RWMutex
	db              *sql.DB
	logger          Logger
	agents          map[string]statuscenter.AgentStatusSnapshot
	operations      map[string]statuscenter.OperationSnapshot
	issues          map[string]statuscenter.IssueSnapshot
	notifications   []statuscenter.NotificationRecord
	clearedSessions map[string]bool
	byNoticeID      map[string]int
	noticeLog       noticeLog
	nextID          uint64
	version         uint64
	changed         chan struct{}

	persistMu      sync.Mutex
	persistWriteMu sync.Mutex
	persistQueue   map[string]statusPersistRequest
	persistOrder   []string
	persistWake    chan struct{}
	persistStop    chan struct{}
	persistDone    chan struct{}
	closeOnce      sync.Once
	lifecycleMu    sync.Mutex
	closed         bool
	workWG         sync.WaitGroup

	// Complete command snapshots bound these observations to retained source
	// jobs, not notification/operation history. Display pruning must not turn
	// the next snapshot of a settled job into a new outcome.
	commandMu          sync.Mutex
	backgroundCommands map[string]map[string]statuscenter.OperationSnapshot
}

// New starts the persistence worker for one workspace’s status projection.
func New(db *sql.DB, logger Logger) *Center {
	c := &Center{
		db: db, logger: logger,
		agents:       make(map[string]statuscenter.AgentStatusSnapshot),
		operations:   make(map[string]statuscenter.OperationSnapshot),
		issues:       make(map[string]statuscenter.IssueSnapshot),
		byNoticeID:   make(map[string]int),
		noticeLog:    newNoticeLog(),
		persistQueue: make(map[string]statusPersistRequest),
		persistWake:  make(chan struct{}, 1), persistStop: make(chan struct{}), persistDone: make(chan struct{}),
	}
	go c.persistLoop()
	return c
}

// Hydrate loads committed notices and broadcasts only newly observed entries.
func (c *Center) Hydrate() error {
	if c == nil || c.db == nil {
		return nil
	}
	c.lifecycleMu.Lock()
	if c.closed {
		c.lifecycleMu.Unlock()
		return nil
	}
	c.workWG.Add(1)
	c.lifecycleMu.Unlock()
	defer c.workWG.Done()
	rows, err := c.db.Query(`
		SELECT id, dedup_key, owner_kind, owner_id, session_id, parent_id,
		       severity, source, summary, detail, created_at, updated_at,
		       resolved_at, occurrences, is_read, dismissed, transient, actions_json
		FROM workspace_notifications
		ORDER BY updated_at DESC LIMIT ?`, statusNotificationLimit)
	if err != nil {
		return fmt.Errorf("load workspace notifications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	loaded := make([]statuscenter.NotificationRecord, 0, statusNotificationLimit)
	for rows.Next() {
		var n statuscenter.NotificationRecord
		var kind string
		var created, updated, resolved int64
		var actions string
		if err := rows.Scan(&n.ID, &n.DedupKey, &kind, &n.Owner.ID, &n.Owner.SessionID,
			&n.Owner.ParentID, &n.Severity, &n.Source, &n.Summary, &n.Detail,
			&created, &updated, &resolved, &n.Occurrences, &n.Read, &n.Dismissed,
			&n.Transient, &actions); err != nil {
			return fmt.Errorf("scan workspace notification: %w", err)
		}
		n.Owner.Kind = statuscenter.ResourceKind(kind)
		n.CreatedAt, n.UpdatedAt = time.Unix(0, created), time.Unix(0, updated)
		if resolved > 0 {
			n.ResolvedAt = time.Unix(0, resolved)
		}
		_ = json.Unmarshal([]byte(actions), &n.Actions)
		loaded = append(loaded, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	before := len(c.notifications)
	added := false
	for _, l := range slices.Backward(loaded) {
		if _, exists := c.byNoticeID[l.ID]; exists {
			continue
		}
		c.notifications = append(c.notifications, l)
		c.noticeLog.change(l.ID)
		added = true
	}
	c.reindexLocked()
	c.pruneLocked(time.Now())
	if added || len(c.notifications) != before {
		c.bumpVersionLocked()
	}
	c.mu.Unlock()
	return nil
}

// Close stops accepting persistence work and drains the writer.
func (c *Center) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		c.lifecycleMu.Lock()
		c.closed = true
		c.lifecycleMu.Unlock()
		c.workWG.Wait()
		close(c.persistStop)
		<-c.persistDone
	})
}

// SetAgent records the current status of one agent.
func (c *Center) SetAgent(snapshot statuscenter.AgentStatusSnapshot) {
	if c == nil || snapshot.Ref.ID == "" {
		return
	}
	c.mu.Lock()
	previous := c.agents[snapshot.Ref.ID]
	now := time.Now()
	if snapshot.StartedAt.IsZero() && previous.Phase == snapshot.Phase {
		snapshot.StartedAt = previous.StartedAt
	}
	if snapshot.StartedAt.IsZero() {
		snapshot.StartedAt = now
	}
	if snapshot.PhaseStartedAt.IsZero() && previous.Phase == snapshot.Phase {
		snapshot.PhaseStartedAt = previous.PhaseStartedAt
	}
	if snapshot.PhaseStartedAt.IsZero() || previous.Phase != snapshot.Phase {
		snapshot.PhaseStartedAt = now
	}
	if snapshot.UpdatedAt.IsZero() {
		snapshot.UpdatedAt = previous.UpdatedAt
	}
	if previous == snapshot {
		c.mu.Unlock()
		return
	}
	if snapshot.UpdatedAt.Equal(previous.UpdatedAt) {
		snapshot.UpdatedAt = now
	}
	c.agents[snapshot.Ref.ID] = snapshot
	c.bumpVersionLocked()
	c.mu.Unlock()
}

// RemoveAgent removes the projection and retained command observations for one agent.
func (c *Center) RemoveAgent(id string) {
	if c == nil {
		return
	}
	c.commandMu.Lock()
	delete(c.backgroundCommands, id)
	c.commandMu.Unlock()
	c.mu.Lock()
	if _, exists := c.agents[id]; exists {
		delete(c.agents, id)
		c.bumpVersionLocked()
	}
	c.mu.Unlock()
}

// Agent returns the stored status of one agent.
func (c *Center) Agent(id string) (statuscenter.AgentStatusSnapshot, bool) {
	if c == nil {
		return statuscenter.AgentStatusSnapshot{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.agents[id]
	return v, ok
}

// Agents returns the agent statuses, oldest start first.
func (c *Center) Agents() []statuscenter.AgentStatusSnapshot {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	out := make([]statuscenter.AgentStatusSnapshot, 0, len(c.agents))
	for _, v := range c.agents {
		out = append(out, v)
	}
	c.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// SetOperation records the current state of one operation.
func (c *Center) SetOperation(op statuscenter.OperationSnapshot) {
	if c == nil || op.ID == "" {
		return
	}
	now := time.Now()
	c.mu.Lock()
	previous := c.operations[op.ID]
	if op.StartedAt.IsZero() {
		op.StartedAt = previous.StartedAt
	}
	if operationTerminal(op.State) && op.EndedAt.IsZero() {
		op.EndedAt = previous.EndedAt
	}
	if op.StartedAt.IsZero() {
		op.StartedAt = now
	}
	if operationTerminal(op.State) && op.EndedAt.IsZero() {
		op.EndedAt = now
	}
	if previous, exists := c.operations[op.ID]; exists && operationEquivalent(previous, op) {
		c.mu.Unlock()
		return
	}
	op.UpdatedAt = now
	c.operations[op.ID] = op
	c.pruneOperationsLocked(now)
	c.bumpVersionLocked()
	c.mu.Unlock()
}

func (c *Center) pruneOperationsLocked(now time.Time) {
	cutoff := now.Add(-statusOperationRetention)
	for id, operation := range c.operations {
		if operationTerminal(operation.State) && !operation.EndedAt.IsZero() && operation.EndedAt.Before(cutoff) {
			delete(c.operations, id)
		}
	}
	for len(c.operations) > statusOperationLimit {
		oldestID := ""
		var oldest time.Time
		for id, operation := range c.operations {
			if !operationTerminal(operation.State) {
				continue
			}
			when := operation.EndedAt
			if when.IsZero() {
				when = operation.UpdatedAt
			}
			if oldestID == "" || when.Before(oldest) {
				oldestID, oldest = id, when
			}
		}
		if oldestID == "" {
			break
		}
		delete(c.operations, oldestID)
	}
}

func operationEquivalent(a, b statuscenter.OperationSnapshot) bool {
	return a.ID == b.ID && a.Owner == b.Owner && a.Kind == b.Kind && a.Label == b.Label &&
		a.Detail == b.Detail && a.State == b.State && a.Progress == b.Progress &&
		a.Total == b.Total && a.Unit == b.Unit && a.StartedAt.Equal(b.StartedAt) &&
		a.EndedAt.Equal(b.EndedAt) && a.Cancellable == b.Cancellable &&
		a.OutputRef == b.OutputRef && a.Error == b.Error
}

// Operations returns the operations, the active ones first.
func (c *Center) Operations() []statuscenter.OperationSnapshot {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	out := make([]statuscenter.OperationSnapshot, 0, len(c.operations))
	for _, op := range c.operations {
		out = append(out, op)
	}
	c.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		it, jt := operationTerminal(out[i].State), operationTerminal(out[j].State)
		if it != jt {
			return !it
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// FinishOperations settles every open operation that belongs to one owner.
func (c *Center) FinishOperations(ownerID string, state statuscenter.OperationState, errText string) {
	if c == nil || ownerID == "" {
		return
	}
	now := time.Now()
	c.mu.Lock()
	for id, op := range c.operations {
		// A turn can finish while its background commands continue. Only their
		// command manager's snapshot owns settlement of those operations.
		if op.Owner.ID != ownerID || operationTerminal(op.State) || op.Kind == "background-command" {
			continue
		}
		op.State, op.Error, op.UpdatedAt, op.EndedAt = state, errText, now, now
		c.operations[id] = op
		c.bumpVersionLocked()
	}
	c.mu.Unlock()
}

// FinishOperation settles one open operation.
func (c *Center) FinishOperation(id string, state statuscenter.OperationState, errText string) {
	if c == nil || id == "" {
		return
	}
	now := time.Now()
	c.mu.Lock()
	op, ok := c.operations[id]
	if ok && !operationTerminal(op.State) {
		op.State, op.Error, op.UpdatedAt, op.EndedAt = state, errText, now, now
		c.operations[id] = op
		c.bumpVersionLocked()
	}
	c.mu.Unlock()
}

func operationTerminal(state statuscenter.OperationState) bool {
	return state == statuscenter.OperationSucceeded || state == statuscenter.OperationFailed || state == statuscenter.OperationCancelled
}

// SetIssue records an issue unless the same report is already open.
func (c *Center) SetIssue(issue statuscenter.IssueSnapshot) {
	if c == nil || issue.ID == "" {
		return
	}
	c.mu.Lock()
	if previous, exists := c.issues[issue.ID]; exists && issue.SameOpenReport(previous) {
		c.mu.Unlock()
		return
	}
	issue.UpdatedAt = time.Now()
	c.issues[issue.ID] = issue
	c.bumpVersionLocked()
	c.mu.Unlock()
	if issue.ResolvedAt.IsZero() && issue.Severity >= statuscenter.SeverityWarning && c.logger != nil {
		pairs := append([]any{"id", issue.ID}, noticeLogPairs(issue.Severity, "", issue.Owner, issue.Summary, issue.Detail)...)
		logAtSeverity(c.logger, issue.Severity, "ISSUE", "open", pairs...)
	}
}

// ResolveIssue retires an active issue without changing its notice history.
func (c *Center) ResolveIssue(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	issue, ok := c.issues[id]
	resolved := ok && issue.ResolvedAt.IsZero()
	if resolved {
		issue.ResolvedAt = time.Now()
		issue.UpdatedAt = issue.ResolvedAt
		c.issues[id] = issue
		c.bumpVersionLocked()
	}
	c.mu.Unlock()
	if resolved && issue.Severity >= statuscenter.SeverityWarning && c.logger != nil {
		c.logger.Info("ISSUE", "resolved", "id", id)
	}
}

// Issues returns the issues, the open ones first.
func (c *Center) Issues() []statuscenter.IssueSnapshot {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	out := make([]statuscenter.IssueSnapshot, 0, len(c.issues))
	for _, issue := range c.issues {
		out = append(out, issue)
	}
	c.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		ir, jr := !out[i].ResolvedAt.IsZero(), !out[j].ResolvedAt.IsZero()
		if ir != jr {
			return !ir
		}
		if out[i].Severity != out[j].Severity {
			return out[i].Severity > out[j].Severity
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// The sources of notices about a run of an agent that failed or stopped.
const (
	NoticeSourceRun      = "agent"
	NoticeSourceRecovery = "recovery"
)

// Notify records a notification and returns its id.
func (c *Center) Notify(n statuscenter.NotificationRecord) string {
	return c.notify(n, false)
}

// NotifyOnce records immutable evidence with an exact, source-owned ID. Unlike
// Notify's repeated occurrences, a replay cannot reset its user-managed state.
func (c *Center) NotifyOnce(n statuscenter.NotificationRecord) string {
	if n.ID == "" {
		return ""
	}
	return c.notify(n, true)
}

func (c *Center) notify(n statuscenter.NotificationRecord, once bool) string {
	if c == nil || strings.TrimSpace(n.Summary) == "" {
		return ""
	}
	now := time.Now()
	c.mu.Lock()
	if c.clearedSessions[n.Owner.SessionID] {
		c.mu.Unlock()
		return ""
	}
	if once {
		if _, exists := c.byNoticeID[n.ID]; exists {
			c.mu.Unlock()
			return n.ID
		}
	}
	if !once && n.DedupKey != "" {
		for i := len(c.notifications) - 1; i >= 0; i-- {
			old := &c.notifications[i]
			if old.DedupKey == n.DedupKey && old.ResolvedAt.IsZero() && !old.Dismissed {
				old.Summary, old.Detail, old.Severity = n.Summary, n.Detail, n.Severity
				old.UpdatedAt, old.Read = now, false
				old.Occurrences++
				old.Actions = append([]statuscenter.Action(nil), n.Actions...)
				updated := *old
				c.noticeLog.change(old.ID)
				c.bumpVersionLocked()
				c.mu.Unlock()
				LogNotice(c.logger, updated)
				c.enqueue(statusPersistRequest{kind: persistNotice, notice: updated})
				return updated.ID
			}
		}
	}
	c.nextID++
	if n.ID == "" {
		n.ID = fmt.Sprintf("notice-%d-%d", now.UnixNano(), c.nextID)
	}
	if n.Occurrences < 1 {
		n.Occurrences = 1
	}
	n.CreatedAt, n.UpdatedAt = now, now
	c.notifications = append(c.notifications, n)
	c.noticeLog.change(n.ID)
	c.bumpVersionLocked()
	c.pruneLocked(now)
	c.reindexLocked()
	c.mu.Unlock()
	LogNotice(c.logger, n)
	c.enqueue(statusPersistRequest{kind: persistNotice, notice: n})
	return n.ID
}

// ClearSession removes a cleared session’s retained state and rejects late notice publication.
func (c *Center) ClearSession(ctx context.Context, sessionID string) error {
	c.persistWriteMu.Lock()
	defer c.persistWriteMu.Unlock()
	c.mu.Lock()
	if c.clearedSessions == nil {
		c.clearedSessions = make(map[string]bool)
	}
	c.clearedSessions[sessionID] = true
	kept := c.notifications[:0]
	for _, n := range c.notifications {
		if n.Owner.SessionID != sessionID {
			kept = append(kept, n)
		} else {
			c.noticeLog.remove(n.ID)
		}
	}
	clear(c.notifications[len(kept):])
	c.notifications = kept
	c.reindexLocked()
	for id, op := range c.operations {
		if op.Owner.SessionID == sessionID {
			delete(c.operations, id)
		}
	}
	c.bumpVersionLocked()
	c.mu.Unlock()
	if c.db == nil {
		return nil
	}
	_, err := c.db.ExecContext(ctx, `DELETE FROM workspace_notifications WHERE session_id=?`, sessionID)
	return err
}

// Notifications returns notices newest first. Include history for diagnostics.
func (c *Center) Notifications(includeHistory bool) []statuscenter.NotificationRecord {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	out := make([]statuscenter.NotificationRecord, 0, len(c.notifications))
	for _, n := range slices.Backward(c.notifications) {

		if includeHistory || n.VisibleInNotices() {
			out = append(out, n)
		}
	}
	c.mu.RUnlock()
	return out
}

// UnreadCount reports the number of active notices the user has not read.
func (c *Center) UnreadCount() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	count := 0
	for i := range c.notifications {
		n := &c.notifications[i]
		if n.VisibleInNotices() && !n.Read && !n.Transient {
			count++
		}
	}
	return count
}

// LatestUnread returns the newest unread notification at or above a severity.
func (c *Center) LatestUnread(minSeverity statuscenter.Severity) (statuscenter.NotificationRecord, bool) {
	for _, n := range c.Notifications(false) {
		if !n.Read && !n.Transient && n.Severity >= minSeverity {
			return n, true
		}
	}
	return statuscenter.NotificationRecord{}, false
}

// LatestTransient returns the newest transient notification younger than maxAge.
func (c *Center) LatestTransient(now time.Time, maxAge time.Duration) (statuscenter.NotificationRecord, bool) {
	if c == nil {
		return statuscenter.NotificationRecord{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for i := len(c.notifications) - 1; i >= 0; i-- {
		n := &c.notifications[i]
		if n.VisibleInNotices() && n.Transient && now.Sub(n.UpdatedAt) <= maxAge {
			return *n, true
		}
	}
	return statuscenter.NotificationRecord{}, false
}

// MarkRead sets the read state without changing the last occurrence time.
func (c *Center) MarkRead(id string, read bool) bool {
	return c.updateNotice(id, func(n *statuscenter.NotificationRecord) { n.Read = read })
}

// Dismiss removes a notice from the active list while keeping its history.
func (c *Center) Dismiss(id string) bool {
	return c.updateNotice(id, func(n *statuscenter.NotificationRecord) { n.Dismissed, n.Read = true, true })
}

// ResolveNotification records that the condition behind a notice was resolved.
// It needs no attention from then on, so it counts as read.
func (c *Center) ResolveNotification(id string) bool {
	return c.updateNotice(id, func(n *statuscenter.NotificationRecord) {
		if n.ResolvedAt.IsZero() {
			n.ResolvedAt, n.Read = time.Now(), true
		}
	})
}

// ResolveAgentFailures resolves the notices that say that a run of the agent
// failed or stopped. A later run that ends well corrects them.
func (c *Center) ResolveAgentFailures(agentID string) {
	if c == nil {
		return
	}
	var ids []string
	c.mu.RLock()
	for i := range c.notifications {
		n := &c.notifications[i]
		if n.Owner.Kind == statuscenter.ResourceAgent && n.Owner.ID == agentID && n.ResolvedAt.IsZero() && !n.Dismissed &&
			(n.Source == NoticeSourceRun || n.Source == NoticeSourceRecovery) {
			ids = append(ids, n.ID)
		}
	}
	c.mu.RUnlock()
	for _, id := range ids {
		c.ResolveNotification(id)
	}
}

func (c *Center) updateNotice(id string, fn func(*statuscenter.NotificationRecord)) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	i, ok := c.byNoticeID[id]
	if !ok || i < 0 || i >= len(c.notifications) {
		c.mu.Unlock()
		return false
	}
	previous := c.notifications[i]
	fn(&c.notifications[i])
	if previous.Read == c.notifications[i].Read && previous.Dismissed == c.notifications[i].Dismissed && previous.ResolvedAt.Equal(c.notifications[i].ResolvedAt) {
		c.mu.Unlock()
		return true
	}
	// Read, dismiss, and resolve do not create a new occurrence.
	c.bumpVersionLocked()
	n := c.notifications[i]
	c.noticeLog.change(n.ID)
	c.mu.Unlock()
	c.enqueue(statusPersistRequest{kind: persistNotice, notice: n})
	return true
}

// Changed atomically captures the version and a broadcast closed by the next
// semantic mutation. Capturing before reading projections fences concurrent
// changes without polling, callbacks, or a watcher goroutine.
func (c *Center) Changed() (uint64, <-chan struct{}) {
	if c == nil {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changed == nil {
		c.changed = make(chan struct{})
	}
	return c.version, c.changed
}

func (c *Center) bumpVersionLocked() {
	c.version++
	if c.changed != nil {
		close(c.changed)
		c.changed = nil
	}
}

// Version returns the monotonic projection revision.
func (c *Center) Version() uint64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.version
}

func (c *Center) pruneLocked(now time.Time) {
	cutoff := now.Add(-statusRetention)
	kept := c.notifications[:0]
	for _, n := range c.notifications {
		live := n.ResolvedAt.IsZero() && n.Severity >= statuscenter.SeverityWarning
		if live || n.UpdatedAt.After(cutoff) {
			kept = append(kept, n)
		} else {
			c.noticeLog.remove(n.ID)
			c.enqueue(statusPersistRequest{kind: persistDeleteNotice, id: n.ID})
		}
	}
	c.notifications = kept
	if len(c.notifications) <= statusNotificationLimit {
		return
	}
	drop := len(c.notifications) - statusNotificationLimit
	for i := 0; i < len(c.notifications) && drop > 0; i++ {
		n := c.notifications[i]
		if n.ResolvedAt.IsZero() && n.Severity >= statuscenter.SeverityWarning {
			continue
		}
		c.noticeLog.remove(n.ID)
		c.enqueue(statusPersistRequest{kind: persistDeleteNotice, id: n.ID})
		c.notifications = append(c.notifications[:i], c.notifications[i+1:]...)
		i--
		drop--
	}
	for drop > 0 && len(c.notifications) > 0 {
		oldest := c.notifications[0]
		c.noticeLog.remove(oldest.ID)
		c.enqueue(statusPersistRequest{kind: persistDeleteNotice, id: oldest.ID})
		c.notifications = c.notifications[1:]
		drop--
	}
}

func (c *Center) reindexLocked() {
	c.byNoticeID = make(map[string]int, len(c.notifications))
	for i := range c.notifications {
		c.byNoticeID[c.notifications[i].ID] = i
	}
}

func (c *Center) enqueue(req statusPersistRequest) {
	if c == nil || c.db == nil {
		return
	}
	c.lifecycleMu.Lock()
	closed := c.closed
	c.lifecycleMu.Unlock()
	if closed {
		return
	}
	c.persistMu.Lock()
	key := req.id
	if req.kind == persistNotice {
		key = req.notice.ID
	}
	if _, exists := c.persistQueue[key]; !exists {
		if len(c.persistQueue) >= statusPersistQueueLimit {
			if req.kind == persistDeleteNotice {
				c.persistMu.Unlock()
				return
			}
			for index, pendingKey := range c.persistOrder {
				if c.persistQueue[pendingKey].kind == persistDeleteNotice {
					delete(c.persistQueue, pendingKey)
					c.persistOrder = append(c.persistOrder[:index], c.persistOrder[index+1:]...)
					break
				}
			}
		}
		c.persistOrder = append(c.persistOrder, key)
	}
	c.persistQueue[key] = req
	c.persistMu.Unlock()
	select {
	case c.persistWake <- struct{}{}:
	default:
	}
}

func (c *Center) persistLoop() {
	defer close(c.persistDone)
	for {
		select {
		case <-c.persistWake:
			c.drainPersistence()
		case <-c.persistStop:
			c.drainPersistence()
			return
		}
	}
}

func (c *Center) drainPersistence() {
	for {
		c.persistMu.Lock()
		if len(c.persistOrder) == 0 {
			c.persistMu.Unlock()
			return
		}
		queue := make([]statusPersistRequest, 0, len(c.persistOrder))
		for _, key := range c.persistOrder {
			queue = append(queue, c.persistQueue[key])
		}
		c.persistQueue = make(map[string]statusPersistRequest)
		c.persistOrder = nil
		c.persistMu.Unlock()
		for _, req := range queue {
			var err error
			switch req.kind {
			case persistDeleteNotice:
				_, err = c.db.Exec(`DELETE FROM workspace_notifications WHERE id=?`, req.id)
			default:
				err = c.persistNotice(req.notice)
			}
			if err != nil && c.logger != nil {
				c.logger.Warn("STATUS", "notification_persist_failed", "error", err.Error())
			}
		}
	}
}

func (c *Center) persistNotice(n statuscenter.NotificationRecord) error {
	c.persistWriteMu.Lock()
	defer c.persistWriteMu.Unlock()
	c.mu.RLock()
	cleared := c.clearedSessions[n.Owner.SessionID]
	c.mu.RUnlock()
	if cleared {
		return nil
	}
	actions, _ := json.Marshal(n.Actions)
	resolved := int64(0)
	if !n.ResolvedAt.IsZero() {
		resolved = n.ResolvedAt.UnixNano()
	}
	_, err := c.db.Exec(`
		INSERT INTO workspace_notifications (
			id, dedup_key, owner_kind, owner_id, session_id, parent_id, severity,
			source, summary, detail, created_at, updated_at, resolved_at, occurrences,
			is_read, dismissed, transient, actions_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			dedup_key=excluded.dedup_key, severity=excluded.severity,
			summary=excluded.summary, detail=excluded.detail,
			updated_at=excluded.updated_at, resolved_at=excluded.resolved_at,
			occurrences=excluded.occurrences, is_read=excluded.is_read,
			dismissed=excluded.dismissed, transient=excluded.transient,
			actions_json=excluded.actions_json
	`, n.ID, n.DedupKey, n.Owner.Kind, n.Owner.ID, n.Owner.SessionID, n.Owner.ParentID,
		n.Severity, n.Source, n.Summary, n.Detail, n.CreatedAt.UnixNano(),
		n.UpdatedAt.UnixNano(), resolved, n.Occurrences, n.Read, n.Dismissed,
		n.Transient, string(actions))
	return err
}

// noticeLogDetailLimit bounds the detail text of one logged notice.
const noticeLogDetailLimit = 4 << 10

// LogNotice writes a warning or an error that the user sees to log, so the
// log shows what the user saw and when. A repeated notice is written at its
// 1st, 2nd, 4th, 8th... occurrence. Information is written only when it answers
// an action of the user, because that answer can be a refusal.
func LogNotice(log Logger, n statuscenter.NotificationRecord) {
	if log == nil || n.Severity < statuscenter.SeverityWarning && n.Source != "feedback" || n.Occurrences&(n.Occurrences-1) != 0 {
		return
	}
	pairs := noticeLogPairs(n.Severity, n.Source, n.Owner, n.Summary, n.Detail)
	if n.Occurrences > 1 {
		pairs = append(pairs, "occurrences", n.Occurrences)
	}
	logAtSeverity(log, n.Severity, "NOTICE", "shown", pairs...)
}

func noticeLogPairs(severity statuscenter.Severity, source string, owner statuscenter.ResourceRef, summary, detail string) []any {
	pairs := []any{"severity", severityLogName(severity)}
	if source != "" {
		pairs = append(pairs, "source", source)
	}
	if owner.Kind != "" {
		pairs = append(pairs, "owner", string(owner.Kind)+":"+owner.ID)
	}
	pairs = append(pairs, "summary", summary)
	if detail = strings.TrimSpace(detail); detail != "" && detail != summary {
		if len(detail) > noticeLogDetailLimit {
			detail = strings.ToValidUTF8(detail[:noticeLogDetailLimit], "") + "…"
		}
		pairs = append(pairs, "detail", detail)
	}
	return pairs
}

func logAtSeverity(log Logger, severity statuscenter.Severity, tag, msg string, pairs ...any) {
	if severity >= statuscenter.SeverityError {
		log.Error(tag, msg, pairs...)
		return
	}
	if severity < statuscenter.SeverityWarning {
		log.Info(tag, msg, pairs...)
		return
	}
	log.Warn(tag, msg, pairs...)
}

func severityLogName(severity statuscenter.Severity) string {
	switch {
	case severity >= statuscenter.SeverityCritical:
		return "critical"
	case severity >= statuscenter.SeverityError:
		return "error"
	case severity >= statuscenter.SeverityWarning:
		return "warning"
	}
	return "info"
}
