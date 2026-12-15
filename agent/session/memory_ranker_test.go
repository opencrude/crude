package session

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/internal/providersim"
	"crude/types/setting"
)

// Exercise real session admission, two tool rounds, both account transports,
// hidden context checkpointing and resume. Neither server can inject prose.
func TestRankedMemoryReachesNextRequestAndResumes(t *testing.T) {
	t.Run("ranked", func(t *testing.T) { testRankingJourney(t, false, false) })
	t.Run("decision service unavailable", func(t *testing.T) { testRankingJourney(t, true, false) })
	t.Run("slow chat runs alongside serving agent", func(t *testing.T) { testRankingJourney(t, false, true) })
}

func testRankingJourney(t *testing.T, unavailable, chatRanker bool) {
	const keep = "Use the calibrated spindle fixture."
	const drop = "Use the retired spindle fixture."
	var chats, ranks atomic.Int32
	var sess *Session
	serving := make(chan struct{})
	scoring := make(chan struct{})
	decision := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if chatRanker {
			ranks.Add(1)
			if req.URL.Path != "/v1/chat/completions" || req.Header.Get("Authorization") != "Bearer rank-only" {
				t.Error("chat ranker used the wrong route")
			}
			var body struct{ Messages []struct{ Content string } }
			var state actionMemoryState
			if json.NewDecoder(req.Body).Decode(&body) != nil || len(body.Messages) != 2 || json.Unmarshal([]byte(body.Messages[1].Content), &state) != nil {
				t.Error("invalid chat ranking request")
				return
			}
			close(scoring)
			select {
			case <-serving:
			case <-time.After(2 * time.Second):
				t.Error("the serving agent waited for the ranker")
			}
			scores := map[string]float64{}
			for key, text := range state.Candidates {
				scores[key] = .2
				if strings.Contains(text, keep) {
					scores[key] = .99
				}
			}
			raw, _ := json.Marshal(scores)
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, raw)
			return
		}
		if req.URL.Path != "/v1/decisions" || req.Header.Get("Authorization") != "Bearer rank-only" {
			t.Errorf("incorrect decision route or credential")
		}
		var body struct {
			Model, Input string
			Questions    []struct{ Type, Name string }
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		var state actionMemoryState
		if err := json.Unmarshal([]byte(body.Input), &state); err != nil {
			t.Error(err)
			return
		}
		if body.Model != "ranker" || !strings.Contains(strings.Join(state.Actions, " "), "spindle") || strings.Contains(body.Input, "private-pass") || chats.Load() != 2 {
			t.Errorf("unexpected decision input or cadence: %+v round %d", state, chats.Load())
		}
		ranks.Add(1)
		if unavailable {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var answers []any
		for key, v := range state.Candidates {
			p := 0.7
			if strings.Contains(v, keep) {
				p = 0.98
			}
			answers = append(answers, map[string]any{"type": "predicate", "name": key, "probability": p})
		}
		if len(answers) != 2 {
			t.Errorf("wanted both candidates, got %d", len(answers))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	defer decision.Close()
	chat := providersim.New(t)
	chat.Respond(func(req providersim.Request) providersim.Turn {
		n := chats.Add(1)
		var copies int
		texts := []string{simText(req.System)}
		for _, m := range req.Messages {
			texts = append(texts, simText(m.Parts))
		}
		for _, text := range texts {
			if strings.Contains(text, keep) {
				copies++
			}
			if strings.Contains(text, drop) {
				t.Error("lower-ranked memory leaked into chat")
			}
		}
		want := 0
		last := int32(3)
		if chatRanker {
			last++
			if n == 3 {
				close(serving)
				select {
				case <-scoring:
				case <-time.After(2 * time.Second):
					t.Error("chat scoring did not start")
				}
				for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
					sess.memoryJobs.mu.Lock()
					active := sess.memoryJobs.active
					sess.memoryJobs.mu.Unlock()
					if active == 0 {
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
		}
		if n >= last && !unavailable {
			want = 1
		}
		if copies != want {
			t.Errorf("request %d has %d ranked blocks, want %d", n, copies, want)
		}
		if n < last {
			target := "ordinary.txt"
			if n == 2 {
				target = "spindle.txt"
			}
			args, _ := json.Marshal(map[string]string{"path": target})
			return providersim.CallTools(providersim.ToolCall{ID: fmt.Sprintf("call%d", n), Name: "read_file", Arguments: string(args)}).WithoutUsage()
		}
		return providersim.Text("Complete.").WithoutUsage()
	})
	cfg := modelAttributionConfig(chat.BaseURL(providersim.Chat), "coding")
	acc := cfg.Accounts["account"]
	acc.ID = "decision"
	acc.APIKey = "rank-only"
	acc.Connection.ProviderURL = decision.URL
	cfg.Accounts[acc.ID] = acc
	cfg.Memory = setting.Memory{AutoExtract: "off", Consolidation: "off", Ranker: setting.MemoryRanker{Enabled: "on", AccountID: acc.ID, Model: "ranker", ModelType: setting.ModelTypeDecision, EveryActions: 2, TopK: 1}}
	if chatRanker {
		cfg.Memory.Ranker.ModelType = setting.ModelTypeAutomatic
	}
	home, dir, root := t.TempDir(), t.TempDir(), t.TempDir()
	for _, name := range []string{"ordinary.txt", "spindle.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("password=private-pass"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	sess, err = NewWithSessionDir("rank-journey", cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.SetWorkDir(root)
	store := newTestMemoryStore(t)
	sess.SetMemoryStore(store)
	var best memory.Record
	for _, text := range []string{keep, drop} {
		rec, err := store.Remember(t.Context(), memory.Record{Title: "spindle fixture", Content: text, ScopePaths: []string{"spindle.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		if text == keep {
			best = rec
		}
	}
	sender := newMockEventSender()
	o, err := sess.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput("Investigate")) {
		t.Fatal("input not admitted")
	}
	waitTurnDone(t, sender, o.ID)
	wantChats := int32(3)
	if chatRanker {
		wantChats++
	}
	if chats.Load() != wantChats || ranks.Load() != 1 {
		t.Fatalf("wrong request counts: %d chat, %d rank", chats.Load(), ranks.Load())
	}
	seen, err := store.ExposuresForMemory(t.Context(), best.ID, 4)
	if err != nil {
		t.Fatal(err)
	}
	if unavailable {
		if len(seen) != 0 {
			t.Fatal("provider failure recorded an exposure", seen)
		}
		return
	}
	if len(seen) != 1 || seen[0].Kind != "ranked" {
		t.Fatal(seen, err)
	}
	id := sess.SessionID()
	sess.Close()
	resumed, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	for _, m := range resumed.activeContext {
		if m.Origin == provider.OriginRuntimeContext && m.Visibility == provider.VisibilityContextOnly && strings.Contains(m.ContentString(), keep) {
			return
		}
	}
	t.Fatal("resume lost ranked context")
}

func TestRankingWarningTracksFailureStreakAndRecovery(t *testing.T) {
	s := &Session{}
	for i, tc := range []struct {
		err  error
		show bool
	}{
		{context.DeadlineExceeded, false},
		{provider.ErrRankingReply, true},
		{provider.ErrRankingReply, false},
		{nil, true},
		{provider.ErrRankingReply, false},
		{context.DeadlineExceeded, true},
	} {
		if s.reportRankingResult(0, tc.err) != tc.show {
			t.Fatalf("unexpected ranking result at %d", i)
		}
	}
	s.settingsRevision++
	if s.reportRankingResult(0, nil) || s.reportRankingResult(1, context.DeadlineExceeded) {
		t.Fatal("stale ranking changed a new connection's health")
	}
}

func TestRankedMemoryAbstentionDisableAndRevisionFence(t *testing.T) {
	for _, tc := range []string{"abstain", "changed", "disabled", "budget", "duplicate", "cancelled", "reconfigured", "feedback"} {
		t.Run(tc, func(t *testing.T) {
			store := newTestMemoryStore(t)
			rec, err := store.Remember(t.Context(), memory.Record{Title: "spindle", Content: "Check runout"})
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				score := 0.95
				if tc == "abstain" {
					score = 0.5
				}
				if tc == "feedback" {
					var b struct{ Input string }
					_ = json.NewDecoder(r.Body).Decode(&b)
					if !strings.Contains(b.Input, "contradicted") || !strings.Contains(b.Input, "Inspection found wear") {
						t.Error("revision feedback absent")
					}
				}
				fmt.Fprintf(w, `{"answers":[{"type":"predicate","name":"m0","probability":%g}]}`, score)
			}))
			defer srv.Close()
			cfg := modelAttributionConfig(srv.URL, "rank")
			cfg.Memory.Ranker = setting.MemoryRanker{Enabled: "on", AccountID: "account", Model: "rank", ModelType: setting.ModelTypeDecision, EveryActions: 1}
			s := &Session{cfg: cfg, memoryStore: store}
			active := []provider.ChatMessage{provider.NewTextMessage("user", "spindle")}
			batch := []provider.ChatMessage{{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "1", Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"spindle"}`}}}}, {Role: "tool", ToolCallID: "1", Content: "spindle"}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc == "budget" {
				cfg.Memory.RecallBudgetTokens = 1
			}
			if tc == "duplicate" {
				active = append(active, provider.ChatMessage{Role: "user", Origin: provider.OriginRuntimeContext, Visibility: provider.VisibilityContextOnly, Content: provider.TextContent(recallBlock([]memory.ScoredRecord{{Record: rec}}))})
			}
			if tc == "feedback" {
				err := store.Feedback(ctx, []memory.Feedback{{ID: rec.ID, Revision: rec.Revision, Kind: memory.FeedbackContradicted, SessionID: "prior", Evidence: []memory.Evidence{{SessionID: "prior", MessageID: "user", Kind: memory.EvidenceUser, Outcome: memory.OutcomeUnmeasured, Summary: "Inspection found wear"}}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			job, err := s.rankActionMemories(ctx, "owner", ".", 1, active, batch)
			if err != nil {
				t.Fatal(err)
			}
			admit, err, ready := job.Poll()
			if !ready || err != nil {
				t.Fatalf("decision not ready: %v", err)
			}
			if tc == "abstain" || tc == "budget" || tc == "duplicate" {
				if admit != nil {
					t.Fatal("unusable candidate selected")
				}
				if tc == "duplicate" && calls.Load() != 0 {
					t.Fatal("duplicate sent to provider")
				}
				return
			}
			if admit == nil {
				t.Fatal("expected pending memory")
			}
			switch tc {
			case "changed":
				_, err = store.Update(ctx, rec.ID, memory.Record{Revision: rec.Revision, Content: "Correction"}, memory.ActorUser, "source")
			case "disabled":
				cfg.Memory.AutoRecall = "off"
			case "reconfigured":
				s.settingsRevision++
			case "cancelled":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			block, err := admit()
			if tc == "feedback" {
				if block == "" || err != nil {
					t.Fatal(block, err)
				}
				return
			}
			if block != "" {
				t.Fatal("late result delivered")
			}
			seen, e := store.ExposuresForMemory(t.Context(), rec.ID, 10)
			if e != nil || len(seen) != 0 {
				t.Fatal("false exposure", seen, e)
			}
		})
	}
}

// Memory ranking with no account or model follows Errand's effective
// connection, including its endpoint, credential and model.
func TestRankerInheritsErrandConnection(t *testing.T) {
	store := newTestMemoryStore(t)
	if _, err := store.Remember(t.Context(), memory.Record{Title: "spindle", Content: "Check runout"}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var gotModel, gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		var body struct{ Model, Input string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		gotModel = body.Model
		fmt.Fprint(w, `{"answers":[{"type":"predicate","name":"m0","probability":0.95}]}`)
	}))
	defer srv.Close()
	cfg := modelAttributionConfig(srv.URL, "main-model")
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	profile.Categories[CategoryErrand] = CategoryConfig{AccountID: "account", Model: "errand-model"}
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	cfg.Memory.Ranker = setting.MemoryRanker{Enabled: "on", ModelType: setting.ModelTypeDecision, EveryActions: 1}
	s := &Session{cfg: cfg, memoryStore: store}
	active := []provider.ChatMessage{provider.NewTextMessage("user", "spindle")}
	batch := []provider.ChatMessage{
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "1", Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"spindle"}`}}}},
		{Role: "tool", ToolCallID: "1", Content: "spindle"},
	}
	job, err := s.rankActionMemories(t.Context(), "owner", ".", 1, active, batch)
	if err != nil {
		t.Fatal(err)
	}
	admit, err, ready := job.Poll()
	if !ready || err != nil || admit == nil {
		t.Fatalf("expected pending memory: %v", err)
	}
	if block, err := admit(); err != nil || block == "" {
		t.Fatalf("missing inherited ranking block: %q, %v", block, err)
	}
	if calls.Load() != 1 || gotModel != "errand-model" || gotAuth != "Bearer test-key" || !strings.HasSuffix(gotPath, "/v1/decisions") {
		t.Fatalf("ranking did not use Errand's connection: calls=%d path=%q model=%q auth=%q", calls.Load(), gotPath, gotModel, gotAuth)
	}
}

func TestActionRankingUsesParallelOperationsNotWrapper(t *testing.T) {
	batch := []provider.ChatMessage{{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "pair", Function: provider.FunctionCall{Name: "multi_tool_use.parallel", Arguments: `{"tool_uses":[{"recipient_name":"functions.read_file","parameters":{"path":"a.go"}},{"recipient_name":"functions.read_file","parameters":{"path":"b.go"}}]}`}}}}, {Role: "tool", ToolCallID: "pair", DisplayContent: `{"results":[{"recipient_name":"read_file","result":"ok"},{"recipient_name":"read_file","result":"missing fixture","error":true,"outcome":{"state":"error"}}]}`}}
	state, paths := actionRankingState(nil, batch, ".", humanText)
	if len(paths) != 2 || len(state.Actions) != 2 || !strings.Contains(state.Actions[1], "b.go") || !strings.Contains(state.Actions[1], "missing fixture") {
		t.Fatal(state, paths)
	}
}
