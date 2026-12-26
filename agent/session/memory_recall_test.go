package session

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/internal/providersim"
)

// afterOneRead answers an agent after one tool round that takes a moment, as a
// real one does. Memories never hold back a request: they join the next one.
func afterOneRead(request providersim.Request) providersim.Turn {
	if last := request.Messages[len(request.Messages)-1]; last.Role == "tool" {
		return providersim.Text("Done.")
	}
	time.Sleep(time.Second)
	return providersim.CallTools(providersim.ToolCall{ID: "read", Name: "read_file", Arguments: `{"path":"missing"}`})
}

// recallJourney is a real session whose model chooses memories with choose and
// answers every other request with one line.
func recallJourney(t *testing.T, choose func(input string) providersim.Turn) (s *Session, store *memory.Store, turn func(string) string, choices *atomic.Int32) {
	t.Helper()
	choices = new(atomic.Int32)
	var mu sync.Mutex
	var last string
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		input := ""
		for _, m := range request.Messages {
			input += simText(m.Parts) + "\n"
		}
		if strings.Contains(simText(request.System), "which saved memories") {
			choices.Add(1)
			return choose(input)
		}
		mu.Lock()
		last = input
		mu.Unlock()
		return afterOneRead(request)
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "recall-model")
	cfg.Memory.AutoExtract, cfg.Memory.Consolidation = "off", "off"
	s, err := NewWithSessionDir("", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(t.TempDir())
	store = newTestMemoryStore(t)
	s.SetMemoryStore(store)
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	return s, store, func(text string) string {
		t.Helper()
		if !o.SubmitInput(provider.PlainInput(text)) {
			t.Fatal("the turn was rejected")
		}
		waitTurnDone(t, sender, o.ID)
		mu.Lock()
		defer mu.Unlock()
		return last
	}, choices
}

// A user speaks of "the writing colour thing" and means a record about text
// selection. No word matches, so only a reader of the list finds it. It must be in
// the first request, once, with nothing that was not chosen.
func TestRecallFindsWhatNoWordMatches(t *testing.T) {
	var asked string
	s, store, turn, choices := recallJourney(t, func(input string) providersim.Turn {
		asked = input
		_, request, _ := strings.Cut(input, "\nREQUEST\n")
		if strings.Contains(request, "colour") {
			return providersim.Text(`[1, "S0"]`)
		}
		return providersim.Text("[]")
	})
	for i, title := range []string{"Billing uses CRLF", "Text selection is a neutral gray"} {
		if _, err := store.Remember(t.Context(), memory.Record{Title: title, Content: fmt.Sprintf("Full text %d.", i)}); err != nil {
			t.Fatal(err)
		}
	}
	pinned, err := store.Remember(t.Context(), memory.Record{Title: "Pinned", Content: "Pinned text.", Pinned: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSessionSummary(t.Context(), memory.SessionSummary{SessionID: "earlier", Title: "Theme work", Summary: "The palette was half done.", Outcome: "in-progress"}); err != nil {
		t.Fatal(err)
	}
	first := turn("make tha writing colour thing like i said")
	for text, want := range map[string]int{"Full text 1.": 1, "Full text 0.": 0, "Pinned text.": 1, "The palette was half done.": 1} {
		if got := strings.Count(first, text); got != want {
			t.Errorf("%q is %d times in the first request, want %d", text, got, want)
		}
	}
	if !strings.Contains(asked, "[0] Billing uses CRLF") || strings.Contains(asked, "Full text") || !strings.Contains(asked, "ALREADY: 2") {
		t.Errorf("the choice was asked with:\n%s", asked)
	}
	second := turn("also the colour of links")
	if strings.Count(second, "Full text 1.") != 1 || strings.Count(second, "The palette was half done.") != 1 || !strings.Contains(asked, "ALREADY: 1, 2") {
		t.Errorf("a memory in the context was sent again, or offered as new:\n%s", asked)
	}
	if choices.Load() != 2 {
		t.Errorf("%d choices for two messages", choices.Load())
	}
	exposures, err := store.ExposuresForMemory(t.Context(), pinned.ID, 5)
	if err != nil || len(exposures) != 1 || exposures[0].SessionID != s.sessionID {
		t.Errorf("pinned exposures = %+v %v", exposures, err)
	}
}

// Without a model that answers, or with Recall off, the agent works on.
func TestRecallNeverStopsTheAgent(t *testing.T) {
	_, store, turn, choices := recallJourney(t, func(string) providersim.Turn { return providersim.Text("I cannot say.") })
	if turn("nothing is saved yet"); choices.Load() != 0 {
		t.Fatal("asked to choose from an empty list")
	}
	if _, err := store.Remember(t.Context(), memory.Record{Title: "A fact", Content: "Fact text."}); err != nil {
		t.Fatal(err)
	}
	if got := turn("work without it"); !strings.Contains(got, "work without it") || strings.Contains(got, "Fact text.") {
		t.Fatalf("request:\n%s", got)
	}
	// A store that cannot be read used to stop the message of the user.
	if _, err := store.DB().Exec(`ALTER TABLE memory_session_summaries RENAME TO unreadable`); err != nil {
		t.Fatal(err)
	}
	if got := turn("work with a broken store"); !strings.Contains(got, "work with a broken store") {
		t.Fatalf("request:\n%s", got)
	}
	s, store, turn, choices := recallJourney(t, func(string) providersim.Turn { return providersim.Text("[0]") })
	if _, err := store.Remember(t.Context(), memory.Record{Title: "Hidden", Content: "Must not come."}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.cfg.Memory.AutoRecall = "off"
	s.mu.Unlock()
	if got := turn("recall is off"); strings.Contains(got, "Must not come.") || choices.Load() != 0 {
		t.Fatalf("recall is off, but %d choices ran:\n%s", choices.Load(), got)
	}
}

// A compaction takes the memories out of the context. The task goes on, so they
// are chosen again; without one, a task is chosen for once.
func TestRecallRunsOncePerTaskAndAgainAfterCompaction(t *testing.T) {
	message := func(id, text string, origin provider.MessageOrigin) provider.ChatMessage {
		m := provider.NewTextMessage("user", text)
		m.InternalID, m.Origin = id, origin
		return m
	}
	active := []provider.ChatMessage{message("a", "Build the exporter.", provider.OriginHuman), {Role: "assistant", InternalID: "b", Content: provider.TextContent("ok")}}
	task, prior, id := recallTask(active, humanText)
	if task != "Build the exporter." || prior != "" || id != "a" {
		t.Fatalf("task %q prior %q id %q", task, prior, id)
	}
	active = append(active, message("c", "use CRLF", provider.OriginHumanSteering))
	if task, prior, _ = recallTask(active, humanText); task != "use CRLF" || prior != "Build the exporter." {
		t.Fatalf("a short follow-up lost its request: %q %q", task, prior)
	}
	s := &Session{}
	var keys []string
	probe := func(messages []provider.ChatMessage) { keys = append(keys, recallKey(messages, s.typedText)) }
	probe(active)
	probe(append(active, provider.ChatMessage{Role: "assistant", InternalID: "d", Content: provider.TextContent("done")}))
	probe([]provider.ChatMessage{message("checkpoint", "Checkpoint", provider.OriginRuntimeContext), active[2]})
	if keys[0] == "" || keys[0] != keys[1] || keys[0] == keys[2] {
		t.Fatalf("keys = %q", keys)
	}
}
