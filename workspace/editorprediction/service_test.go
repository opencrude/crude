package editorprediction

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/insight/predictioncontext"
	"crude/internal/providersim"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace/document"
	"crude/workspace/fileio"
	"crude/workspace/livedoc"
)

func suggestionInput(request providersim.Request) string {
	input := ""
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		var text strings.Builder
		for _, part := range message.Parts {
			if part.Kind == providersim.PartText {
				text.WriteString(part.Text)
			}
		}
		input = text.String()
	}
	return input
}

// rewriteOf returns the editable region of input with fn applied, framed as
// the model answers.
func rewriteOf(input string, fn func(region string) string) string {
	start := strings.Index(input, prompt.SuggestionRegionStart+"\n")
	end := strings.Index(input, prompt.SuggestionRegionEnd)
	region := strings.Replace(input[start+len(prompt.SuggestionRegionStart)+1:end], prompt.SuggestionCursor, "", 1)
	return prompt.SuggestionRegionStart + "\n" + fn(region) + prompt.SuggestionRegionEnd
}

type suggestionFixture struct {
	service *Service
	docs    *livedoc.Service
	owner   document.Owner
	id      string
	server  *providersim.Server
	policy  Policy
	seq     uint64
}

func newSuggestionFixture(t *testing.T, text string, answer func(string) string) *suggestionFixture {
	t.Helper()
	docs, snapshot, owner, _ := documentFixture(t, text)
	db := openBudgetDB(t)
	service, err := New(docs.Root(), docs, nil, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		return providersim.Text(answer(suggestionInput(request))).WithUsage(providersim.Usage{Input: 40, Output: 8})
	})
	account := provider.Account{ID: "suggest", ProviderID: "openai", APIKey: "fixture-only",
		Connection: provider.Template{Name: "Local fixture", ProviderURL: server.BaseURL(providersim.Chat), APIStandard: "openai", AuthType: provider.AuthBearer}}
	accounts := map[string]provider.Account{account.ID: account}
	cfg := &session.Config{Accounts: accounts, AccountManager: provider.NewAccountManager(accounts, nil),
		Agents: session.AgentsConfig{ActiveProfile: "p", Profiles: map[string]session.ProfileConfig{
			"p": {Categories: map[string]session.CategoryConfig{session.CategoryErrand: {AccountID: account.ID, Model: "fast"}}},
		}}}
	completer, err := cfg.SuggestionCompleter()
	if err != nil {
		t.Fatal(err)
	}
	root, err := fileio.DirectoryIdentity(docs.Root())
	if err != nil {
		t.Fatal(err)
	}
	policy := Policy{Settings: setting.WorkspacePrediction{Mode: setting.PredictionType, HourlyTokenLimit: 100000},
		RootIdentity: root, Grant: "grant", Consented: completer.ConnectionIdentity, Completer: completer}
	service.Configure(policy)
	return &suggestionFixture{service: service, docs: docs, owner: owner, id: snapshot.ID, server: server, policy: policy}
}

func (f *suggestionFixture) request(t *testing.T, caret int) (insight.EditorPredictionResult, error) {
	t.Helper()
	source := f.docs.AnalysisSource(f.id)
	f.seq++
	return f.service.Request(t.Context(), f.owner, insight.EditorPredictionRequest{Source: source, ViewID: "editor", Sequence: f.seq, Caret: caret})
}

func (f *suggestionFixture) edit(t *testing.T, start, end int, text string) {
	t.Helper()
	snapshot, err := f.docs.Snapshot(f.id)
	if err != nil {
		t.Fatal(err)
	}
	revision := snapshot.Revision
	f.seq++
	documentEdit(t, f.docs, f.owner, f.id, fmt.Sprintf("edit-%d", f.seq), revision, start, end, text)
}

// A multi-line continuation at the caret is an insertion with its exact
// text; the same context is answered from the cache without a request.
func TestSuggestionInsertsMultipleLinesAndReusesTheAnswer(t *testing.T) {
	text := "func total(xs []int) int {\n\t\n}\n"
	caret := strings.Index(text, "\t\n") + 1
	f := newSuggestionFixture(t, text, func(input string) string {
		// Give the model stage measurable work even on hosts with a coarse
		// clock. This is fixture latency, not a wait for test state.
		time.Sleep(25 * time.Millisecond)
		return rewriteOf(input, func(region string) string {
			return strings.Replace(region, "\t\n", "\tsum := 0\n\tfor _, x := range xs {\n\t\tsum += x\n\t}\n\treturn sum\n", 1)
		})
	})
	first, err := f.request(t, caret)
	if err != nil {
		t.Fatal(err)
	}
	want := "sum := 0\n\tfor _, x := range xs {\n\t\tsum += x\n\t}\n\treturn sum"
	if first.Kind != insight.PredictionInsert || first.Start != caret || first.End != caret || first.Text != want {
		t.Fatalf("result = %+v", first)
	}
	if first.Stages.ModelUS <= 0 || first.Stages.TotalUS < first.Stages.ModelUS || first.CacheHit {
		t.Fatalf("stages = %+v", first.Stages)
	}
	again, err := f.request(t, caret)
	if err != nil || !again.CacheHit || again.Text != want || len(f.server.Requests()) != 1 {
		t.Fatalf("cache: %+v %v calls=%d", again, err, len(f.server.Requests()))
	}
	status := f.service.Snapshot()
	if status.ChargedTokens != 48 || status.Requests != 2 || status.Shown != 2 || status.MeasuredLatencyMS <= 0 {
		t.Fatalf("status = %+v", status)
	}
}

// After a rename, the model changes a later use; the answer is a jump there,
// and the following use is chained without another request.
func TestSuggestionJumpsToTheNextUseAfterARename(t *testing.T) {
	text := "count := load()\nlog(count)\nsave(count)\n"
	f := newSuggestionFixture(t, text, func(input string) string {
		return rewriteOf(input, func(region string) string { return strings.ReplaceAll(region, "(count)", "(total)") })
	})
	f.edit(t, 0, len("count"), "total")
	caret := len("total")
	first, err := f.request(t, caret)
	if err != nil {
		t.Fatal(err)
	}
	current := "total := load()\nlog(count)\nsave(count)\n"
	logUse := strings.Index(current, "count")
	if first.Kind != insight.PredictionEdit || first.Start != logUse || first.End != logUse+len("count") || first.Text != "total" {
		t.Fatalf("first = %+v", first)
	}
	request, _ := f.server.Last()
	input := suggestionInput(request)
	if !strings.Contains(input, "-count\n+total") || !strings.Contains(input, "by the programmer") {
		t.Fatalf("recent edit was not in the request:\n%s", input)
	}
	f.edit(t, first.Start, first.End, first.Text)
	next, err := f.request(t, first.Start+len(first.Text))
	if err != nil {
		t.Fatal(err)
	}
	after := "total := load()\nlog(total)\nsave(count)\n"
	saveUse := strings.LastIndex(after, "count")
	if !next.CacheHit || next.Start != saveUse || next.Text != "total" || len(f.server.Requests()) != 1 {
		t.Fatalf("chained = %+v calls=%d", next, len(f.server.Requests()))
	}
}

// The model must not undo what the programmer just typed, repeat the code
// after the caret, or answer with an unchanged region.
func TestSuggestionChecksDropUnwantedChanges(t *testing.T) {
	var mode atomic.Int32
	text := "a := 1\nreturn a\n"
	f := newSuggestionFixture(t, text, func(input string) string {
		return rewriteOf(input, func(region string) string {
			switch mode.Load() {
			case 0:
				return region
			case 1:
				return strings.Replace(region, "b := 1", "a := 1", 1)
			default:
				return strings.Replace(region, "b := 1\n", "b := 1\nreturn a\n", 1)
			}
		})
	})
	if got, err := f.request(t, 6); err != nil || !got.Empty() {
		t.Fatalf("unchanged region = %+v, %v", got, err)
	}
	f.edit(t, 0, 1, "b")
	mode.Store(1)
	if got, err := f.request(t, 1); err != nil || !got.Empty() {
		t.Fatalf("reverting the user's edit was shown: %+v, %v", got, err)
	}
	mode.Store(2)
	if got, err := f.request(t, len("b := 1\n")); err != nil || !got.Empty() {
		t.Fatalf("repeating the next line was shown: %+v, %v", got, err)
	}
}

func TestSuggestionRefusesOffCappedAndSensitiveWithoutEgress(t *testing.T) {
	f := newSuggestionFixture(t, "x\n", func(input string) string { return rewriteOf(input, func(r string) string { return r + "y\n" }) })
	policy := f.policy
	policy.Settings.HourlyTokenLimit = 10
	f.service.Configure(policy)
	if _, err := f.request(t, 1); err == nil || !strings.Contains(err.Error(), "hourly limit") {
		t.Fatalf("capped: %v", err)
	}
	policy.Settings.Mode = setting.PredictionAsk
	policy.Settings.HourlyTokenLimit = 100000
	f.service.Configure(policy)
	source := f.docs.AnalysisSource(f.id)
	f.seq++
	if _, err := f.service.Request(t.Context(), f.owner, insight.EditorPredictionRequest{Source: source, ViewID: "editor", Sequence: f.seq, Caret: 1, Automatic: true}); err == nil {
		t.Fatal("When I ask answered an automatic request")
	}
	policy.Consented = "another connection"
	f.service.Configure(policy)
	if _, err := f.request(t, 1); err == nil || !strings.Contains(err.Error(), "connection changed") {
		t.Fatalf("changed connection: %v", err)
	}
	if len(f.server.Requests()) != 0 {
		t.Fatalf("refused requests reached the model: %d", len(f.server.Requests()))
	}
	if !predictionPathAllowed(f.docs.Root(), f.docs.Root()+"/src/a.go") {
		t.Fatal("ordinary source refused")
	}
	for _, path := range []string{"/.env", "/config/.env.local", "/secrets/x.go", "/id_rsa", "/certs/a.pem", "/.git/config"} {
		if predictionPathAllowed(f.docs.Root(), f.docs.Root()+path) {
			t.Errorf("sensitive path allowed: %s", path)
		}
	}
}

// A newer request for the same view replaces an older one.
func TestSuggestionOlderSequenceIsRefused(t *testing.T) {
	f := newSuggestionFixture(t, "x\n", func(input string) string { return rewriteOf(input, func(r string) string { return r }) })
	f.seq = 10
	if _, err := f.request(t, 1); err != nil {
		t.Fatal(err)
	}
	source := f.docs.AnalysisSource(f.id)
	if _, err := f.service.Request(t.Context(), f.owner, insight.EditorPredictionRequest{Source: source, ViewID: "editor", Sequence: 3, Caret: 1}); err == nil {
		t.Fatal("an older sequence was answered")
	}
}

func TestSuggestionRewriteParsingAndHunks(t *testing.T) {
	region := "a\nb\nc\n"
	if _, err := parseSuggestionRewrite(prompt.SuggestionRegionStart+"\na\n", region); err == nil {
		t.Fatal("an answer without the end marker was read")
	}
	got, err := parseSuggestionRewrite("```\n"+prompt.SuggestionRegionStart+"\na\nB\nc"+prompt.SuggestionRegionEnd+"\n```", region)
	if err != nil || got != "a\nB\nc\n" {
		t.Fatalf("parse = %q, %v", got, err)
	}
	for _, tc := range []struct {
		name, rewrite string
		caret         int
		want          []suggestionHunk
	}{
		{"insert at caret", "a\nbXY\nc\n", 3, []suggestionHunk{{3, 3, "XY"}}},
		{"replace a word", "a\nB\nc\n", 0, []suggestionHunk{{2, 3, "B"}}},
		{"delete a line", "a\nc\n", 0, []suggestionHunk{{2, 4, ""}}},
		{"two places", "A\nb\nC\n", 0, []suggestionHunk{{0, 1, "A"}, {4, 5, "C"}}},
		{"utf8", "a\nسلام\nc\n", 0, []suggestionHunk{{2, 3, "سلام"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := predictionContextFor(region, tc.caret)
			got := suggestionHunks(c, tc.rewrite)
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("hunks = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func predictionContextFor(region string, caret int) predictioncontext.Context {
	return predictioncontext.Context{Region: region, RegionStart: 0, RegionEnd: len(region), Caret: caret}
}

// A source change invalidates even a response whose provider finished while
// the document notification was in flight.
func TestSuggestionPublicationRefusesChangedSource(t *testing.T) {
	f := newSuggestionFixture(t, "old\n", func(input string) string { return rewriteOf(input, func(r string) string { return r }) })
	source := f.docs.AnalysisSource(f.id)
	request := insight.EditorPredictionRequest{Source: source, ViewID: "editor", Sequence: 1, Caret: 1}
	ctx, job, policy, err := f.service.begin(t.Context(), f.owner, request)
	if err != nil {
		t.Fatal(err)
	}
	defer f.service.finish(f.owner, request, job)
	f.edit(t, 0, 3, "new")
	got, err := f.service.publish(ctx, f.owner, request, job, policy, insight.EditorPredictionResult{Text: "obsolete"}, time.Now(), false)
	if err == nil || !got.Empty() {
		t.Fatalf("changed source published: %+v %v", got, err)
	}
}

func TestQuietSuggestionsPreserveManualConsentAndFenceQueuedTyping(t *testing.T) {
	text := "func f() {\n\t\n}\n"
	caret := strings.Index(text, "\t\n") + 1
	f := newSuggestionFixture(t, text, func(input string) string {
		return rewriteOf(input, func(region string) string { return strings.Replace(region, "\t\n", "\treturn\n", 1) })
	})
	policy := f.policy
	policy.Errand = setting.ErrandPolicy{Generation: 2, Quiet: true, Suggestions: setting.PredictionType}
	f.service.Configure(policy)
	automatic := func(generation uint64) (insight.EditorPredictionResult, error) {
		f.seq++
		return f.service.Request(t.Context(), f.owner, insight.EditorPredictionRequest{Source: f.docs.AnalysisSource(f.id), ViewID: "editor", Sequence: f.seq, Caret: caret, Automatic: true, ErrandGeneration: generation})
	}
	if _, err := automatic(2); err == nil || len(f.server.Requests()) != 0 || f.service.Snapshot().Mode != setting.PredictionAsk {
		t.Fatal(err, f.service.Snapshot())
	}
	if response, err := f.request(t, caret); err != nil || response.Text != "return" || len(f.server.Requests()) != 1 {
		t.Fatal(response, err)
	}
	policy.Errand.Quiet = false
	policy.Errand.Generation = 3
	f.service.Configure(policy)
	if _, err := automatic(1); err == nil {
		t.Fatal("stale typing resumed after a quiet cycle")
	}
	if result, err := automatic(3); err != nil || result.Text != "return" || f.service.Snapshot().Mode != setting.PredictionType {
		t.Fatal(result, err)
	}
	policy.Settings.Mode = setting.PredictionOff
	policy.Errand.Quiet = true
	f.service.Configure(policy)
	if _, err := f.request(t, caret); err == nil || len(f.server.Requests()) != 1 {
		t.Fatal("quiet created consent")
	}
}

func TestQuietSwitchWhileSuggestionIsInFlight(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(fmt.Sprintf("automatic=%v", automatic), func(t *testing.T) {
			text := "func f() {\n\t\n}\n"
			caret := strings.Index(text, "\t\n") + 1
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			f := newSuggestionFixture(t, text, func(input string) string {
				select {
				case entered <- struct{}{}:
				default:
				}
				select {
				case <-release:
				case <-t.Context().Done():
				}
				return rewriteOf(input, func(region string) string { return strings.Replace(region, "\t\n", "\treturn\n", 1) })
			})
			policy := f.policy
			policy.Errand = setting.ErrandPolicy{Generation: 7, Suggestions: setting.PredictionType}
			f.service.Configure(policy)
			req := insight.EditorPredictionRequest{Source: f.docs.AnalysisSource(f.id), ViewID: "editor", Sequence: 1, Caret: caret, Automatic: automatic, ErrandGeneration: 7}
			type outcome struct {
				result insight.EditorPredictionResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() { r, err := f.service.Request(t.Context(), f.owner, req); done <- outcome{r, err} }()
			select {
			case <-entered:
			case early := <-done:
				close(release)
				t.Fatal(early)
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("provider was not entered")
			}
			policy.Errand.Quiet = true
			policy.Errand.Generation++
			f.service.Configure(policy)
			close(release)
			out := <-done
			if automatic {
				if out.result.Text != "" || f.service.Snapshot().Shown != 0 {
					t.Fatal("stale automatic result published", out)
				}
			} else if out.err != nil || out.result.Text != "return" {
				t.Fatal("explicit suggestion interrupted", out)
			}
		})
	}
}
