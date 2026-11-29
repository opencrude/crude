package turnloop

import (
	"fmt"
	"strings"
	"time"

	"crude/workspace/fileio"
)

func BuildSubAgentStatus(mgr *SubAgentManager) string {
	if mgr == nil {
		return ""
	}
	entries := mgr.ListStatus(false)
	if len(entries) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Sub-Agents\n")
	for _, e := range entries {
		marker := "→"
		switch e.Status {
		case "completed":
			marker = "✓"
		case "failed_timeout", "failed_error", "failed_policy", "failed_quota":
			marker = "✗"
		case "cancelled":
			marker = "!"
		}
		line := fmt.Sprintf("  %s [%s:%s]: %s", marker, e.Category, e.Name, e.Status)
		if e.ElapsedSeconds > 0 {
			line += fmt.Sprintf(" (%ds, %d steps)", e.ElapsedSeconds, e.StepsUsed)
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	return strings.TrimSpace(sb.String())
}

func BuildAsyncCommandStatus(mgr *fileio.AsyncCommandManager) string {
	commands := mgr.List()
	if len(commands) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Async Commands\n")
	shown := 0
	for _, c := range commands {
		if c.Status != fileio.AsyncRunning && time.Since(c.EndedAt) > 60*time.Second {
			continue
		}
		shown++
		marker := "?"
		switch c.Status {
		case fileio.AsyncRunning:
			marker = "→"
		case fileio.AsyncCompleted:
			marker = "✓"
		case fileio.AsyncFailed:
			marker = "✗"
		case fileio.AsyncKilled:
			marker = "!"
		}
		dur := c.Duration.Round(time.Second).String()
		if c.TaskID != "" {
			fmt.Fprintf(&sb, "  %s [%s]: %s (%s) %s", marker, c.Handle, c.Status, dur, c.Progress.Phase)
		} else {
			fmt.Fprintf(&sb, "  %s [%s]: %s (PID %d, %s)", marker, c.Handle, c.Status, c.PID, dur)
		}
		if c.Status == fileio.AsyncFailed && c.Error != "" {
			sb.WriteString(" — ")
			sb.WriteString(c.Error)
		}
		sb.WriteByte('\n')
		if tail := mgr.OutputTail(c.Handle, 250); tail != "" {
			for line := range strings.SplitSeq(strings.TrimRight(tail, "\n"), "\n") {
				sb.WriteString("    | ")
				sb.WriteString(line)
				sb.WriteByte('\n')
			}
		}
	}
	if shown == 0 {
		return ""
	}
	return strings.TrimSpace(sb.String())
}
