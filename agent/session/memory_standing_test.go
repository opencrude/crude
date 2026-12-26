package session

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/memory"
	"crude/agent/provider"
	"crude/internal/providersim"
)

// A user stated "fix what you find" sixteen times. Agents got it only when the
// words of a task matched it by chance, so he had to say it in every session.
func TestStandingMemoriesReachUnrelatedTasksAndSurviveCompaction(t *testing.T) {
	memories := newTestMemoryStore(t)
	remember := func(kind, title, content string) memory.Record {
		t.Helper()
		record, err := memories.Remember(t.Context(), memory.Record{Kind: kind, Title: title, Content: content, Source: memory.SourceTool, Importance: 50})
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	habit := remember(memory.KindPreference, "Fix issues found along the way", "Fix every bug and failing test you meet, also when it was there before.")
	topical := remember(memory.KindPreference, "Settings use one separator", "The Settings pages have one Advanced separator.")
	remember(memory.KindFact, "The lab has two screens", "The lab computer has two screens.")

	var choices, asked atomic.Int32
	const rule = "When you meet another failing test, fix it too."
	answer := func(ids ...string) string {
		var choice []map[string]string
		for _, id := range ids {
			choice = append(choice, map[string]string{"id": id, "rule": rule})
		}
		raw, _ := json.Marshal(choice)
		return string(raw)
	}
	chosen := answer("mem-invented", habit.ID, habit.ID)
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if strings.Contains(simText(request.System), "EVERY task") {
			choices.Add(1)
			input := ""
			for _, m := range request.Messages {
				input += simText(m.Parts)
			}
			asked.Store(int32(strings.Count(input, `"id":`)))
			return providersim.Text("```json\n" + chosen + "\n```")
		}
		return providersim.Text("Done.")
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "standing-model")
	cfg.Memory.AutoExtract, cfg.Memory.Consolidation = "off", "off"
	s, err := NewWithSessionDir("", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(t.TempDir())
	s.SetMemoryStore(memories)

	s.chooseStandingMemories(t.Context(), memories)
	if choices.Load() != 1 || asked.Load() != 2 {
		t.Fatalf("%d choices, the last of %d records; want one of both preferences", choices.Load(), asked.Load())
	}
	s.chooseStandingMemories(t.Context(), memories)
	if choices.Load() != 1 {
		t.Fatal("asked the curator again although nothing changed")
	}

	task := provider.NewTextMessage("user", "Rename the parser package.")
	task.InternalID, task.Origin = "task", provider.OriginHuman
	notices := s.standingMemoryNotices(t.Context())
	first := notices([]provider.ChatMessage{task})
	if len(first) != 1 || strings.Count(first[0].ContentString(), rule) != 1 || !strings.Contains(first[0].ContentString(), habit.ID) || strings.Contains(first[0].ContentString(), topical.ID) {
		t.Fatalf("the task started without the habit: %+v", first)
	}
	active := append([]provider.ChatMessage{task}, first...)
	reply := provider.ChatMessage{Role: "assistant", InternalID: "reply", Content: provider.TextContent("Working.")}
	if again := notices(active); len(again) != 0 {
		t.Fatal("sent it twice in one run")
	}
	active = append(active, reply)
	if again := s.standingMemoryNotices(t.Context())(active); len(again) != 0 {
		t.Fatal("sent it again in the next run of the same context")
	}
	// The user says it again: a new revision of the same words.
	if _, err := memories.Update(t.Context(), habit.ID, memory.Record{Kind: habit.Kind, Title: habit.Title, Content: habit.Content, Revision: habit.Revision, Source: memory.SourceTool, Importance: 60}, memory.ActorTool, "other"); err != nil {
		t.Fatal(err)
	}
	if again := s.standingMemoryNotices(t.Context())(active); len(again) != 0 {
		t.Fatal("a repeated statement sent the same words again")
	}
	checkpoint := provider.NewTextMessage("user", "Checkpoint of the work.")
	checkpoint.InternalID, checkpoint.Origin = "checkpoint", provider.OriginRuntimeContext
	if after := notices([]provider.ChatMessage{checkpoint, reply}); len(after) != 1 || !strings.Contains(after[0].ContentString(), habit.ID) {
		t.Fatal("a compaction in the middle of a run lost the habit")
	}

	// A later review sees every saved preference again, also one that an
	// earlier review left out.
	short := remember(memory.KindPreference, "Short answers", "Keep every answer short.")
	chosen = answer(short.ID, habit.ID)
	s.chooseStandingMemories(t.Context(), memories)
	if choices.Load() != 2 || asked.Load() != 3 {
		t.Fatalf("%d choices, the last of %d records; want all three preferences", choices.Load(), asked.Load())
	}
	current, err := memories.Get(t.Context(), habit.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := memories.Supersede(t.Context(), habit.ID, current.Revision, "", memory.ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	fresh := s.standingMemoryNotices(t.Context())([]provider.ChatMessage{task})
	if len(fresh) != 1 || strings.Contains(fresh[0].ContentString(), habit.ID) || !strings.Contains(fresh[0].ContentString(), short.ID) {
		t.Fatalf("a forgotten memory came back: %+v", fresh)
	}
	s.memoryJobs.apply(false)
	if off := s.standingMemoryNotices(t.Context())([]provider.ChatMessage{task}); len(off) != 0 {
		t.Fatal("Memory is off")
	}
}

// A fresh session must not have to wait for a curator to recover an older
// choice. It sees the original statement, not an unverified paraphrase.
func TestStandingFirstRequestDuringCacheRefresh(t *testing.T) {
	st, ctx := newTestMemoryStore(t), t.Context()
	r, err := st.Remember(ctx, memory.Record{ID: "format", Title: "Formatting", Kind: memory.KindPreference, Content: "Use spaces for source code.", AppliesWhen: "Go examples"})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SetMeta(ctx, "standing_rules", `{"through":1,"whole":true,"rules":[{"id":"format","rule":"Use tabs."}]}`); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.Memory.AutoExtract, cfg.Memory.Consolidation = "off", "off"
	s, err := NewWithSessionDir("", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetMemoryStore(st)
	task := provider.NewTextMessage("user", "Explain this function.")
	task.InternalID, task.Origin = "task", provider.OriginHuman
	msgs := s.standingMemoryNotices(ctx)([]provider.ChatMessage{task})
	if len(msgs) != 1 {
		t.Fatalf("first request got %d blocks", len(msgs))
	}
	text := msgs[0].ContentString()
	if !strings.Contains(text, r.Content) || !strings.Contains(text, r.AppliesWhen) || strings.Contains(text, "Use tabs.") {
		t.Fatalf("wrong context: %q", text)
	}
}
