package session

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/internal/providersim"
)

// A store too large for one request is read in parts, and the likely memories
// are then judged with their text. The oldest memory, which the list used to
// leave out above 96 KiB, still reaches the agent.
func TestRecallReadsALargeStoreInParts(t *testing.T) {
	var mu sync.Mutex
	var parts, finals []string
	var last string
	needle := regexp.MustCompile(`\[(\d+)\] (?:saved [0-9-]+ \| )?Deploy from the release branch`)
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		input := ""
		for _, m := range request.Messages {
			input += simText(m.Parts) + "\n"
		}
		system := simText(request.System)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(system, "first pass over one part"):
			parts = append(parts, input)
		case strings.Contains(system, "final choice of saved memories"):
			finals = append(finals, input)
		default:
			last = input
			mu.Unlock()
			defer mu.Lock()
			return afterOneRead(request)
		}
		if found := needle.FindStringSubmatch(input); found != nil {
			return providersim.Text("[" + found[1] + "]")
		}
		return providersim.Text("[]")
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "recall-model")
	cfg.Memory.AutoExtract, cfg.Memory.Consolidation = "off", "off"
	s, err := NewWithSessionDir("", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(t.TempDir())
	store := newTestMemoryStore(t)
	s.SetMemoryStore(store)
	if _, err := store.Remember(t.Context(), memory.Record{Title: "Deploy from the release branch", Content: "Never deploy from main."}); err != nil {
		t.Fatal(err)
	}
	for i := range 1100 {
		if _, err := store.Remember(t.Context(), memory.Record{Title: fmt.Sprintf("Fact %d about %s", i, strings.Repeat("parts ", 16)), Content: "Unrelated."}); err != nil {
			t.Fatal(err)
		}
	}
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput("ship the fix")) {
		t.Fatal("the turn was rejected")
	}
	waitTurnDone(t, sender, o.ID)
	mu.Lock()
	defer mu.Unlock()
	if len(parts) < 2 || len(finals) != 1 || !strings.Contains(finals[0], "Never deploy from main.") || !strings.Contains(last, "Never deploy from main.") {
		t.Fatalf("%d parts, %d final choices; the agent got the memory: %v", len(parts), len(finals), strings.Contains(last, "Never deploy from main."))
	}
}

// A later rule replaces an earlier one that was saved long before, in another
// part of the list: later passes compare what is new with every part.
func TestCleanupReplacesAcrossParts(t *testing.T) {
	store := newTestMemoryStore(t)
	remember := func(title string) memory.Record {
		r, err := store.Remember(t.Context(), memory.Record{Title: title, Content: title + "."})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	old := remember("Release notes go in the wiki")
	for i := range 1100 {
		remember(fmt.Sprintf("Fact %d about %s", i, strings.Repeat("parts ", 16)))
	}
	time.Sleep(20 * time.Millisecond) // past the clock's last tick
	since := time.Now().UnixNano()
	fresh := remember("Release notes go in docs/releases, not the wiki")
	line := func(input, title string) string {
		m := regexp.MustCompile(`\[(\d+)\] ` + regexp.QuoteMeta(title)).FindStringSubmatch(input)
		if m == nil {
			return ""
		}
		return m[1]
	}
	parts := 0
	retired, found, err := cleanMemoryStore(t.Context(), store, func(_ context.Context, system, user string) (string, error) {
		switch system {
		case prompt.MemoryReplacedSystem():
			parts++
			before, after, _ := strings.Cut(user, "\nNEW MEMORIES\n")
			if n := line(before, old.Title); n != "" {
				return fmt.Sprintf("[[%s, %s]]", line(after, fresh.Title), n), nil
			}
			return "[]", nil
		case prompt.MemoryRetireSystem():
			keep, retire := -1, -1
			for row := range strings.Lines(user) {
				var r struct {
					N     int    `json:"n"`
					Title string `json:"title"`
				}
				if json.Unmarshal([]byte(row), &r) == nil && r.Title != "" {
					if r.Title == fresh.Title {
						keep = r.N
					} else {
						retire = r.N
					}
				}
			}
			return fmt.Sprintf(`[{"keep":%d,"retire":[%d],"why":"later"}]`, keep, retire), nil
		default:
			t.Errorf("unexpected request: %s", system)
			return "[]", nil
		}
	}, "cleanup", since)
	if err != nil || retired != 1 || found != 1 || parts < 2 {
		t.Fatalf("retired %d of %d groups after %d parts: %v", retired, found, parts, err)
	}
	if r, err := store.Get(t.Context(), old.ID); err != nil || r.SupersededBy != fresh.ID {
		t.Fatalf("the old rule stays: %+v %v", r, err)
	}
}

// A rule that the user just replaced is retired at once, not at the next
// periodic pass, so that the old and the new one are never given together.
func TestLearningRetiresTheReplacedRuleAtOnce(t *testing.T) {
	store := newTestMemoryStore(t)
	remember := func(title string) memory.Record {
		r, err := store.Remember(t.Context(), memory.Record{Title: title, Content: title + "."})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	old := remember("Command flags are documented in the README")
	time.Sleep(20 * time.Millisecond) // past the clock's last tick
	since := time.Now().UnixNano()
	fresh := remember("Command flags are documented in docs/flags, not the README")
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		system := simText(request.System)
		if strings.Contains(system, "compare new saved memories") {
			return providersim.Text("[[1, 0]]")
		}
		// The group lists the new record first.
		return providersim.Text(`[{"keep":0,"retire":[1],"why":"later"}]`)
	})
	s := &Session{sessionID: "learn", memoryStore: store, cfg: modelAttributionConfig(server.BaseURL(providersim.Chat), "curator")}
	s.retireReplaced(t.Context(), store, since)
	if r, err := store.Get(t.Context(), old.ID); err != nil || r.SupersededBy != fresh.ID {
		t.Fatalf("the old rule stays: %+v %v", r, err)
	}
}
