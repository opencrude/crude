package harness

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
)

// accountRun is an agent of the registry, played by the fake agent, whose
// models come from another Crude account.
type accountRun struct {
	*fakeRun
	manager *provider.AccountManager
	source  provider.Account
	address string
}

func newAccountRun(t *testing.T, server string) *accountRun {
	t.Helper()
	dir := t.TempDir()
	run := newFakeRun(t, dir)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeAgentEnv, "1")
	t.Setenv(fakeLogEnv, run.logPath)
	t.Setenv(fakeOfferEnv, "account,modes")
	// The program must not get this key: the account's own one applies.
	t.Setenv("GOOGLE_API_KEY", "from-the-terminal")
	run.harness.Catalog.current = &Registry{Agents: []Agent{{ID: "gemini", Name: "Fake Gemini", Version: "1", Distribution: Distribution{
		Binary: map[string]BinaryTarget{PlatformKey(): {Archive: "https://example.invalid/a.zip", Cmd: "fake-gemini"}},
	}}}}
	run.harness.Installer.LookPath = func(string) (string, error) { return self, nil }
	source := provider.Account{ID: "lender", ProviderID: "custom", Label: "My proxy", APIKey: "key-1", Connection: provider.Template{
		Name: "Custom", APIStandard: "openai", AuthType: provider.AuthProtocol, ProviderURL: server,
	}}
	out := &accountRun{fakeRun: run, source: source, address: "acp:gemini?account=lender"}
	out.manager = provider.NewAccountManager(out.accounts(), nil)
	out.bind()
	run.agent.Model = "luna"
	return out
}

func (r *accountRun) accounts() map[string]provider.Account {
	agent := provider.Account{ID: "agent", ProviderID: "acp-gemini", Label: "Gemini CLI", Connection: provider.Template{
		Name: "Gemini CLI", APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone, ProviderURL: r.address,
	}}
	return map[string]provider.Account{agent.ID: agent, r.source.ID: r.source}
}

// bind gives the Crude agent the agent account, as a session does.
func (r *accountRun) bind() {
	r.t.Helper()
	account, _ := r.manager.Account("agent")
	p := &provider.Provider{ID: account.ProviderID}
	if err := account.Connection.Apply(p); err != nil {
		r.t.Fatal(err)
	}
	if err := r.manager.Bind(p, account.ID); err != nil {
		r.t.Fatal(err)
	}
	r.agent.Provider = p
}

func (r *accountRun) methods(names ...string) []fakeLogEntry {
	var out []fakeLogEntry
	for _, entry := range readFakeLog(r.t, r.logPath) {
		if slices.Contains(names, entry.Method) {
			out = append(out, entry)
		}
	}
	return out
}

// The person changes one key in one place. The next turn of the agent
// program uses it, in the same chat, and the program with the old key does
// not hold the chat any more.
func TestAgentUsesTheKeyAndModelOfAnAccount(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	run := newAccountRun(t, "https://proxy.example/v1")
	one := run.turn(ctx, nil, "hello", "")
	if one.doneReason() != "completed" {
		t.Fatalf("first turn: %+v", one.events)
	}
	run.source.APIKey = "key-2"
	run.manager.Replace(run.accounts())
	two := run.turn(ctx, one.messages, "again", "")
	if two.doneReason() != "completed" {
		t.Fatalf("second turn: %+v", two.events)
	}
	run.agent.Model = "haiku"
	three := run.turn(ctx, two.messages, "more", "")
	if three.doneReason() != "completed" {
		t.Fatalf("third turn: %+v", three.events)
	}
	// Back to the model before: its program still runs, but it must not
	// continue the state that it had.
	run.agent.Model = "luna"
	four := run.turn(ctx, three.messages, "last", "")
	if four.doneReason() != "completed" {
		t.Fatalf("fourth turn: %+v", four.events)
	}
	var got []string
	for _, entry := range run.methods("account", "new", "resume", "close", "prompt") {
		switch entry.Method {
		case "account":
			got = append(got, entry.Value+"/"+entry.Text)
		case "prompt":
			got = append(got, "prompt")
			if strings.Contains(entry.Text, "from-the-terminal") {
				t.Error("the program got a key of the terminal")
			}
		default:
			got = append(got, entry.Method)
		}
	}
	want := "key-1/luna new prompt key-2/luna close resume prompt key-2/haiku close resume prompt close resume prompt"
	if strings.Join(got, " ") != want {
		t.Fatalf("the agent programs saw\n%s\nwant\n%s", strings.Join(got, " "), want)
	}
}

// An agent program that starts in a mode of its own that approves actions
// gets the mode that asks, so Crude's approval mode decides.
func TestAgentStartsInTheModeThatAsks(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	run := newAccountRun(t, "https://proxy.example/v1")
	one := run.turn(ctx, nil, "hello", "")
	run.turn(ctx, one.messages, "again", "")
	modes := run.methods("mode", "prompt")
	if len(modes) != 3 || modes[0].Method != "mode" || modes[0].Value != "default" || modes[1].Method != "prompt" || modes[2].Method != "prompt" {
		t.Fatalf("calls = %+v", modes)
	}
}

func TestAgentListsTheModelsOfItsAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer key-1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"luna"},{"id":"haiku"}]}`))
	}))
	defer server.Close()
	run := newAccountRun(t, server.URL+"/v1")
	models, err := run.harness.ListModels(t.Context(), run.agent.Provider)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	slices.Sort(ids)
	if strings.Join(ids, ",") != "haiku,luna" {
		t.Fatalf("models = %v", ids)
	}
	if started := run.methods("initialize"); len(started) != 0 {
		t.Fatal("Crude started the agent program to list the models of another account")
	}
}

func TestAgentWithAnAccountNeedsAModel(t *testing.T) {
	run := newAccountRun(t, "https://proxy.example/v1")
	run.agent.Model = DefaultModel
	result := run.turn(t.Context(), nil, "hello", "")
	if text := result.errorText(); !strings.Contains(text, "Select a model") || !strings.Contains(text, "My proxy") {
		t.Fatalf("error = %q", text)
	}
}

func TestAgentEnvironmentLeavesOutNames(t *testing.T) {
	got := agentEnviron([]string{"PATH=/bin", "SECRET=a", "=C:=C:\\", "KEEP=b"}, []string{"SECRET"}, []string{"KEEP=c"})
	if strings.Join(got, " ") != "PATH=/bin =C:=C:\\ KEEP=b KEEP=c" {
		t.Fatalf("env = %q", got)
	}
}

// The files of an account are written once for each content, readable only by
// this person.
func TestAccountFilesKeepTheAgentsOwnChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "abc")
	want := launch{setup: provider.AgentSetup{Dir: dir, Files: map[string][]byte{"providers.json": []byte("{}")}}}
	if err := want.prepare(&Command{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "providers.json")
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}" {
		t.Fatalf("file = %q %v", data, err)
	}
	if err := os.WriteFile(path, []byte(`{"agent":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := want.prepare(&Command{}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != `{"agent":1}` {
		t.Fatalf("Crude replaced the agent's change: %q", data)
	}
}

// Gemini CLI cannot create a file when the client reads files for it, so it
// reads files itself. Its writes still go through Crude.
func TestAgentThatReadsFilesItself(t *testing.T) {
	run := newAccountRun(t, "https://proxy.example/v1")
	run.turn(turnContext(t), nil, "hello", "")
	if got := run.methods("initialize"); len(got) != 1 || strings.Contains(got[0].Value, "readTextFile") || !strings.Contains(got[0].Value, `"writeTextFile":true`) {
		t.Fatalf("initialize %+v", got)
	}
}

// The account run's registry stays the one that the test set: no download
// replaces it after the first launch.
func TestAccountRunKeepsItsTestRegistry(t *testing.T) {
	run := newAccountRun(t, "https://proxy.example/v1")
	if run.harness.Catalog.Refresh(t.Context()) != nil {
		t.Fatal("refresh failed")
	}
	agent, ok := run.harness.Catalog.Registry().Lookup("gemini")
	if !ok || agent.Name != "Fake Gemini" {
		t.Fatalf("the test registry was replaced: %+v", agent)
	}
}
