package session

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/internal/providersim"
)

// workingSession runs a task in which the agent reads notes, then a capture
// script, then more notes. judge sees every request and answers the choices of
// memories; it reports whether the memory reached the agent.
func workingSession(t *testing.T, configure func(*Config), choose func(input string) providersim.Turn) (delivered func() bool) {
	t.Helper()
	var mu sync.Mutex
	got := false
	requests := new(atomic.Int32)
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		input := ""
		for _, m := range request.Messages {
			input += simText(m.Parts) + "\n"
		}
		if strings.Contains(simText(request.System), "which saved memories") {
			return choose(input)
		}
		n := requests.Add(1)
		if strings.Contains(input, "Send Caps Lock for Esc.") {
			mu.Lock()
			got = true
			mu.Unlock()
			return providersim.Text("Done.")
		}
		switch {
		case n == 1:
			return providersim.CallTools(simToolArgs("r1", "read_file", map[string]any{"path": "notes.txt"}))
		case n == 2:
			return providersim.CallTools(simToolArgs("r2", "read_file", map[string]any{"path": "tools/capture.ps1"}))
		case n < 60:
			// The agent keeps working; a choice that its work started joins a
			// later request.
			time.Sleep(20 * time.Millisecond)
			return providersim.CallTools(simToolArgs(fmt.Sprintf("r%d", n), "read_file", map[string]any{"path": fmt.Sprintf("notes%d.txt", n)}))
		}
		return providersim.Text("Done.")
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "recall-model")
	cfg.Memory.AutoExtract, cfg.Memory.Consolidation = "off", "off"
	configure(cfg)
	s, err := NewWithSessionDir("", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(t.TempDir())
	store := newTestMemoryStore(t)
	s.SetMemoryStore(store)
	if _, err := store.Remember(t.Context(), memory.Record{Title: "Esc and Caps Lock are swapped on this PC", Content: "Send Caps Lock for Esc."}); err != nil {
		t.Fatal(err)
	}
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput("check the screen layout")) {
		t.Fatal("the turn was rejected")
	}
	waitTurnDone(t, sender, o.ID, 30*time.Second)
	return func() bool { mu.Lock(); defer mu.Unlock(); return got }
}

// The user asked for one thing; the agent's work then reaches a script that a
// saved fact is about. No word of the request leads there. The choice runs
// again every few tool rounds with what they did, and the fact reaches the
// agent during the same task. With the work check off, only the request
// chooses.
func TestRecallFollowsTheAgentsWork(t *testing.T) {
	for _, follow := range []bool{true, false} {
		var mu sync.Mutex
		var asked []string
		delivered := workingSession(t, func(cfg *Config) {
			cfg.Memory.RecallEveryRounds = 2
			if !follow {
				cfg.Memory.RecallDuringWork = "off"
			}
		}, func(input string) providersim.Turn {
			mu.Lock()
			asked = append(asked, input)
			mu.Unlock()
			if _, doing, _ := strings.Cut(input, "LATEST ACTIONS"); strings.Contains(doing, "capture.ps1") {
				return providersim.Text("[0]")
			}
			return providersim.Text("[]")
		})
		mu.Lock()
		prompts := slices.Clone(asked)
		mu.Unlock()
		if !follow {
			if delivered() || len(prompts) != 1 {
				t.Fatalf("work check off: delivered=%v after %d choices", delivered(), len(prompts))
			}
			continue
		}
		if !delivered() || len(prompts) < 2 || strings.Contains(prompts[0], "LATEST ACTIONS") {
			t.Fatalf("work check on: delivered=%v after %d choices:\n%s", delivered(), len(prompts), strings.Join(prompts, "\n=====\n"))
		}
		if !slices.ContainsFunc(prompts[1:], func(p string) bool { return strings.Contains(p, "read_file: tools/capture.ps1") }) {
			t.Fatalf("no choice saw the capture script:\n%s", strings.Join(prompts, "\n=====\n"))
		}
	}
}

// A recall model of its own, on its own account, judges each memory as a
// decision model does; the Memory Agent's model is not asked.
func TestRecallAsksTheDecisionModelOfSettings(t *testing.T) {
	var states atomic.Value
	judge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model     string `json:"model"`
			Input     any    `json:"input"`
			Questions []struct {
				Name         string `json:"name"`
				Instructions string `json:"instructions"`
			} `json:"questions"`
		}
		if !strings.HasSuffix(r.URL.Path, "/decisions") {
			http.Error(w, "only decisions", http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "judge-model" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		input, _ := json.Marshal(body.Input)
		states.Store(string(input))
		var answers []map[string]any
		for _, q := range body.Questions {
			p := 0.1
			if strings.Contains(q.Instructions, "Caps Lock") {
				p = 0.9
			}
			answers = append(answers, map[string]any{"type": "predicate", "name": q.Name, "probability": p})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	t.Cleanup(judge.Close)
	chatChoices := new(atomic.Int32)
	delivered := workingSession(t, func(cfg *Config) {
		cfg.Accounts["judge"] = provider.Account{ID: "judge", ProviderID: "openai", APIKey: "test-key",
			Connection: provider.Template{Name: "Judge", ProviderURL: judge.URL, APIStandard: "openai", AuthType: provider.AuthProtocol}}
		cfg.Memory.RecallAccountID, cfg.Memory.RecallModel, cfg.Memory.RecallModelType = "judge", "judge-model", "decision"
	}, func(string) providersim.Turn {
		chatChoices.Add(1)
		return providersim.Text("[]")
	})
	state, _ := states.Load().(string)
	if !delivered() || chatChoices.Load() != 0 || !strings.Contains(state, "check the screen layout") {
		t.Fatalf("delivered=%v, chat choices=%d, decision state=%s", delivered(), chatChoices.Load(), state)
	}
}
