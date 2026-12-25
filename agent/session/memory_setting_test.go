package session

import (
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/memory"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/setting"
	"crude/types/toolresult"
)

func TestSessionMemoryNoticesFollowAcceptedContext(t *testing.T) {
	session := &Session{}
	prepare := session.memoryModeNotices()
	message := provider.NewTextMessage("user", rootprompt.MemoryModeNotice(false))
	message.InternalID, message.Origin = "human", provider.OriginHuman
	active := []provider.ChatMessage{message}
	if got := prepare(active); len(got) != 0 {
		t.Fatal("an unchanged default added a notice")
	}
	session.memoryJobs.apply(false)
	off := prepare(active)
	if len(off) != 1 || off[0].ContentString() != rootprompt.MemoryModeNotice(false) {
		t.Fatal("an untrusted message suppressed the Off notice")
	}
	active = append(active, off...)
	if got := session.memoryModeNotices()(active); len(got) != 0 {
		t.Fatal("a new turn repeated the accepted Off notice")
	}
	if got := prepare(active); len(got) != 0 {
		t.Fatal("the current turn repeated the accepted Off notice")
	}
	message.InternalID = "replacement"
	active = []provider.ChatMessage{message}
	off = prepare(active)
	if len(off) != 1 || off[0].ContentString() != rootprompt.MemoryModeNotice(false) {
		t.Fatal("a context replacement lost the active Off policy")
	}
	session.memoryJobs.apply(true)
	active = append(active, off...)
	enabled := prepare(active)
	if len(enabled) != 1 || enabled[0].ContentString() != rootprompt.MemoryModeNotice(true) {
		t.Fatal("turning On did not supersede the retained Off notice")
	}
}

func TestSessionMemoryOffSurvivesResume(t *testing.T) {
	home, cfg := t.TempDir(), testConfig()
	session, err := NewWithSessionDir("", cfg, home, home)
	if err != nil {
		t.Fatal(err)
	}
	id := session.SessionID()
	if _, err := session.SaveSettingsSnapshot(setting.Settings{SessionEdits: []setting.Edit{
		{Path: []string{"memory_enabled"}, After: []byte("false")},
	}}); err != nil {
		session.Close()
		t.Fatal(err)
	}
	session.msgs = []provider.ChatMessage{provider.NewTextMessage("user", "Keep this session")}
	session.Close()

	resumed, err := ResumeSessionWithDir(filepath.Join(home, id+".db"), cfg, home, home)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if got := resumed.SettingsSnapshot().SessionMemoryEnabled; got == nil || *got {
		t.Fatal("resumed session lost its explicit Off setting")
	}
	if _, done, started := resumed.memoryJobs.operation(t.Context()); started {
		done()
		t.Fatal("resumed session allowed memory work before its first turn")
	}
}

func TestSessionMemorySwitchKeepsPrefixAndStopsReadsAndWrites(t *testing.T) {
	memories := newTestMemoryStore(t)
	j := newEpochJourneyWith(t, func(cfg *Config) {
		cfg.Memory.AutoExtract, cfg.Memory.Consolidation = "off", "off"
	})
	j.SetMemoryStore(memories)
	known, err := memories.Remember(t.Context(), memory.Record{
		Kind: memory.KindFact, Title: "Project palette", Content: "The project palette uses cobalt.", Pinned: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	first := j.start(t, "What color is in the project palette?")
	wireHas := func(messages []provider.ChatMessage, text string) bool {
		t.Helper()
		for _, message := range messages {
			if strings.Contains(message.ContentString(), text) {
				return true
			}
		}
		return false
	}
	if !wireHas(first.Messages, known.Content) {
		t.Fatal("enabled turn did not recall the known record")
	}
	if wireHas(first.Messages, "<memory_mode>") {
		t.Fatal("default On added an unnecessary request message")
	}
	if _, err := j.SaveSettingsSnapshot(setting.Settings{SessionEdits: []setting.Edit{
		{Path: []string{"memory_enabled"}, After: []byte("false")},
	}}); err != nil {
		t.Fatal(err)
	}
	flags, err := sessiondb.LoadSessionFlags(j.db, j.sessionID)
	if err != nil || flags.MemoryEnabled == nil || *flags.MemoryEnabled {
		t.Fatalf("explicit Off was not stored: %+v %v", flags, err)
	}
	first.tool("remember", `{"title":"Allowed before next turn","content":"Palette notes use one shared source."}`)
	firstFollowup := j.next(t)
	if !wireHas(firstFollowup.Messages, `"status":"remembered"`) {
		t.Fatal("save changed the already admitted turn")
	}
	j.finish(t, firstFollowup, "First result.")

	oldJob, ok := j.memoryJobs.begin()
	if !ok {
		t.Fatal("memory switched before the next turn")
	}
	defer j.memoryJobs.done()
	second := j.start(t, "Check the palette again without memory.")
	assertEpochPrefix(t, firstFollowup.ChatRequest, second.ChatRequest)
	if oldJob.Err() == nil {
		t.Fatal("the disabled turn left its previous background generation running")
	}
	suffix := second.Messages[len(firstFollowup.Messages):]
	if !wireHas(suffix, "Memory is off for this session") || wireHas(suffix, "<workspace_memory>") {
		t.Fatal("disabled request did not explain its state, or recalled new workspace memory")
	}
	for _, name := range []string{"remember", "recall_memory", "update_memory", "forget_memory", "memory_feedback", "search_history"} {
		if got, handled, err := j.executeMemoryTool(t.Context(), name, nil); !handled || err != nil || got.Outcome.State != toolresult.Denied || !strings.Contains(got.Content, "Memory is off") {
			t.Fatalf("%s not blocked: handled=%v result=%+v err=%v", name, handled, got, err)
		}
	}
	second.tool("remember", `{"title":"Blocked save","content":"This must not enter the store."}`)
	secondFollowup := j.next(t)
	var denial string
	for _, message := range secondFollowup.Messages[len(second.Messages):] {
		if message.Role == "tool" {
			denial = message.ContentString()
		}
	}
	if !strings.Contains(denial, "Memory is off for this session") {
		t.Fatalf("agent did not receive a useful tool denial: %q", denial)
	}
	j.finish(t, secondFollowup, "Second result.")
	turns, err := memories.TurnsForSession(t.Context(), j.sessionID, 0, 10)
	if err != nil || len(turns) != 1 || turns[0].Turn != 1 {
		t.Fatalf("disabled turn entered the memory index: %+v %v", turns, err)
	}
	if hits, err := memories.Recall(t.Context(), memory.RecallQuery{Text: "Blocked save", Limit: 50}); err != nil || wireHasMemory(hits, "Blocked save") {
		t.Fatalf("disabled explicit write reached the memory store: %v", err)
	}
	if _, err := j.SaveSettingsSnapshot(setting.Settings{SessionEdits: []setting.Edit{
		{Path: []string{"memory_enabled"}, After: []byte("true")},
	}}); err != nil {
		t.Fatal(err)
	}
	third := j.start(t, "Use memory again.")
	assertEpochPrefix(t, secondFollowup.ChatRequest, third.ChatRequest)
	if !wireHas(third.Messages[len(secondFollowup.Messages):], "Memory is on for this session") {
		t.Fatal("next request did not announce re-enabled memory")
	}
	third.tool("recall_memory", `{"query":"project palette","limit":10}`)
	thirdFollowup := j.next(t)
	if !wireHas(thirdFollowup.Messages[len(third.Messages):], known.Content) {
		t.Fatal("turning memory on did not restore explicit recall")
	}
	j.finish(t, thirdFollowup, "Third result.")
}

func wireHasMemory(hits []memory.ScoredRecord, title string) bool {
	for _, hit := range hits {
		if hit.Title == title {
			return true
		}
	}
	return false
}
