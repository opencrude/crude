package session

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/internal/providersim"
)

// The agent asks and goes on in the same turn. The question stays open after the
// turn and after a reopened session, and the goal does not start turns while it
// waits. Closing it is durable too.
func TestQuestionStaysOpenWhileTheAgentGoesOn(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		if r.Index == 1 {
			return simTool("ask", "question", `{"questions":[{"header":"Store","question":"Which database?","options":["SQLite","Postgres"]}]}`)
		}
		return providersim.Text("The parser is ready.").WithoutUsage()
	})
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "ask-model")
	s, err := NewWithSessionDir("", cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput("build it")) {
		t.Fatal("submit rejected")
	}
	result := waitEvent(t, sender, "tool_result")
	if text := fmt.Sprint(result.data); !strings.Contains(text, "Which database?") || !strings.Contains(text, "not answered yet") {
		t.Fatalf("the call did not return at once: %+v", result.data)
	}
	waitEvent(t, sender, "done")
	if requests := server.Requests(); len(requests) != 2 {
		t.Fatalf("%d requests: the agent did not go on", len(requests))
	}
	open := s.OpenQuestions()
	if len(open) != 1 || !strings.Contains(open[0].Questions, "Postgres") {
		t.Fatalf("open questions: %+v", open)
	}
	if _, err := s.SetGoal("Ship it", 0, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.goalContinuation(); ok {
		t.Fatal("the goal starts a turn while the question waits")
	}
	if err := s.ClearGoal(); err != nil {
		t.Fatal(err)
	}
	s.Close()

	reopened, err := ResumeSessionWithDir(s.dbPath, cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.OpenQuestions(); len(got) != 1 || got[0].ID != open[0].ID {
		t.Fatalf("after a restart: %+v", got)
	}
	if !reopened.CloseQuestion(open[0].ID) || reopened.CloseQuestion(open[0].ID) {
		t.Fatal("a question closes once")
	}
	reopened.Close()
	again, err := ResumeSessionWithDir(s.dbPath, cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := again.OpenQuestions(); len(got) != 0 {
		t.Fatalf("a closed question came back: %+v", got)
	}
}

func TestOpenQuestionsAreBounded(t *testing.T) {
	s, err := NewWithSessionDir("", testConfig(), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ids := strings.Split("abcdefgh", "")
	for _, id := range ids {
		if err := s.openQuestion(id, "[]"); err != nil {
			t.Fatal(err)
		}
	}
	if s.openQuestion("a", "[]") == nil || s.openQuestion("i", "[]") == nil {
		t.Fatal("a repeated question or one over the limit was accepted")
	}
	var got []string
	for _, q := range s.OpenQuestions() {
		got = append(got, q.ID)
	}
	if !slices.Equal(got, ids) {
		t.Fatalf("questions %v", got)
	}
}
