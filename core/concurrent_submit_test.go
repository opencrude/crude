package core

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/internal/providersim"
	"crude/types/setting"
	"crude/workspace"
)

var concurrentPromptToken = regexp.MustCompile(`concurrent-agent-(\d+)`)

// concurrentPromptWait bounds admission and arrival. A normal run lands
// every prompt in about 1.5 seconds. The race detector on a two-core runner
// makes the same work up to 20 times slower, and a lost prompt never
// arrives at all, so a generous bound still finds a loss.
const concurrentPromptWait = 75 * time.Second

// Many agents in one workspace each get a prompt at the same moment. Every
// Enter must be accepted and reach the model. The workspace actor refused
// work past 16 jobs, so prompts sent together failed with "busy", and the
// agents that were accepted waited behind each other's database work.
func TestManyAgentsAcceptEveryPromptAtOnce(t *testing.T) {
	const agents = 100
	home := t.TempDir()
	setCoreTestHome(t, home)
	server := providersim.New(t)
	var mu sync.Mutex
	arrived := make(map[int]time.Time)
	allArrived := make(chan struct{})
	hold := providersim.NewGate()
	defer hold.Release()
	server.Respond(func(req providersim.Request) providersim.Turn {
		for _, m := range req.Messages {
			if match := concurrentPromptToken.FindStringSubmatch(simMessageText(m)); match != nil {
				i, _ := strconv.Atoi(match[1])
				mu.Lock()
				if i >= 0 && i < agents && arrived[i].IsZero() {
					arrived[i] = time.Now()
					if len(arrived) == agents {
						close(allArrived)
					}
				}
				mu.Unlock()
			}
		}
		return providersim.Text("ok").WithGate(hold)
	})
	runtime, err := New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "routing-model", "tester", setting.Settings{}, coreTestLogger{})
		ws.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		config := session.DefaultAgentsConfig()
		profile := config.Profiles["default"]
		off := false
		profile.MultiAgent = &off
		profile.Categories[session.CategoryDefault] = session.CategoryConfig{AccountID: "test", Model: "routing-model"}
		config.Profiles["default"] = profile
		ws.SetBackendConfig(&session.Config{Agents: config, Accounts: map[string]provider.Account{"test": {
			ID: "test", ProviderID: "openai", APIKey: "test", Connection: provider.Template{Name: "Test", ProviderURL: server.BaseURL(providersim.Chat), APIStandard: "openai", AuthType: provider.AuthProtocol},
		}}}, home)
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	client := controlWireClient(t, runtime, "concurrent-client")
	var attached coreprotocol.AttachResult
	if err := client.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attached); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, agents)
	for i := range agents {
		var created workspace.NewSessionResult
		if err := client.Call(t.Context(), attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil {
			t.Fatal(err)
		}
		ids[i] = created.OrchID
	}
	faults := make([]string, agents)
	var wg sync.WaitGroup
	start := time.Now()
	for i := range agents {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(t.Context(), concurrentPromptWait)
			defer cancel()
			var result coreprotocol.InputResult
			request := &coreprotocol.InputRequest{AgentID: ids[i], Text: fmt.Sprintf("Say ok. concurrent-agent-%d", i), DraftRevision: 1}
			if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.SubmitInput, request, &result); err != nil {
				faults[i] = err.Error()
			} else if result.Status != session.InputAdmissionAccepted {
				faults[i] = fmt.Sprintf("%s: %s", result.Status, result.Error)
			}
		})
	}
	wg.Wait()
	for i, fault := range faults {
		if fault != "" {
			t.Errorf("prompt %d was refused: %s", i, fault)
		}
	}
	if t.Failed() {
		return
	}
	select {
	case <-allArrived:
	case <-time.After(concurrentPromptWait):
		mu.Lock()
		reached := len(arrived)
		mu.Unlock()
		t.Fatalf("%d of %d accepted prompts reached the model", reached, agents)
	}
	mu.Lock()
	latencies := make([]time.Duration, 0, len(arrived))
	for _, at := range arrived {
		latencies = append(latencies, at.Sub(start))
	}
	mu.Unlock()
	slices.Sort(latencies)
	t.Logf("arrival at model: p50 %s, p95 %s, last %s", latencies[49], latencies[94], latencies[99])
}
