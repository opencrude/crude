package app

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/internal/network"
)

// liveHandoffRoutes binds the two selected serving routes and the configured
// Errand from an explicit configuration file. It skips without one.
func liveHandoffRoutes(t *testing.T) (from, to, errand *provider.Provider, errandCategory session.CategoryConfig) {
	t.Helper()
	path := os.Getenv("CRUDE_HANDOFF_CONFIG")
	fromAccount, fromModel := os.Getenv("CRUDE_HANDOFF_FROM_ACCOUNT"), os.Getenv("CRUDE_HANDOFF_FROM_MODEL")
	toAccount, toModel := os.Getenv("CRUDE_HANDOFF_TO_ACCOUNT"), os.Getenv("CRUDE_HANDOFF_TO_MODEL")
	if path == "" || fromAccount == "" || fromModel == "" || toAccount == "" || toModel == "" {
		t.Skip("set the config file and both accounts and models for a billable model handoff")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("config path must be absolute")
	}
	cfg, err := loadFileConfigFrom(path)
	if err != nil {
		t.Fatal("cannot load selected configuration")
	}
	settings := FileConfigToSession(cfg)
	old := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(old) })
	if err := network.ConfigureDefault(FileConfigToAppSettings(cfg).Network); err != nil {
		t.Fatal("cannot apply configured network policy")
	}
	route := func(account, model string) *provider.Provider {
		t.Helper()
		if cfg.Accounts[account].APIKey == "" || cfg.Accounts[account].OAuth != nil {
			t.Fatalf("account %s must be a configured API-key account", account)
		}
		p, err := settings.ConnectionProvider(account)
		if err != nil {
			t.Fatal("cannot bind selected account")
		}
		p.Model = model
		if p.ContextWindow(model) <= 0 {
			p.SetContextWindow(128_000)
		}
		return p
	}
	errandCategory = settings.CategoryConfig(session.CategoryErrand)
	errand = route(errandCategory.AccountID, errandCategory.Model)
	errand.SetThinkingEffort(errandCategory.ThinkingEffort)
	return route(fromAccount, fromModel), route(toAccount, toModel), errand, errandCategory
}

// TestLiveModelHandoff is an opt-in, billable acceptance of a model change on
// real routes. The first model reads a synthetic file; the change is installed
// at the next request boundary; the configured Errand writes the checkpoint;
// the second model must answer from that checkpoint alone. Only synthetic
// content is sent and nothing is written to the user's home.
func TestLiveModelHandoff(t *testing.T) {
	from, to, errand, errandCategory := liveHandoffRoutes(t)
	fromModel, toModel := from.Model, to.Model

	const fact = "Juniper-917"
	var reads atomic.Int32
	a := turnloop.NewAgent(from, fromModel, nil)
	a.WorkDir = t.TempDir()
	a.CompactionProvider = errand
	a.CompactionMaxOutput = errandCategory.ModelMaxOutput
	a.CompactionAgentProfile = "synthetic-live-handoff"
	a.ContextCompactionPercent = turnloop.CompactionOff
	a.FilteredTools = turnloop.FilterTools(tools.AgentTools, []string{"read_file"}, nil, "", false)
	a.ToolFn = func(_ context.Context, name string, _ map[string]any) (tools.ToolResult, error) {
		reads.Add(1)
		return tools.ToolResult{Content: "Release notes\n" + strings.Repeat("Checked row; no change.\n", 200) + "The release identifier is " + fact + ".\n"}, nil
	}
	installed := false
	a.RequestBoundary = func() bool {
		if installed || reads.Load() == 0 {
			return false
		}
		installed = true
		a.Provider, a.Model = to, toModel
		return true
	}
	var commits []turnloop.CompactionCommit
	a.CommitCompaction = func(c turnloop.CompactionCommit) error {
		commits = append(commits, c)
		return nil
	}
	usage := map[string]int{}
	var answer string
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Minute)
	defer stop()
	started := time.Now()
	final := a.Run(ctx, []provider.ChatMessage{provider.NewTextMessage("user",
		"Call read_file on notes.txt first. Then reply with only the release identifier it contains.")},
		"You are a careful assistant. Use the read_file tool when asked.", func(e turnloop.AgentEvent) {
			d, _ := e.Data.(map[string]any)
			switch e.Type {
			case "usage":
				model, _ := d["model_id"].(string)
				if model == "" {
					model, _ = d["model"].(string)
				}
				usage[model]++
			case "done":
				answer, _ = d["content"].(string)
			}
		}, nil, "", nil)
	if failure := a.RunFailure(); failure != nil {
		t.Fatalf("run failed after %s: %v", time.Since(started).Round(time.Second), failure)
	}
	if reads.Load() == 0 || !installed {
		t.Fatalf("the first model did not read the file (reads=%d), so no boundary was reached", reads.Load())
	}
	if len(commits) != 1 || commits[0].Trigger != turnloop.CompactionTriggerHandoff || commits[0].ModelID != errandCategory.Model || commits[0].Writer != "errand" {
		t.Fatalf("commits = %+v; want one Errand model-change checkpoint", commits)
	}
	// The new model may read the file again itself; it must not see the
	// old model's output.
	// Run returns the complete archive; the active context is what the new
	// model reads.
	if len(final) == 0 {
		t.Fatal("the run returned no history")
	}
	for _, m := range a.ActiveContext() {
		if m.Role == "assistant" && m.ReplaySourceModel == fromModel {
			t.Fatalf("the new model's context still holds the old model's output: %q", m.ContentString())
		}
	}
	if !strings.Contains(answer, fact) {
		t.Errorf("the new model answered %q without the fact from the old history", answer)
	}
	t.Logf("from=%s/%s to=%s/%s errand=%s wall=%s reads=%d usage=%v checkpoint=%d->%d tokens answer=%q",
		from.ProtocolID(), fromModel, to.ProtocolID(), toModel, errandCategory.Model, time.Since(started).Round(time.Millisecond), reads.Load(), usage,
		commits[0].BeforeTokens, commits[0].AfterTokens, answer)
}

// TestLiveDenseModelHandoff measures a model change of a dense history that
// another route wrote, the way a root switches models between turns: the
// destination's first run hands the whole history to Errand before it sends.
// CRUDE_HANDOFF_HISTORY_TOKENS sets the approximate history size.
func TestLiveDenseModelHandoff(t *testing.T) {
	size, _ := strconv.Atoi(os.Getenv("CRUDE_HANDOFF_HISTORY_TOKENS"))
	if size <= 0 {
		t.Skip("set CRUDE_HANDOFF_HISTORY_TOKENS for a billable dense handoff")
	}
	from, to, errand, errandCategory := liveHandoffRoutes(t)
	facts := []string{"The release identifier is Juniper-917.", "The regression test is TestKeepAmberRows.", "The next change is in orchid/ledger.go."}
	var history []provider.ChatMessage
	const roundTokens = 4_000
	rounds := max(3, size/roundTokens)
	for i := range rounds {
		note := strings.Repeat("Audited row "+strconv.Itoa(i)+"; unchanged. ", roundTokens/8)
		if i == 0 || i == rounds/2 || i == rounds-1 {
			note += facts[min(2, i*3/rounds)]
		}
		reply := provider.NewTextMessage("assistant", "Batch "+strconv.Itoa(i)+" audit:\n"+note)
		reply.ReplayScope, reply.ReplaySourceModel, reply.ReplayAccount = from.ReplayScope(), from.Model, from.AccountID
		history = append(history, provider.NewTextMessage("user", "Audit batch "+strconv.Itoa(i)+"."), reply)
	}
	history = append(history, provider.NewTextMessage("user", "Reply with the release identifier, the regression test name and the file path from the audit, one per line."))
	a := turnloop.NewAgent(to, to.Model, nil)
	a.WorkDir = t.TempDir()
	a.CompactionProvider = errand
	a.CompactionMaxOutput = errandCategory.ModelMaxOutput
	a.CompactionAgentProfile = "synthetic-live-dense-handoff"
	a.ContextCompactionPercent = turnloop.CompactionOff
	var commits []turnloop.CompactionCommit
	a.CommitCompaction = func(c turnloop.CompactionCommit) error {
		commits = append(commits, c)
		return nil
	}
	type spend struct{ requests, prompt, cached, written, output int }
	usage := map[string]*spend{}
	var answer string
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Minute)
	defer stop()
	started := time.Now()
	record := func(e turnloop.AgentEvent) {
		d, _ := e.Data.(map[string]any)
		switch e.Type {
		case "usage":
			model, _ := d["model_id"].(string)
			if model == "" {
				model, _ = d["model"].(string)
			}
			if usage[model] == nil {
				usage[model] = &spend{}
			}
			u := usage[model]
			number := func(key string) int { n, _ := d[key].(int); return n }
			u.requests++
			u.prompt += number("prompt")
			u.cached += number("prompt_cached")
			u.written += number("prompt_written")
			u.output += number("completion")
		case "done":
			answer, _ = d["content"].(string)
		}
	}
	const system = "You are a careful assistant."
	a.Run(ctx, history, system, record, nil, "", nil)
	if failure := a.RunFailure(); failure != nil {
		t.Fatalf("run failed after %s: %v", time.Since(started).Round(time.Millisecond), failure)
	}
	first := *usage[to.Model]
	firstAnswer := answer
	// The next turn on the new route continues from the same checkpoint: its
	// cost shows whether the route's cache recovered after the cold boundary.
	next := append(append([]provider.ChatMessage(nil), a.ActiveContext()...), provider.NewTextMessage("user", "Repeat only the file path."))
	a.Run(ctx, next, system, record, nil, "", nil)
	if failure := a.RunFailure(); failure != nil {
		t.Fatalf("second turn failed: %v", failure)
	}
	if !strings.Contains(answer, "orchid/ledger.go") {
		t.Errorf("the second turn lost the file path: %q", answer)
	}
	second := *usage[to.Model]
	t.Logf("new route first turn prompt=%d cached=%d; second turn prompt=%d cached=%d",
		first.prompt, first.cached, second.prompt-first.prompt, second.cached-first.cached)
	answer = firstAnswer
	if len(commits) != 1 || commits[0].Trigger != turnloop.CompactionTriggerHandoff || commits[0].Writer != "errand" {
		t.Fatalf("commits = %+v; want one Errand model-change checkpoint", commits)
	}
	for _, want := range []string{"Juniper-917", "TestKeepAmberRows", "orchid/ledger.go"} {
		if !strings.Contains(answer, want) {
			t.Errorf("the new model lost %s: %q", want, answer)
		}
	}
	for model, u := range usage {
		t.Logf("usage model=%s requests=%d prompt=%d cached=%d written=%d output=%d", model, u.requests, u.prompt, u.cached, u.written, u.output)
	}
	t.Logf("dense handoff %s -> %s via %s: wall=%s checkpoint=%d->%d tokens window=%d answer=%q",
		from.Model, to.Model, errand.Model, time.Since(started).Round(time.Millisecond), commits[0].BeforeTokens, commits[0].AfterTokens, commits[0].ContextWindow, answer)
}
