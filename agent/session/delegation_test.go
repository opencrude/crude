package session

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	captypes "crude/types/capability"
)

func attachDelegationTestCollaboration(t *testing.T, sess *Session) *collaboration.Store {
	t.Helper()
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "workspace.db")+
		"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	store, err := collaboration.Attach(database, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sess.SetCollaboration(store, collaboration.NewInstanceID())
	return store
}

func TestLiveDelegationToggleAtRequestAndExecutionBoundaries(t *testing.T) {
	requests := make(chan provider.ChatRequest, 8)
	gates := []*providersim.Gate{providersim.NewGate(), providersim.NewGate(), providersim.NewGate(), providersim.NewGate()}
	server := providersim.New(t)
	server.Respond(func(wire providersim.Request) providersim.Turn {
		requests <- simDecodeRequest[provider.ChatRequest](t, wire)
		switch wire.Index {
		case 1:
			// This was advertised when the request started, but the user disabled
			// delegation while the model was generating the call.
			return simTool("spawn-stale", "agent_start", `{"description":"must not launch","category":"crafter"}`).WithGate(gates[0])
		case 2:
			return simTool("plan-check", "get_plan", "{}").WithGate(gates[1])
		case 3, 4:
			return providersim.Text("continued directly").WithGate(gates[wire.Index-1])
		default:
			t.Errorf("unexpected provider request %d", wire.Index)
			return providersim.HTTPError(providersim.InvalidRequest)
		}
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "toggle-model")
	applySessionMultiAgent(cfg, true)
	sess, err := NewWithSessionDir("toggle", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	attachDelegationTestCollaboration(t, sess)
	sess.SetYolo(true)
	sender := newMockEventSender()
	orch, err := sess.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if sess.SubAgentRunner() != nil {
		t.Fatal("enabled session/orchestrator eagerly allocated a runner")
	}
	if !orch.SubmitInput(provider.PlainInput("work")) {
		t.Fatal("turn not admitted")
	}
	nextRequest := func() provider.ChatRequest {
		t.Helper()
		timeout := time.NewTimer(5 * time.Second)
		defer timeout.Stop()
		var lastRecovery any
		for {
			select {
			case request := <-requests:
				return request
			case event := <-sender.ch:
				// Like a connected shell, drain events while the turn runs.
				// A full test channel must not block the next model call.
				if event.agentID == orch.ID {
					switch event.typ {
					case "recovery":
						lastRecovery = event.data
					case "done":
						t.Fatalf("turn ended before the next model request; last recovery: %+v", lastRecovery)
					}
				}
			case <-timeout.C:
				t.Fatalf("model request missing; last recovery: %+v", lastRecovery)
				return provider.ChatRequest{}
			}
		}
	}
	hasTool := func(request provider.ChatRequest, name string) bool {
		for _, tool := range request.Tools {
			if tool.Function.Name == name {
				return true
			}
		}
		return false
	}
	first := nextRequest()
	if !hasTool(first, "agent_start") {
		t.Fatal("enabled request missing launch tool")
	}
	setEpochDelegation(t, sess, false)
	gates[0].Release()
	second := nextRequest()
	assertEpochPrefix(t, first, second)
	assertEpochUpdate(t, second.Messages[len(first.Messages):], `type="solo"`)
	for _, name := range []string{"agent_list", "agent_wait", "agent_control", "edit_file"} {
		if !hasTool(second, name) {
			t.Errorf("disabled request removed %s", name)
		}
	}
	disabledNotice, disabledResult := false, false
	for _, message := range second.Messages {
		if message.Role == "user" && strings.Contains(message.ContentString(), "user has disabled multi-agent") {
			disabledNotice = true
		}
		if message.Role == "tool" && strings.Contains(message.ContentString(), `"status":"disabled_by_user"`) && strings.Contains(message.ContentString(), `"reason":"user_disabled_multi_agent"`) {
			disabledResult = true
		}
	}
	if !disabledNotice || !disabledResult {
		t.Fatalf("parent notice=%v distinct nonfailure result=%v", disabledNotice, disabledResult)
	}
	if sess.SubAgentRunner() != nil {
		t.Fatal("disabled stale call allocated a runner")
	}
	setEpochDelegation(t, sess, true)
	gates[1].Release()
	third := nextRequest()
	assertEpochPrefix(t, second, third)
	assertEpochUpdate(t, third.Messages[len(second.Messages):], `type="orchestrator"`)
	enabledNotice := false
	for _, message := range third.Messages {
		if message.Role == "user" && strings.Contains(message.ContentString(), "user has enabled multi-agent") {
			enabledNotice = true
		}
	}
	if !enabledNotice {
		t.Fatal("parent did not receive re-enable notice")
	}
	gates[2].Release()
	waitTurnDone(t, sender, orch.ID)
	waitAssistantCount(t, sess, 1)
	if !orch.SubmitInput(provider.PlainInput("Continue.")) {
		t.Fatal("follow-up not admitted")
	}
	fourth := nextRequest()
	assertEpochPrefix(t, third, fourth)
	assertEpochUpdate(t, fourth.Messages[len(third.Messages):])
	gates[3].Release()
	waitTurnDone(t, sender, orch.ID)
	// A settings-origin refusal is not a failed child and persists as runtime
	// context rather than being attributed to human chat.
	for _, message := range sess.MessagesWithMeta() {
		if strings.Contains(message.Msg.ContentString(), "user has disabled multi-agent") && message.Msg.Role == "user" {
			if message.Msg.EffectiveOrigin() != provider.OriginRuntimeContext || message.Msg.EffectiveVisibility() != provider.VisibilityContextOnly {
				t.Fatal("settings notice impersonates human input")
			}
		}
	}
}

func TestConcurrentLazyRunnerAndDisableKeepsChildControl(t *testing.T) {
	cfg := testConfig()
	sess, err := NewWithSessionDir("lazy", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	store := attachDelegationTestCollaboration(t, sess)
	sender := &liveSubAgentSender{}
	orch, err := sess.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if sess.SubAgentRunner() != nil {
		t.Fatal("runner was created without a launch")
	}
	var wg sync.WaitGroup
	runners := make(chan *SubAgentRunner, 16)
	for range 16 {
		wg.Go(func() {
			if !sess.initSubAgentRunner() {
				t.Error("lazy initialization failed")
				return
			}
			runners <- sess.SubAgentRunner()
		})
	}
	wg.Wait()
	close(runners)
	runner := sess.SubAgentRunner()
	for got := range runners {
		if got != runner {
			t.Fatal("concurrent launches allocated different runners")
		}
	}
	if runner.orchestratorID != orch.ID || runner.sender != sender {
		t.Fatal("lazy runner was published without parent routing")
	}
	childCtx, childCancel := context.WithCancel(context.Background())
	defer childCancel()
	handle := &turnloop.SubAgentHandle{Spec: turnloop.SubAgentSpec{ID: "active-child", Name: "active-child", Category: turnloop.CatResearcher, ParentTurn: 1}, Agent: &turnloop.Agent{Ctx: childCtx}, Cancel: childCancel}
	if err := runner.Manager().Register(handle); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RegisterAgent(t.Context(), collaboration.AgentRegistration{
		ID: string(handle.Spec.ID), Name: handle.Spec.Name, SessionID: string(handle.Spec.ID),
		ParentID: orch.ID, Category: handle.Spec.Category, OwnerInstance: sess.collaborationInstance,
	}); err != nil {
		t.Fatal(err)
	}
	settings := sess.SettingsSnapshot()
	off := false
	settings.SessionMultiAgent = &off
	if err := sess.HandleSettingsSave(settings); err != nil {
		t.Fatal(err)
	}
	if childCtx.Err() != nil || sess.SubAgentRunner() != runner {
		t.Fatal("disable destroyed a running child or its control path")
	}
	live := sess.newAgent(sess.provider, true, nil)
	live.AgentID = turnloop.AgentID(orch.ID)
	run, err := store.StartRun(t.Context(), collaboration.StartRunRequest{AgentID: orch.ID, RuntimeEpoch: orch.RuntimeEpoch, Origin: collaboration.OriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	live.RunID = run.ID
	sess.bindAgentRuntime(t.Context(), live, captypes.RuntimeActor{
		ID: orch.ID, SessionID: sess.SessionID(),
	}, sess.AgentName())
	toolFn := live.ToolFn // stale enabled closure must consult live policy
	result, err := toolFn(t.Context(), "agent_start", map[string]any{"description": "not allowed"})
	if err != nil || turnloop.IsToolError(result.Content) || !strings.Contains(result.Content, "disabled_by_user") {
		t.Fatalf("disabled launch misreported as failure: %+v %v", result, err)
	}
	result, err = toolFn(t.Context(), "agent_list", nil)
	if err != nil || !strings.Contains(result.Content, "active-child") {
		t.Fatal("disable hid active children")
	}
	sess.CloseOrchestrator(orch.ID)
	if childCtx.Err() != context.Canceled {
		t.Fatal("closing disabled parent did not cancel its child")
	}
	runner.Manager().MarkFinished(handle.Spec.ID, turnloop.SubAgentResult{AgentID: handle.Spec.ID, Status: turnloop.SubAgentCancelled})
}

// An agent program gets Crude's tools over MCP, which has no text grammars. On
// a GPT model it must get the common file tools, not a patch grammar.
func TestAgentProgramGetsTheCommonFileTools(t *testing.T) {
	names := func(p *provider.Provider) []string {
		var out []string
		for _, def := range configuredOrchestratorTools(&Config{}, true, p.ToolModel("gpt-6-luna")) {
			out = append(out, def.Function.Name)
		}
		return out
	}
	native := names(&provider.Provider{StandardName: "openai-responses"})
	if !slices.Contains(native, "apply_patch") {
		t.Fatalf("a GPT model has no apply_patch: %v", native)
	}
	for _, standard := range []string{provider.AgentProtocolID, provider.DrivenProtocolID} {
		got := names(&provider.Provider{StandardName: standard})
		if slices.Contains(got, "apply_patch") || !slices.Contains(got, "write_file") || !slices.Contains(got, "edit_file") {
			t.Fatalf("%s tools %v", standard, got)
		}
	}
}
