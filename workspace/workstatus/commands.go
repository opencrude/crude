package workstatus

import (
	"crypto/sha256"
	"fmt"

	"crude/types/statuscenter"
	"crude/workspace/commandrun"
)

func backgroundCommandID(owner statuscenter.ResourceRef, command commandrun.Info) string {
	// Quote variable-length fields and normalize time to its instant: local
	// timezone and monotonic-clock metadata are not execution identity.
	key := fmt.Sprintf("%q:%q:%q:%d:%d", owner.ID, owner.SessionID, command.Handle, command.PID, command.StartedAt.UnixNano())
	return fmt.Sprintf("command:%x", sha256.Sum256([]byte(key)))
}

// RunningCommands counts live jobs in the owner's latest observation, not
// the operation history, which can retain jobs after a session is replaced.
func (c *Center) RunningCommands(owner statuscenter.ResourceRef) int {
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	count := 0
	for _, op := range c.backgroundCommands[owner.ID] {
		if op.Owner.SessionID == owner.SessionID && op.State == statuscenter.OperationRunning {
			count++
		}
	}
	return count
}

// ObserveCommands replaces the retained job observation for one exact resource owner.
func (c *Center) ObserveCommands(owner statuscenter.ResourceRef, commands []commandrun.Info) {
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	previous := c.backgroundCommands[owner.ID]
	current := make(map[string]statuscenter.OperationSnapshot, len(commands))
	for _, command := range commands {
		if command.Handle == "" || command.Ref().ExecutionID() == "" {
			continue
		}
		state := statuscenter.OperationRunning
		switch command.Status {
		case commandrun.AsyncRunning:
		case commandrun.AsyncCompleted:
			state = statuscenter.OperationSucceeded
		case commandrun.AsyncFailed:
			state = statuscenter.OperationFailed
		case commandrun.AsyncKilled:
			state = statuscenter.OperationCancelled
		default:
			continue
		}
		id := backgroundCommandID(owner, command)
		op := statuscenter.OperationSnapshot{
			ID: id, Owner: owner, Kind: "background-command", Label: command.Command,
			State: state, StartedAt: command.StartedAt, EndedAt: command.EndedAt,
			Detail: command.Progress.Phase, Progress: command.Progress.Current, Total: command.Progress.Total, Error: command.Error, OutputRef: command.Handle, Cancellable: state == statuscenter.OperationRunning,
		}
		old, observed := previous[id]
		if observed && (operationTerminal(old.State) || operationEquivalent(old, op)) {
			current[id] = old
			continue
		}
		current[id] = op
		c.SetOperation(op)
		// A process exit is already delivered to its caller and remains in
		// Background Jobs. A nonzero exit (including a failed test or a search
		// with no matches) is not also an IDE failure.
		if state == statuscenter.OperationFailed &&
			(command.TaskID != "" || command.Uncertain || command.ExitCode <= 0) {
			label := command.Handle
			if command.TaskID != "" {
				label = command.Command
			}
			c.NotifyOnce(statuscenter.NotificationRecord{
				ID: id + ":failed", DedupKey: id + ":failed", Owner: owner,
				Severity: statuscenter.SeverityError, Source: "background-command",
				Summary: fmt.Sprintf("Background job failed: %s", label), Detail: command.Error,
				Actions: []statuscenter.Action{{ID: "status.switch", Label: "Inspect agent", Enabled: true}},
			})
		}
	}
	if len(current) == 0 {
		delete(c.backgroundCommands, owner.ID)
		return
	}
	if c.backgroundCommands == nil {
		c.backgroundCommands = make(map[string]map[string]statuscenter.OperationSnapshot)
	}
	c.backgroundCommands[owner.ID] = current
}
