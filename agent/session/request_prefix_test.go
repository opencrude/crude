package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/internal/providersim"
	"crude/types/recovery"
	"crude/types/setting"
)

func TestRequestPrefixSurvivesReopenOnEveryWire(t *testing.T) {
	for _, protocol := range provider.ModelAPIProtocols() {
		modes := []string{"tool-round", "tool-free", "settings-and-guidance", "workspace-errand", "native-tools", "tool-restriction"}
		if protocol.Info().ID == "openai-responses" {
			modes = append(modes, "storage-off")
		}
		for _, mode := range modes {
			t.Run(protocol.Info().ID+"/"+mode, func(t *testing.T) {
				testRequestPrefixReopen(t, protocol.Info().ID, mode)
			})
		}
	}
}

func TestChildRequestPrefixSurvivesParkedReopen(t *testing.T) {
	for _, protocol := range provider.ModelAPIProtocols() {
		for _, category := range []string{CategoryResearcher, CategoryCrafter, CategoryErrand} {
			t.Run(protocol.Info().ID+"/"+category, func(t *testing.T) {
				testChildPrefixReopen(t, protocol.Info().ID, category)
			})
		}
	}
}

func testChildPrefixReopen(t *testing.T, standard, category string) {
	model := "restart-child-prefix"
	if category == CategoryCrafter {
		model = "gpt-restart-child-prefix"
	}
	wire := sessionSimWire(standard)
	sim := providersim.New(t, providersim.WithCacheProfile(wire, model, providersim.CacheProfile{Minimum: 1024, Granularity: 1}))
	root, home, dir := t.TempDir(), t.TempDir(), t.TempDir()
	guidance := filepath.Join(root, "AGENTS.md")
	if err := os.WriteFile(guidance, []byte("Rules for the original child run."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "work.txt"), []byte("Retained child tool output."), 0600); err != nil {
		t.Fatal(err)
	}
	sim.Respond(func(r providersim.Request) providersim.Turn {
		if r.Index == 1 {
			return simTool("call_child_read", "read_file", `{"path":"work.txt"}`)
		}
		return providersim.HTTPError(providersim.Auth)
	})
	cfg := modelAttributionConfig(spacedProviderEndpoint(t, sim.BaseURL(wire)), model)
	account := cfg.Accounts["account"]
	account.Connection.APIStandard = standard
	cfg.Accounts["account"] = account
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	profile.Categories[category] = CategoryConfig{AccountID: "account", Model: model,
		ModelContextWindow: 200_000, ModelMaxOutput: 2048, ContextCompactionPercent: new(0)}
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	s, err := NewWithSessionDir("restart-child-parent", cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetWorkDir(root)
	store := attachDelegationTestCollaboration(t, s)
	runner := NewSubAgentRunner(s, 1)
	s.subAgentSup = runner
	runner.SetParentToolFn(s.newToolFn())
	task, err := runner.StartAgent(t.Context(), map[string]any{
		"category": category, "description": "Keep the exact child assignment.\n" + strings.Repeat("Retained evidence.\n", 600), "isolation": "shared",
	})
	if err != nil {
		t.Fatal(err)
	}
	var child struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.Unmarshal([]byte(task.Content), &child); err != nil || child.AgentID == "" {
		t.Fatalf("no child identity: %v", err)
	}
	join := func(r *SubAgentRunner) {
		t.Helper()
		done := make(chan struct{})
		go func() { r.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("child did not park")
		}
	}
	join(runner)
	before := sim.Requests()
	s.recoveryMu.Lock()
	checkpoint := s.pendingRecoveries[child.AgentID]
	s.recoveryMu.Unlock()
	if len(before) != 2 {
		t.Fatalf("child made %d requests before parking, want 2: %+v", len(before), checkpoint.Status)
	}
	if !strings.Contains(string(before[1].Raw), "Retained child tool output.") {
		for _, message := range checkpoint.ActiveContext {
			if message.Role == "tool" {
				t.Logf("tool result: %s", message.ContentString())
			}
		}
		t.Fatalf("child did not accept the tool result before the provider rejection: %v", checkpoint.Status)
	}
	path := s.dbPath
	s.Close()
	reopened, err := ResumeSessionWithDir(path, cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.SetWorkDir(root)
	reopened.SetCollaboration(store, "")
	runner = NewSubAgentRunner(reopened, 1)
	reopened.subAgentSup = runner
	reopened.recoveryMu.Lock()
	status := reopened.pendingRecoveries[child.AgentID].Status
	reopened.recoveryMu.Unlock()
	if status.State != recovery.NeedsAttention || len(sim.Requests()) != len(before) {
		t.Fatal("reopen did not retain the exact child incident passively")
	}
	if err := os.WriteFile(guidance, []byte("Rules changed before retrying the child."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reopened.RetryRecoveryFor(child.AgentID, status.ID, status.Generation); err != nil {
		t.Fatal(err)
	}
	join(runner)
	requests := sim.Requests()
	if len(requests) != 3 {
		t.Fatalf("retry ran %d extra calls", len(requests)-2)
	}
	next := requests[2]
	if next.Prefix.SharedTokens != before[1].Prefix.InputTokens ||
		!strings.Contains(string(next.Raw), "Rules changed before retrying the child.") ||
		!reflect.DeepEqual(before[1].Tools, next.Tools) {
		t.Fatalf("parked child did not keep its exact prior request: before=%+v after=%+v", before[1].Prefix, next.Prefix)
	}
	if wire == providersim.Responses && next.PreviousResponseID != before[1].PreviousResponseID {
		t.Fatal("child retry lost its last accepted Responses anchor")
	}
	if wire == providersim.Codex {
		assertCodexRoutingIdentity(t, before[0], before[1], next)
	}
}

func testRequestPrefixReopen(t *testing.T, standard, mode string) {
	model := "restart-prefix-fixture"
	if mode == "native-tools" {
		model = "gpt-restart-prefix-fixture"
	}
	wire := sessionSimWire(standard)
	sim := providersim.New(t, providersim.WithCacheProfile(wire, model, providersim.CacheProfile{Minimum: 1024, Granularity: 1}))
	root, home, dir := t.TempDir(), t.TempDir(), t.TempDir()
	scope := filepath.Join(root, "nested")
	if err := os.Mkdir(scope, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(scope, "work.txt")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(file, "actual tool output <&>.")
	guidance := filepath.Join(scope, "AGENTS.md")
	write(guidance, "nested guidance at the first request")
	var calls atomic.Int32
	sim.Respond(func(r providersim.Request) providersim.Turn {
		n := calls.Add(1)
		if n == 1 && mode == "tool-round" {
			return simTool("call_restart_prefix", "read_file", `{"path":"nested/work.txt"}`)
		}
		turn := providersim.Text(fmt.Sprintf("Answer %d <&> 🐈.", n))
		switch wire {
		case providersim.Responses, providersim.Codex:
			return turn.WithReasoning("reasoning <&>", "", "fixture-sealed-data")
		case providersim.Messages:
			return turn.WithReasoning("reasoning <&>", "fixture-signature", "")
		case providersim.Gemini:
			return turn.WithReasoning("reasoning <&>", "c2lnLXRleHQ=", "")
		case providersim.Interactions:
			return turn.WithReasoning("", "c2lnLXRob3VnaHQ=", "")
		default:
			return turn
		}
	})
	cfg := modelAttributionConfig(spacedProviderEndpoint(t, sim.BaseURL(wire)), model)
	account := cfg.Accounts["account"]
	account.Connection.APIStandard = standard
	if mode == "storage-off" {
		account.Connection.Protocol = &provider.ProtocolSettings{Store: new(false)}
	}
	cfg.Accounts["account"] = account
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	main := profile.Categories[CategoryDefault]
	main.ModelContextWindow, main.ModelMaxOutput = 200_000, 2048
	main.ContextCompactionPercent = new(0)
	profile.Categories[CategoryDefault] = main
	if mode == "workspace-errand" {
		profile.Categories[CategoryErrand] = main
	}
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	s, err := NewWithSessionDir("restart-prefix", cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetWorkDir(root)
	store := attachDelegationTestCollaboration(t, s)
	if mode == "workspace-errand" {
		settings := s.SettingsSnapshot()
		settings.SessionMainAgent = CategoryErrand
		if err := s.HandleSettingsSave(settings); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(s *Session, text string, paths ...string) {
		t.Helper()
		sender := newMockEventSender()
		orch, err := s.NewOrchestrator(sender)
		if err != nil {
			t.Fatal(err)
		}
		runPrefixTurn(t, orch, sender, text, paths...)
	}
	sender := newMockEventSender()
	orch, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	runPrefixTurn(t, orch, sender, "Retain this dense prefix.\n"+strings.Repeat("Retained evidence.\n", 1400), file)
	if mode == "settings-and-guidance" {
		setEpochDelegation(t, s, true)
		if err := s.SetPlanMode(true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SaveSettingsSnapshot(setting.Settings{SessionEdits: []setting.Edit{
			{Path: []string{"memory_enabled"}, After: []byte("false")},
		}}); err != nil {
			t.Fatal(err)
		}
		write(guidance, "nested guidance already updated before reopen")
		runPrefixTurn(t, orch, sender, "Apply the new settings.")
	}
	before := sim.Requests()
	last := before[len(before)-1]
	path := s.dbPath
	s.Close()
	reopened, err := ResumeSessionWithDir(path, cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.SetWorkDir(root)
	reopened.SetCollaboration(store, "")
	if count := len(sim.Requests()); count != len(before) {
		t.Fatalf("passive reopen made an extra provider request: %d → %d", len(before), count)
	}
	if !reopened.UsesIndexedArchive() {
		t.Fatal("the wire-prefix test did not exercise the indexed root reopen")
	}
	if mode == "settings-and-guidance" {
		write(guidance, "nested guidance changed while the core was down")
	}
	proveSessionChain(reopened)
	if mode == "tool-restriction" {
		settings := reopened.SettingsSnapshot()
		settings.SessionOverrides = map[string]setting.Category{CategoryDefault: {DeniedTools: []string{"read_file"}}}
		if err := reopened.HandleSettingsSave(settings); err != nil {
			t.Fatal(err)
		}
	}
	ask(reopened, "Continue after reopening.")
	requests := sim.Requests()
	if len(requests) != len(before)+1 {
		t.Fatalf("resume made %d requests, want one", len(requests)-len(before))
	}
	next := requests[len(before)]
	wantTools := last.Tools
	if mode == "tool-restriction" {
		wantTools = slices.DeleteFunc(slices.Clone(last.Tools), func(tool providersim.Tool) bool { return tool.Name == "read_file" })
		if len(wantTools) == len(last.Tools) {
			t.Fatal("the restriction fixture did not previously offer read_file")
		}
	}
	if !reflect.DeepEqual(wantTools, next.Tools) {
		t.Fatal("restart changed the offered tools")
	}
	if mode != "tool-restriction" {
		if next.Prefix.SharedTokens != last.Prefix.InputTokens {
			t.Fatalf("prior input is not the complete resumed prefix: previous=%+v next=%+v", last.Prefix, next.Prefix)
		}
		if next.Prefix.CachedTokens != last.Prefix.InputTokens {
			t.Fatalf("fixture could not read the known warm prefix: previous=%+v next=%+v", last.Prefix, next.Prefix)
		}
	} else if !strings.Contains(fmt.Sprint(next.Effective.Messages), "Retain this dense prefix.") {
		t.Fatal("the real tool restriction discarded accepted conversation history")
	}
	if wire == providersim.Responses && mode != "storage-off" && next.PreviousResponseID != simStoredResponseID(last) {
		t.Fatal("resumed Responses upload lost the accepted response ID")
	}
	if wire == providersim.Codex {
		assertCodexRoutingIdentity(t, requests...)
	}
	if mode == "storage-off" && (next.PreviousResponseID != "" || next.Store == nil || *next.Store) {
		t.Fatal("stateless continuation changed the connection's storage choice")
	}
	if mode == "settings-and-guidance" {
		raw := string(next.Raw)
		if !strings.Contains(raw, "nested guidance changed while the core was down") ||
			strings.Contains(raw, "Use the current system prompt instead of earlier settings updates") {
			t.Fatal("resumed request did not append the current guidance while keeping the accepted settings")
		}
	}
}

func assertCodexRoutingIdentity(t *testing.T, requests ...providersim.Request) {
	t.Helper()
	id := requests[0].Header.Get("session-id")
	for _, request := range requests {
		if id == "" || request.Header.Get("session-id") != id || request.Header.Get("thread-id") != id ||
			simRawRequest(request)["prompt_cache_key"] != id {
			t.Fatalf("Codex routing changed or was absent at request %d: want=%q session=%q thread=%q body key=%v", request.Index, id,
				request.Header.Get("session-id"), request.Header.Get("thread-id"), simRawRequest(request)["prompt_cache_key"])
		}
	}
}

func runPrefixTurn(t *testing.T, orch *Orchestrator, sender *mockEventSender, text string, paths ...string) {
	t.Helper()
	input := provider.PlainInput(text)
	input.ActivePaths = paths
	if !orch.SubmitInput(input) {
		t.Fatal("input refused")
	}
	// This fixture verifies HTTP and SQLite results, not latency. Race builds
	// instrument the dense context's SQLite transactions and the event proxy.
	waitTransitionTurn(t, sender, orch, 20*time.Second)
}

// Format actual provider events like a gateway that uses noncompact JSON.
// In particular this tests streaming decoders, not handcrafted session rows.
func spacedProviderEndpoint(t *testing.T, endpoint string) string {
	t.Helper()
	target, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	path := target.Path
	target.Path, target.RawPath = "", ""
	server := httptest.NewServer(providersim.Relay(t, &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) },
		ModifyResponse: func(r *http.Response) error {
			body, err := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err != nil {
				return err
			}
			var rewritten bytes.Buffer
			for line := range bytes.SplitSeq(body, []byte("\n")) {
				data, event := bytes.CutPrefix(line, []byte("data: "))
				if event || bytes.HasPrefix(line, []byte("{")) {
					var formatted bytes.Buffer
					if json.Indent(&formatted, data, "", " ") == nil {
						line = bytes.ReplaceAll(formatted.Bytes(), []byte("\n"), []byte(" "))
						if event {
							line = append([]byte("data: "), line...)
						}
					}
				}
				rewritten.Write(line)
				rewritten.WriteByte('\n')
			}
			r.Body = io.NopCloser(bytes.NewReader(rewritten.Bytes()))
			r.ContentLength = int64(rewritten.Len())
			r.Header.Del("Content-Length")
			return nil
		},
	}))
	t.Cleanup(server.Close)
	return server.URL + path
}
