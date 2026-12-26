package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOptionalRequestYieldsToServingRequest(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Model == "rank" {
			close(started)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer srv.Close()
	p := FromPreset("openai-chat", "key", srv.URL)
	p.Model, p.AccountID = "rank", t.Name()
	if err := RecordRequestLimit("", p, p.Model, LearnedConcurrency, 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		optional, stop := context.WithCancel(ctx)
		defer stop()
		c, err := p.Client(WithMaxAttempts(1), YieldToServing(stop))
		if err == nil {
			_, err = c.Complete(optional, &ChatRequest{Model: "rank", Messages: []ChatMessage{NewTextMessage("user", "data")}})
		}
		finished <- err
	}()
	select {
	case <-started:
	case err := <-finished:
		t.Fatalf("ranking never started: %v", err)
	}
	c, err := p.Client(WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	response, err := c.Complete(ctx, &ChatRequest{Model: "serving", Messages: []ChatMessage{NewTextMessage("user", "hello")}})
	if err != nil || len(response.Choices) != 1 || response.Choices[0].Message.ContentString() != "done" {
		t.Fatalf("serving request blocked: %v", err)
	}
	if err := <-finished; !errors.Is(err, context.Canceled) || !SerializesWith(p, p) {
		t.Fatalf("expected the ranker to yield without changing the learned limit, got %v", err)
	}
}

func TestDecisionsRespectAccountRetention(t *testing.T) {
	p := FromPreset("openai-chat", "fixture", "https://unused.invalid")
	p.Model = "rank"
	p.SetProtocolSettings(&ProtocolSettings{ZeroDataRetention: true})
	_, err := p.Decide(t.Context(), "state", map[string]DecisionQuestion{"m0": {Type: "noul", Instructions: "q"}})
	if err == nil || !strings.Contains(err.Error(), "retention") {
		t.Fatalf("expected local refusal: %v", err)
	}
}

// OpenAI-style accounts speak the documented Decisions API: shared input, an
// array of named predicate questions, and an array of named answers.
func TestDecisionContract(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		ok          bool
	}{
		{"independent", `{"answers":[{"type":"predicate","name":"m1","probability":0.8},{"type":"predicate","name":"m0","probability":0.9}]}`, true},
		{"refused", `{"answers":[{"type":"refusal","name":"m1"},{"type":"predicate","name":"m0","probability":0.9}]}`, true},
		{"missing", `{"answers":[{"type":"predicate","name":"m0","probability":1}]}`, false},
		{"range", `{"answers":[{"type":"predicate","name":"m0","probability":1.1},{"type":"predicate","name":"m1","probability":1}]}`, false},
		{"invented", `{"answers":[{"type":"predicate","name":"m0","probability":0},{"type":"predicate","name":"m5","probability":0}]}`, false},
		{"repeated", `{"answers":[{"type":"predicate","name":"m0","probability":0},{"type":"predicate","name":"m0","probability":0}]}`, false},
		{"duplicate key", `{"answers":[{"type":"predicate","name":"m0","probability":0,"probability":1},{"type":"predicate","name":"m1","probability":0}]}`, false},
		{"systemone shape", `{"answers":{"m0":{"type":"noul","noul":0.9},"m1":{"type":"noul","noul":0.8}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/proxy/v1/decisions" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Errorf("wrong route or account headers: %s", r.URL.Path)
				}
				var req struct {
					Model, Input string
					Questions    []struct{ Type, Name, Instructions string }
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "decision-model" || req.Input != "task" ||
					len(req.Questions) != 2 || req.Questions[0] != (struct{ Type, Name, Instructions string }{"predicate", "m0", "a?"}) || req.Questions[1].Name != "m1" {
					t.Errorf("wrong decision contract: %+v %v", req, err)
				}
				fmt.Fprint(w, tc.reply)
			}))
			defer srv.Close()
			p := FromPreset("openai-chat", "fixture", srv.URL+"/proxy/v1")
			p.Model = "decision-model"
			answers, err := p.Decide(context.Background(), "task", map[string]DecisionQuestion{"m0": {Type: "noul", Instructions: "a?"}, "m1": {Type: "noul", Instructions: "b?"}})
			scores := []float64{answers["m0"].Noul, answers["m1"].Noul}
			if (err == nil) != tc.ok {
				t.Fatal(scores, err)
			}
			if tc.ok && (scores[0] != .9 || (tc.name == "independent" && scores[1] != .8) || (tc.name == "refused" && scores[1] != 0)) {
				t.Fatal(scores)
			}
		})
	}
}

// An account made from the Ollama template needs no manual setup: its model
// list marks decision models, and System One is found beside the native /api
// root, also behind a proxy prefix.
func TestOllamaTemplateFindsDecisionModelsAndSystemOne(t *testing.T) {
	var lists int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/proxy/api/tags":
			lists++
			fmt.Fprint(w, `{"models":[{"name":"example-decider","capabilities":["decision","vision"]},{"name":"beam","capabilities":["completion","tools"]}]}`)
		case "/proxy/v1/systemone":
			var req struct {
				Questions map[string]DecisionQuestion
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Questions["d"].Type != "choice" || len(req.Questions["d"].Criteria) != 3 {
				t.Errorf("wrong choice question: %+v %v", req, err)
			}
			fmt.Fprint(w, `{"answers":{"d":{"type":"choice","choice":"deny","confidence":0.96,"probabilities":{"allow":0.01,"deny":0.98,"ask":0.01}}}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := FromPreset("ollama-cloud", "key", srv.URL+"/proxy/api")
	p.AccountID = "ollama-template-" + t.Name()
	for model, want := range map[string]string{"example-decider": ModelTypeDecision, "beam": ModelTypeChat} {
		p.Model = model
		got, err := p.ResolveModelType(t.Context(), ModelTypeAutomatic)
		if err != nil || got != want {
			t.Fatalf("%s: type %q, %v; want %q", model, got, err, want)
		}
	}
	if lists != 1 {
		t.Fatalf("model list fetched %d times; want one cached listing", lists)
	}
	p.Model = "beam"
	if got, _ := p.ResolveModelType(t.Context(), ModelTypeDecision); got != ModelTypeDecision {
		t.Fatal("explicit model type was not kept")
	}
	p.Model = "example-decider"
	answers, err := p.Decide(t.Context(), `{"tool":"execute_command"}`, map[string]DecisionQuestion{"d": {Type: "choice", Instructions: "May it run?", Criteria: map[string]string{"allow": "a", "deny": "d", "ask": "q"}}})
	if err != nil || answers["d"].Choice != "deny" || answers["d"].Probabilities["deny"] != 0.98 {
		t.Fatal(answers, err)
	}
}

// A choice answer must name one of the offered labels with a probability for
// each; anything else is rejected rather than read as a verdict.
// A choice answer must pick one of the supplied values and give exactly one
// probability for each, in either protocol's wire shape.
func TestDecisionChoiceRejectsInventedLabels(t *testing.T) {
	question := map[string]DecisionQuestion{"d": {Type: "choice", Instructions: "?", Criteria: map[string]string{"allow": "a", "deny": "d"}}}
	for _, tc := range []struct {
		preset, path, reply string
		ok                  bool
	}{
		{"openai-chat", "/v1", `{"answers":[{"type":"choice","name":"d","choice":"deny","probabilities":[{"value":"allow","probability":0.1},{"value":"deny","probability":0.9}],"confidence":0.8}]}`, true},
		{"openai-chat", "/v1", `{"answers":[{"type":"choice","name":"d","choice":"run","probabilities":[{"value":"allow","probability":0.5},{"value":"deny","probability":0.5}]}]}`, false},
		{"openai-chat", "/v1", `{"answers":[{"type":"choice","name":"d","choice":"allow","probabilities":[{"value":"allow","probability":0.9},{"value":"allow","probability":0.1}]}]}`, false},
		{"openai-chat", "/v1", `{"answers":[{"type":"predicate","name":"d","probability":0.9}]}`, false},
		{"ollama", "/api", `{"answers":{"d":{"type":"choice","choice":"deny","probabilities":{"allow":0.1,"deny":0.9}}}}`, true},
		{"ollama", "/api", `{"answers":{"d":{"type":"choice","choice":"run","probabilities":{"allow":0.5,"deny":0.5}}}}`, false},
		{"ollama", "/api", `{"answers":{"d":{"type":"choice","choice":"allow","probabilities":{"allow":0.9}}}}`, false},
		{"ollama", "/api", `{"answers":{"d":{"type":"noul","noul":0.9}}}`, false},
	} {
		var sent map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&sent)
			fmt.Fprint(w, tc.reply)
		}))
		p := FromPreset(tc.preset, "key", srv.URL+tc.path)
		p.Model = "judge"
		answers, err := p.Decide(t.Context(), "state", question)
		srv.Close()
		if (err == nil) != tc.ok {
			t.Errorf("%s %s: err=%v", tc.preset, tc.reply, err)
			continue
		}
		if tc.ok && (answers["d"].Choice != "deny" || answers["d"].Probabilities["deny"] != 0.9 || answers["d"].Probabilities["allow"] != 0.1) {
			t.Errorf("%s answer=%+v", tc.preset, answers)
		}
		if tc.preset == "openai-chat" {
			questions, _ := sent["questions"].([]any)
			q, _ := questions[0].(map[string]any)
			choices, _ := q["choices"].([]any)
			if q["type"] != "choice" || q["name"] != "d" || len(choices) != 2 {
				t.Errorf("choice question not sent in the Decisions shape: %v", sent)
			}
		}
	}
}

// Optional requests share the places that the provider allows, so parts of one
// job run at once, and a serving request ends one to get its place.
func TestOptionalRequestsRunTogetherAndYield(t *testing.T) {
	p, started, finished, serve := optionalFixture(t)
	if err := RecordRequestLimit("", p, p.Model, LearnedConcurrency, 2, time.Minute); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	startOptional(ctx, p, finished)
	startOptional(ctx, p, finished)
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("the second optional request waited for the first")
		}
	}
	if err := serve(ctx); err != nil {
		t.Fatalf("serving request blocked: %v", err)
	}
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("an optional request did not yield: %v", err)
	}
	select {
	case err := <-finished:
		t.Fatalf("one place was needed, but both optional requests ended: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// Until a provider refuses a request, a serving request neither waits for an
// optional one nor ends it, and optional ones run together: the memory lookup
// of a task must survive the first request of its agent, and be quick.
func TestOptionalRequestSurvivesServingWithoutALearnedLimit(t *testing.T) {
	p, started, finished, serve := optionalFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	startOptional(ctx, p, finished)
	startOptional(ctx, p, finished)
	<-started
	<-started
	for range 3 {
		if err := serve(ctx); err != nil {
			t.Fatalf("serving request blocked: %v", err)
		}
	}
	select {
	case err := <-finished:
		t.Fatalf("the optional request ended: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// optionalFixture serves "serving" requests at once and holds "rank" requests
// until they are cancelled.
func optionalFixture(t *testing.T) (*Provider, chan struct{}, chan error, func(context.Context) error) {
	started := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Model == "rank" {
			started <- struct{}{}
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
	}))
	t.Cleanup(srv.Close)
	p := FromPreset("openai-chat", "key", srv.URL)
	p.Model, p.AccountID = "rank", t.Name()
	serve := func(ctx context.Context) error {
		c, err := p.Client(WithMaxAttempts(1))
		if err != nil {
			return err
		}
		_, err = c.Complete(ctx, &ChatRequest{Model: "serving", Messages: []ChatMessage{NewTextMessage("user", "hello")}})
		return err
	}
	return p, started, make(chan error, 2), serve
}

func startOptional(ctx context.Context, p *Provider, finished chan<- error) {
	go func() {
		optional, stop := context.WithCancel(ctx)
		defer stop()
		c, err := p.Client(WithMaxAttempts(1), YieldToServing(stop))
		if err == nil {
			_, err = c.Complete(optional, &ChatRequest{Model: "rank", Messages: []ChatMessage{NewTextMessage("user", "data")}})
		}
		finished <- err
	}()
}
