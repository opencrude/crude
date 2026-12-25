package projectstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"crude/internal/damagedsession"
	"crude/internal/fileuri"
)

// AgentReport is what one saved conversation recorded: its model use over
// time, its disk use and how the person worked with it. The conversation's
// subagents are included. Costs that the provider or price table did not
// report are counted in UnknownCost and never estimated.
type AgentReport struct {
	SessionID   string `json:"session_id"`
	GeneratedAt int64  `json:"generated_unix_ns"`

	// Disk use: the conversation database with its journal files, the
	// subagent databases, and the other files in the session folder.
	DatabaseBytes int64 `json:"database_bytes"`
	SubagentBytes int64 `json:"subagent_bytes"`
	FolderBytes   int64 `json:"folder_bytes"`

	Requests     int         `json:"requests"`
	CostUSD      float64     `json:"cost_usd"`
	UnknownCost  int         `json:"unknown_cost,omitempty"`
	InputTokens  int64       `json:"input_tokens"`
	OutputTokens int64       `json:"output_tokens"`
	CachedTokens int64       `json:"cached_tokens"`
	First        int64       `json:"first_unix_ns,omitempty"`
	Last         int64       `json:"last_unix_ns,omitempty"`
	Models       []ModelCost `json:"models"`
	// Spend is the running cost, oldest first, at most AgentReportPoints.
	Spend []ReportPoint `json:"spend"`
	// Context is the main agent's context use per request, oldest first,
	// at most AgentReportPoints.
	Context []ReportPoint `json:"context"`

	Prompts    int `json:"prompts"`
	Steering   int `json:"steering"`
	Replies    int `json:"replies"`
	ToolCalls  int `json:"tool_calls"`
	ToolErrors int `json:"tool_errors"`
	Subagents  int `json:"subagents"`
	// PromptHours counts prompts and steering by local hour, 0 to 23.
	PromptHours []int `json:"prompt_hours"`
	// PromptDays counts prompts and steering on the last AgentReportDays
	// local days, oldest first. Day is formatted 2006-01-02.
	PromptDays []DayCount   `json:"prompt_days"`
	Tools      []ToolCount  `json:"tools"`
	Unreadable int          `json:"unreadable,omitempty"`
	Errors     []ErrorCount `json:"errors,omitempty"`
}

// ReportPoint is one value at one time. Limit is the context window for a
// context point and zero for a spend point.
type ReportPoint struct {
	At    int64   `json:"at_unix_ns"`
	Value float64 `json:"value"`
	Limit int64   `json:"limit,omitempty"`
}

// DayCount is a count on one local calendar day.
type DayCount struct {
	Day   string `json:"day"`
	Count int    `json:"count"`
}

// ToolCount is how often the conversation used one tool.
type ToolCount struct {
	Name   string `json:"name"`
	Calls  int    `json:"calls"`
	Errors int    `json:"errors"`
}

// ErrorCount is a request outcome other than success, with its count.
type ErrorCount struct {
	Outcome string `json:"outcome"`
	Count   int    `json:"count"`
}

// AgentReportPoints bounds each series; longer histories are combined into
// equal time steps.
const (
	AgentReportPoints = 120
	AgentReportDays   = 14
	agentReportTools  = 8
)

// ReadAgentReport reads one saved conversation of the workspace folder. It
// opens the databases read-only and never changes them.
func ReadAgentReport(ctx context.Context, workspaceDir, sessionID string) (AgentReport, error) {
	if sessionID == "" || sessionID != filepath.Base(sessionID) || strings.ContainsAny(sessionID, `/\:`) || strings.HasPrefix(sessionID, ".") {
		return AgentReport{}, fmt.Errorf("invalid conversation %q", sessionID)
	}
	root := filepath.Join(workspaceDir, "sessions")
	main := filepath.Join(root, sessionID+".db")
	if _, err := os.Stat(main); err != nil {
		return AgentReport{}, fmt.Errorf("conversation %s has no saved data: %w", sessionID, err)
	}
	now := time.Now()
	_, offset := now.Zone()
	report := AgentReport{SessionID: sessionID, GeneratedAt: now.UnixNano(), PromptHours: make([]int, 24)}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if info, err := os.Stat(main + suffix); err == nil {
			report.DatabaseBytes += info.Size()
		}
	}
	folder := filepath.Join(root, sessionID)
	subagents := filepath.Join(folder, "subagents")
	report.SubagentBytes = DirectorySize(subagents)
	report.FolderBytes = max(0, DirectorySize(folder)-report.SubagentBytes)

	databases := []string{main}
	if entries, err := os.ReadDir(subagents); err == nil {
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".db") {
				databases = append(databases, filepath.Join(subagents, entry.Name()))
			}
		}
	}
	report.Subagents = len(databases) - 1
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -(AgentReportDays - 1))
	read := agentReading{models: map[modelKey]ModelCost{}, days: map[string]int{}, tools: map[string]ToolCount{}, outcomes: map[string]int{}}
	for i, path := range databases {
		if err := ctx.Err(); err != nil {
			return AgentReport{}, err
		}
		if err := read.database(ctx, path, i == 0, offset, cutoff.UnixNano(), &report); err != nil {
			report.Unreadable++
		}
	}
	read.finish(&report, cutoff)
	return report, nil
}

type agentReading struct {
	models   map[modelKey]ModelCost
	spend    []ReportPoint
	context  []ReportPoint
	days     map[string]int
	tools    map[string]ToolCount
	outcomes map[string]int
}

func (a *agentReading) database(ctx context.Context, path string, main bool, offset int, cutoff int64, report *AgentReport) error {
	if err := damagedsession.Check(path); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, "mode=ro&_pragma=busy_timeout(1000)"))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, `SELECT model_id, provider_id, prompt_tokens, completion_tokens, cached_tokens, cost_usd, cost_known, context_used, context_window, request_outcome, created_at FROM usage_requests ORDER BY created_at`)
	if err != nil && !missingUsageTable(err) {
		return err
	}
	if err == nil {
		for rows.Next() {
			var model, provider, outcome string
			var input, output, cached, used, window, at int64
			var cost float64
			var known bool
			if err := rows.Scan(&model, &provider, &input, &output, &cached, &cost, &known, &used, &window, &outcome, &at); err != nil {
				_ = rows.Close()
				return err
			}
			key := modelKey{model, provider}
			entry := a.models[key]
			entry.ModelID, entry.ProviderID = model, provider
			entry.Requests++
			entry.InputTokens += input
			entry.OutputTokens += output
			entry.CachedTokens += cached
			entry.LastUsed = max(entry.LastUsed, at)
			report.Requests++
			report.InputTokens += input
			report.OutputTokens += output
			report.CachedTokens += cached
			report.First = earliest(report.First, at)
			report.Last = max(report.Last, at)
			if known {
				entry.CostUSD += cost
				report.CostUSD += cost
				a.spend = append(a.spend, ReportPoint{At: at, Value: cost})
			} else {
				entry.UnknownCost++
				report.UnknownCost++
			}
			a.models[key] = entry
			if main && used > 0 {
				a.context = append(a.context, ReportPoint{At: at, Value: float64(used), Limit: window})
			}
			if outcome == "failed" || outcome == "interrupted" {
				a.outcomes[outcome]++
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
	}
	var prompts, steering, replies, calls, failed int
	if err := db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(role='user' AND origin='human'),0),
		COALESCE(SUM(role='user' AND origin='human_steering'),0),
		COALESCE(SUM(role='assistant' AND visibility='conversation'),0),
		COALESCE(SUM(role='tool'),0),
		COALESCE(SUM(role='tool' AND tool_error<>0),0)
		FROM messages`).Scan(&prompts, &steering, &replies, &calls, &failed); err != nil {
		return err
	}
	report.Prompts += prompts
	report.Steering += steering
	report.Replies += replies
	report.ToolCalls += calls
	report.ToolErrors += failed
	human := `role='user' AND origin IN ('human','human_steering')`
	hours, err := db.QueryContext(ctx, `SELECT CAST(strftime('%H', created_at/1000000000 + ?, 'unixepoch') AS INTEGER), COUNT(*) FROM messages WHERE `+human+` GROUP BY 1`, offset)
	if err != nil {
		return err
	}
	for hours.Next() {
		var hour, count int
		if err := hours.Scan(&hour, &count); err != nil {
			_ = hours.Close()
			return err
		}
		if hour >= 0 && hour < 24 {
			report.PromptHours[hour] += count
		}
	}
	if err := errors.Join(hours.Err(), hours.Close()); err != nil {
		return err
	}
	days, err := db.QueryContext(ctx, `SELECT date(created_at/1000000000 + ?, 'unixepoch'), COUNT(*) FROM messages WHERE `+human+` AND created_at >= ? GROUP BY 1`, offset, cutoff)
	if err != nil {
		return err
	}
	for days.Next() {
		var day string
		var count int
		if err := days.Scan(&day, &count); err != nil {
			_ = days.Close()
			return err
		}
		a.days[day] += count
	}
	if err := errors.Join(days.Err(), days.Close()); err != nil {
		return err
	}
	// A tool result row has no tool name; the call that asked for it does.
	// The result's call ID joins the two.
	tools, err := db.QueryContext(ctx, `SELECT COALESCE(NULLIF(json_extract(c.value,'$.function.name'),''), json_extract(c.value,'$.name'), ''), COUNT(*), COALESCE(SUM(r.tool_error<>0),0)
		FROM messages m, json_each(CASE WHEN json_valid(m.tool_calls) THEN m.tool_calls ELSE '[]' END) c
		LEFT JOIN messages r ON r.role='tool' AND r.tool_call_id=json_extract(c.value,'$.id')
		WHERE m.role='assistant' GROUP BY 1`)
	if err != nil {
		return err
	}
	for tools.Next() {
		var tool ToolCount
		if err := tools.Scan(&tool.Name, &tool.Calls, &tool.Errors); err != nil {
			_ = tools.Close()
			return err
		}
		if tool.Name == "" {
			continue
		}
		entry := a.tools[tool.Name]
		entry.Name = tool.Name
		entry.Calls += tool.Calls
		entry.Errors += tool.Errors
		a.tools[tool.Name] = entry
	}
	return errors.Join(tools.Err(), tools.Close())
}

func (a *agentReading) finish(report *AgentReport, cutoff time.Time) {
	for _, model := range a.models {
		report.Models = append(report.Models, model)
	}
	sort.Slice(report.Models, func(i, j int) bool {
		if report.Models[i].CostUSD != report.Models[j].CostUSD {
			return report.Models[i].CostUSD > report.Models[j].CostUSD
		}
		return report.Models[i].Requests > report.Models[j].Requests
	})
	sort.SliceStable(a.spend, func(i, j int) bool { return a.spend[i].At < a.spend[j].At })
	total := 0.0
	for i := range a.spend {
		total += a.spend[i].Value
		a.spend[i].Value = total
	}
	report.Spend = thinPoints(a.spend, AgentReportPoints, false)
	report.Context = thinPoints(a.context, AgentReportPoints, true)
	for i := range AgentReportDays {
		day := cutoff.AddDate(0, 0, i).Format("2006-01-02")
		report.PromptDays = append(report.PromptDays, DayCount{Day: day, Count: a.days[day]})
	}
	for _, tool := range a.tools {
		report.Tools = append(report.Tools, tool)
	}
	sort.Slice(report.Tools, func(i, j int) bool {
		if report.Tools[i].Calls != report.Tools[j].Calls {
			return report.Tools[i].Calls > report.Tools[j].Calls
		}
		return report.Tools[i].Name < report.Tools[j].Name
	})
	if len(report.Tools) > agentReportTools {
		report.Tools = report.Tools[:agentReportTools]
	}
	for outcome, count := range a.outcomes {
		report.Errors = append(report.Errors, ErrorCount{Outcome: outcome, Count: count})
	}
	sort.Slice(report.Errors, func(i, j int) bool { return report.Errors[i].Count > report.Errors[j].Count })
}

// thinPoints keeps at most limit points in equal steps of the list. A step
// keeps its last point; for context it keeps the highest use instead, so a
// short peak stays visible.
func thinPoints(points []ReportPoint, limit int, peak bool) []ReportPoint {
	if len(points) <= limit {
		return points
	}
	out := make([]ReportPoint, 0, limit)
	for step := range limit {
		from, to := step*len(points)/limit, (step+1)*len(points)/limit
		chosen := points[to-1]
		if peak {
			for _, point := range points[from:to] {
				if point.Value > chosen.Value {
					chosen = point
				}
			}
			chosen.At = points[to-1].At
		}
		out = append(out, chosen)
	}
	return out
}
