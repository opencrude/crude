package transcript

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"crude/types/accounting"
	"crude/types/conversation"
)

// CompactionDetail builds the same optional disclosure for live and restored
// checkpoints. An older operation has no audit, not a zero-size summary.
func CompactionDetail(raw string, after int) string {
	var a accounting.CompactionAudit
	if raw == "" || json.Unmarshal([]byte(raw), &a) != nil || after <= 0 || a.Total() != after {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Reason: %s", a.Reason)
	switch {
	case a.ConfiguredPercent > 0:
		fmt.Fprintf(&b, "\nSetting: %d%%", a.ConfiguredPercent)
	case a.ConfiguredPercent < 0:
		b.WriteString("\nSetting: Off")
	default:
		b.WriteString("\nSetting: Auto")
	}
	if a.InputLimit > 0 {
		fmt.Fprintf(&b, "\nInput limit: %d tokens", a.InputLimit)
	}
	if a.PeakGrowth > 0 {
		fmt.Fprintf(&b, "\nLargest step: %d tokens", a.PeakGrowth)
	}
	if a.PeakCorrection != 0 {
		fmt.Fprintf(&b, "\nLargest estimate correction: %+d tokens", a.PeakCorrection)
	}
	b.WriteString("\nEstimated tokens after compaction:")
	for _, part := range []struct {
		name string
		n    int
	}{
		{"Instructions", a.SystemTokens}, {"Tools", a.ToolTokens},
		{"Summary", a.SummaryTokens}, {"Earlier requests", a.AnsweredTokens},
		{"Current request and attachments", a.PendingTokens}, {"Work record", a.WorkTokens},
		{"Current state", a.RuntimeTokens}, {"  Commands in current state", a.CommandTokens},
	} {
		if part.n > 0 {
			fmt.Fprintf(&b, "\n%s: %d", part.name, part.n)
		}
	}
	if a.SettledCommands > 0 {
		fmt.Fprintf(&b, "\nFinished commands in history: %d", a.SettledCommands)
	}
	return b.String()
}

// TurnStatus describes one transient phase or durable operation row.
type TurnStatus struct {
	Phase         string
	Progress      int
	Provider      string
	UploadedBytes int64
	TotalBytes    int64
	BeforeTokens  int
	AfterTokens   int
	OperationID   string
	Trigger       string
	StageName     string
	StageIndex    int
	Completed     int
	StageCount    int
	RetryAttempt  int
	RetryAt       time.Time
	RetryLimit    int
	ContextWindow int
	Detail        string
	ProviderID    string
	AccountID     string
	ModelID       string
}

// UpdateTurnStatus maintains transient turn status or one ID-keyed durable
// operation row. Compaction rows remain after terminal completion and are
// restored from the backend operation ledger on resume.
func (c *Conversation) UpdateTurnStatus(status TurnStatus) {
	if c == nil || status.Phase == "" {
		return
	}
	status.Progress = max(0, min(100, status.Progress))
	status.TotalBytes = max(int64(0), status.TotalBytes)
	status.UploadedBytes = max(int64(0), min(status.TotalBytes, status.UploadedBytes))
	message := c.activeTurnStatus(status.OperationID)
	if status.Phase == conversation.CompactionQueued && (status.OperationID == "" || message != nil) {
		// A duplicate request reuses the operation, never its initial phase.
		return
	}
	if message == nil {
		message = &conversation.Message{
			InternalID:             c.nextMessageID(),
			Role:                   conversation.RoleStatus,
			Time:                   time.Now(),
			LifecyclePhase:         status.Phase,
			LifecycleProgress:      status.Progress,
			LifecycleProvider:      status.Provider,
			LifecycleUploadedBytes: status.UploadedBytes,
			LifecycleTotalBytes:    status.TotalBytes,
			LifecycleBeforeTokens:  status.BeforeTokens,
			LifecycleAfterTokens:   status.AfterTokens,
			LifecycleOperationID:   status.OperationID,
			LifecycleTrigger:       status.Trigger,
			LifecycleStageName:     status.StageName,
			LifecycleStageIndex:    status.StageIndex,
			LifecycleCompleted:     status.Completed,
			LifecycleStageCount:    status.StageCount,
			LifecycleRetryAttempt:  status.RetryAttempt,
			LifecycleRetryAt:       status.RetryAt,
			LifecycleRetryLimit:    status.RetryLimit,
			LifecycleContextWindow: status.ContextWindow,
			Content:                status.Detail,
			AccountID:              status.AccountID,
			ProviderID:             status.ProviderID,
			ModelID:                status.ModelID,
		}
		c.insertMessage(message)
		c.index(message)
		c.commitChange(message)
		return
	}
	if message.LifecyclePhase != status.Phase && status.OperationID == "" {
		message.Time = time.Now()
	}
	if status.Provider == "" && strings.HasPrefix(status.Phase, "compaction_") {
		// A compaction event without its writer keeps the writer it named.
		status.Provider = message.LifecycleProvider
	}
	if message.LifecyclePhase == status.Phase &&
		message.LifecycleProgress == status.Progress &&
		message.LifecycleProvider == status.Provider &&
		message.LifecycleUploadedBytes == status.UploadedBytes &&
		message.LifecycleTotalBytes == status.TotalBytes &&
		message.LifecycleBeforeTokens == status.BeforeTokens &&
		message.LifecycleAfterTokens == status.AfterTokens &&
		message.LifecycleOperationID == status.OperationID &&
		message.LifecycleTrigger == status.Trigger &&
		message.LifecycleStageName == status.StageName &&
		message.LifecycleStageIndex == status.StageIndex &&
		message.LifecycleCompleted == status.Completed &&
		message.LifecycleStageCount == status.StageCount &&
		message.LifecycleRetryAttempt == status.RetryAttempt &&
		message.LifecycleRetryAt.Equal(status.RetryAt) &&
		message.LifecycleRetryLimit == status.RetryLimit &&
		message.LifecycleContextWindow == status.ContextWindow &&
		message.Content == status.Detail &&
		message.AccountID == status.AccountID &&
		message.ProviderID == status.ProviderID &&
		message.ModelID == status.ModelID {
		return
	}
	message.LifecyclePhase = status.Phase
	message.LifecycleProgress = status.Progress
	message.LifecycleProvider = status.Provider
	message.LifecycleUploadedBytes = status.UploadedBytes
	message.LifecycleTotalBytes = status.TotalBytes
	message.LifecycleBeforeTokens = status.BeforeTokens
	message.LifecycleAfterTokens = status.AfterTokens
	message.LifecycleOperationID = status.OperationID
	message.LifecycleTrigger = status.Trigger
	message.LifecycleStageName = status.StageName
	message.LifecycleStageIndex = status.StageIndex
	message.LifecycleCompleted = status.Completed
	message.LifecycleStageCount = status.StageCount
	message.LifecycleRetryAttempt = status.RetryAttempt
	message.LifecycleRetryAt = status.RetryAt
	message.LifecycleRetryLimit = status.RetryLimit
	message.LifecycleContextWindow = status.ContextWindow
	message.Content = status.Detail
	if status.AccountID != "" {
		message.AccountID = status.AccountID
	}
	if status.ProviderID != "" {
		message.ProviderID = status.ProviderID
	}
	if status.ModelID != "" {
		message.ModelID = status.ModelID
	}
	c.moveBeforePending(message)
	c.commitChange(message)
}

// ClearTurnStatus removes an unconsumed lifecycle row when normal provider
// output starts or the turn ends.
func (c *Conversation) ClearTurnStatus() {
	if c == nil {
		return
	}
	changed := false
	kept := c.messages[:0]
	for _, message := range c.messages {
		if message.Role == conversation.RoleStatus && message.LifecycleOperationID == "" {
			delete(c.byID, message.InternalID)
			c.pendingChange.removed = append(c.pendingChange.removed, message.InternalID)
			c.pendingChange.structural = true
			changed = true
			continue
		}
		kept = append(kept, message)
	}
	if changed {
		c.messages = kept
		c.commitChange(nil)
	}
}

func (c *Conversation) activeTurnStatus(operationID string) *conversation.Message {
	for _, v := range slices.Backward(c.messages) {
		if v.Role == conversation.RoleStatus && v.LifecycleOperationID == operationID {
			return v
		}
	}
	return nil
}

func (c *Conversation) moveBeforePending(message *conversation.Message) {
	if len(c.messages) == 0 {
		return
	}
	current := -1
	for index, candidate := range c.messages {
		if candidate != message {
			continue
		}
		current = index
		break
	}
	if current < 0 {
		return
	}
	copy(c.messages[current:], c.messages[current+1:])
	c.messages = c.messages[:len(c.messages)-1]
	insertAt := len(c.messages)
	for insertAt > 0 && c.messages[insertAt-1].WaitingAtTail() {
		insertAt--
	}
	c.messages = append(c.messages, nil)
	copy(c.messages[insertAt+1:], c.messages[insertAt:])
	c.messages[insertAt] = message
	if current != insertAt {
		c.pendingChange.structural = true
	}
}

// OperationPhase returns the current phase of the exact status row.
func (c *Conversation) OperationPhase(id string) string {
	if row := c.activeTurnStatus(id); row != nil {
		return row.LifecyclePhase
	}
	return ""
}

// LastStatus returns only the facts needed from the last settled status row.
// A different last row means there is no status to report.
func (c *Conversation) LastStatus() (TurnStatus, bool) {
	row := c.lastNonPending()
	if row == nil || row.Role != conversation.RoleStatus {
		return TurnStatus{}, false
	}
	return TurnStatus{Phase: row.LifecyclePhase, OperationID: row.LifecycleOperationID, Trigger: row.LifecycleTrigger,
		RetryAttempt: row.LifecycleRetryAttempt, RetryLimit: row.LifecycleRetryLimit, RetryAt: row.LifecycleRetryAt, Detail: row.Content}, true
}
