package projectstore

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"crude/internal/fileuri"
	"crude/types/accounting"
)

// The report reads one conversation and its subagents: running spend, the
// main agent's context use, prompts and steering, tool calls joined to their
// results, failed requests and disk use. A path in the name is refused.
func TestAgentReportReadsOneConversation(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	root := filepath.Join(dir, "sessions", "one.db")
	first := usageRecord("r1", "opus", 1.5, true, now.Add(-time.Hour))
	first.ContextUsed, first.ContextWindow = 50_000, 200_000
	second := usageRecord("r2", "opus", 0.5, true, now)
	second.ContextUsed, second.ContextWindow, second.Outcome = 150_000, 200_000, accounting.Failed
	writeUsage(t, root, first, second)
	writeUsage(t, filepath.Join(dir, "sessions", "one", "subagents", "child.db"), usageRecord("c1", "flash", 0.25, true, now))
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(root, ""))
	if err != nil {
		t.Fatal(err)
	}
	at := now.UnixNano()
	for i, row := range []struct{ role, origin, calls, callID string }{
		{"user", "human", "", ""},
		{"user", "human_steering", "", ""},
		{"user", "human", "", ""},
		{"assistant", "assistant", `[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{}"}},{"id":"c2","type":"function","function":{"name":"read_file","arguments":"{}"}}]`, ""},
		{"tool", "tool", "", "c1"},
		{"tool", "tool", "", "c2"},
	} {
		failed := 0
		if row.callID == "c2" {
			failed = 1
		}
		if _, err := db.Exec(`INSERT INTO messages(role,origin,visibility,tool_calls,tool_call_id,tool_error,sequence_num,turn_number,created_at) VALUES(?,?,'conversation',NULLIF(?,''),NULLIF(?,''),?,?,1,?)`,
			row.role, row.origin, row.calls, row.callID, failed, i, at); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	report, err := ReadAgentReport(t.Context(), dir, "one")
	if err != nil {
		t.Fatal(err)
	}
	if report.Requests != 3 || report.CostUSD != 2.25 || report.Subagents != 1 || report.Unreadable != 0 {
		t.Fatalf("totals = %+v", report)
	}
	if len(report.Spend) != 3 || report.Spend[len(report.Spend)-1].Value != 2.25 {
		t.Fatalf("spend must run to the total: %+v", report.Spend)
	}
	if len(report.Context) != 2 || report.Context[1].Value != 150_000 || report.Context[1].Limit != 200_000 {
		t.Fatalf("context must be the main agent's: %+v", report.Context)
	}
	if report.Prompts != 2 || report.Steering != 1 || report.Replies != 1 || report.ToolCalls != 2 || report.ToolErrors != 1 {
		t.Fatalf("events = %+v", report)
	}
	hours := 0
	for _, count := range report.PromptHours {
		hours += count
	}
	if hours != 3 || len(report.PromptDays) != AgentReportDays || report.PromptDays[len(report.PromptDays)-1].Count != 3 {
		t.Fatalf("prompt pattern: hours=%d days=%+v", hours, report.PromptDays)
	}
	if len(report.Tools) != 1 || report.Tools[0] != (ToolCount{Name: "read_file", Calls: 2, Errors: 1}) {
		t.Fatalf("tools = %+v", report.Tools)
	}
	if len(report.Errors) != 1 || report.Errors[0].Count != 1 {
		t.Fatalf("failed requests = %+v", report.Errors)
	}
	if report.DatabaseBytes <= 0 || report.SubagentBytes <= 0 {
		t.Fatalf("disk use = %+v", report)
	}
	for _, bad := range []string{"", "../one", `..\one`, "a/b", ".hidden"} {
		if _, err := ReadAgentReport(t.Context(), dir, bad); err == nil {
			t.Fatalf("ReadAgentReport accepted %q", bad)
		}
	}
}

// Long histories are combined into a bounded number of points; context
// keeps each step's peak.
func TestThinPointsKeepsPeaks(t *testing.T) {
	var points []ReportPoint
	for i := range 1000 {
		value := 1.0
		if i == 503 {
			value = 99
		}
		points = append(points, ReportPoint{At: int64(i), Value: value})
	}
	thin := thinPoints(points, AgentReportPoints, true)
	peak := 0.0
	for _, point := range thin {
		peak = max(peak, point.Value)
	}
	if len(thin) != AgentReportPoints || peak != 99 || thin[len(thin)-1].At != 999 {
		t.Fatalf("thin = %d points, peak %v, last %d", len(thin), peak, thin[len(thin)-1].At)
	}
}
