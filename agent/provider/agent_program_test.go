package provider

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// agentWith returns an agent account that uses the models of source.
func agentWith(t *testing.T, address string, source Account) *Provider {
	t.Helper()
	parsed, err := ParseAgentAddress(address)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Account = source.ID
	agent := Account{ID: "agent", ProviderID: "acp-agent", Label: "Agent", Connection: Template{
		Name: "Agent", APIStandard: AgentProtocolID, AuthType: AuthNone, ProviderURL: parsed.String(),
	}}
	manager := NewAccountManager(map[string]Account{agent.ID: agent, source.ID: source}, nil)
	p := &Provider{ID: agent.ProviderID}
	if err := agent.Connection.Apply(p); err != nil {
		t.Fatal(err)
	}
	if err := manager.Bind(p, agent.ID); err != nil {
		t.Fatal(err)
	}
	return p
}

func lender(protocol string) Account {
	return Account{ID: "lender", ProviderID: "custom", Label: "My proxy", APIKey: "secret-key", Connection: Template{
		Name: "Custom", APIStandard: protocol, AuthType: AuthProtocol, ProviderURL: "https://proxy.example/api/v1/",
		Headers: map[string]string{"X-Team": "one"},
	}}
}

func envOf(setup AgentSetup) map[string]string {
	env := make(map[string]string, len(setup.Env))
	for _, pair := range setup.Env {
		name, value, _ := strings.Cut(pair, "=")
		env[name] = value
	}
	return env
}

// Each agent that takes a Crude account gets the server, the key and the
// model for every wire protocol, and no file of it holds the key.
func TestAgentsGetTheModelsOfAnAccount(t *testing.T) {
	presets := DefaultTemplates()
	for id, program := range agentPrograms() {
		if _, ok := presets["acp-"+id]; !ok {
			t.Errorf("%s has no account preset", id)
		}
		for _, protocol := range []string{"openai", "openai-responses", "anthropic", "gemini", "ollama"} {
			p := agentWith(t, "acp:"+id, lender(protocol))
			setup, err := p.AgentSetup("luna-1", t.TempDir())
			if err != nil {
				t.Fatalf("%s with %s: %v", id, protocol, err)
			}
			all := strings.Join(append(slices.Clone(setup.Args), setup.Env...), "\n")
			for name, data := range setup.Files {
				if strings.Contains(string(data), "secret-key") {
					t.Errorf("%s with %s writes the key to %s", id, protocol, name)
				}
				all += string(data)
			}
			for _, want := range []string{"secret-key", "https://proxy.example", "luna-1"} {
				if !strings.Contains(all, want) {
					t.Errorf("%s with %s does not get %s: %s", id, protocol, want, all)
				}
			}
			if strings.Contains(all, "{{") || strings.Contains(all, "<no value>") {
				t.Errorf("%s with %s has an open value: %s", id, protocol, all)
			}
			if setup.AskMode != program.AskMode {
				t.Errorf("%s lost its ask mode", id)
			}
			if _, err := p.AgentSetup("", t.TempDir()); err == nil || !strings.Contains(err.Error(), "Select a model") {
				t.Errorf("%s without a model: %v", id, err)
			}
		}
	}
}

func TestAgentAccountAddresses(t *testing.T) {
	source := lender("openai")
	setup, err := agentWith(t, "acp:codex-acp", source).AgentSetup("luna-1", "")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Reviewer  string `json:"approvals_reviewer"`
		Providers map[string]struct {
			URL     string            `json:"base_url"`
			Headers map[string]string `json:"http_headers"`
		} `json:"model_providers"`
	}
	if err := json.Unmarshal([]byte(envOf(setup)["CODEX_CONFIG"]), &config); err != nil {
		t.Fatal(err)
	}
	// The part that every Codex gets and the part for the account are one
	// value.
	if got := config.Providers["crude"]; config.Reviewer != "user" || got.URL != "https://proxy.example/api/v1" || got.Headers["X-Team"] != "one" {
		t.Fatalf("config = %+v", config)
	}
	goose, err := agentWith(t, "acp:goose", source).AgentSetup("luna-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if env := envOf(goose); env["OPENAI_HOST"] != "https://proxy.example" || env["OPENAI_BASE_PATH"] != "api/v1/chat/completions" {
		t.Fatalf("env = %v", env)
	}
	// A server at the root of its host, with no version in its address.
	source.Connection.ProviderURL = "https://proxy.example"
	goose, err = agentWith(t, "acp:goose", source).AgentSetup("luna-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, set := envOf(goose)["OPENAI_BASE_PATH"]; set {
		t.Fatal("an empty value was set")
	}
	qwen, err := agentWith(t, "acp:qwen-code", source).AgentSetup("luna-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if envOf(qwen)["OPENAI_BASE_URL"] != "https://proxy.example/v1" {
		t.Fatalf("env = %v", qwen.Env)
	}
}

// A person's own program gets the account's values where its env says.
func TestOwnAgentProgramGetsTheModelsOfAnAccount(t *testing.T) {
	address := AgentAddress{Command: "my-agent", Env: map[string]string{"KEY": "{{.Key}}", "URL": "{{.V1}}", "MODEL": "{{.Model}}", "MODE": "fast"}}
	setup, err := agentWith(t, address.String(), lender("openai")).AgentSetup("luna-1", "")
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(setup)
	if env["KEY"] != "secret-key" || env["URL"] != "https://proxy.example/api/v1" || env["MODEL"] != "luna-1" || env["MODE"] != "fast" {
		t.Fatalf("env = %v", env)
	}
	address.Env = map[string]string{"KEY": "my-secret{{.Nothing}}"}
	_, err = agentWith(t, address.String(), lender("openai")).AgentSetup("luna-1", "")
	if err == nil || strings.Contains(err.Error(), "my-secret") {
		t.Fatalf("err = %v", err)
	}
}

func TestAgentAccountThatCannotLendModels(t *testing.T) {
	signedIn := lender("codex")
	signedIn.APIKey, signedIn.OAuth, signedIn.Connection.AuthType = "", &OAuthCredentials{AccessToken: "token"}, AuthChatGPT
	if signedIn.LendsModels() {
		t.Fatal("a browser sign-in was lent to an agent")
	}
	if _, err := agentWith(t, "acp:codex-acp", signedIn).AgentModels(); err == nil || !strings.Contains(err.Error(), "My proxy") {
		t.Fatalf("err = %v", err)
	}
	gone := agentWith(t, "acp:codex-acp", lender("openai"))
	gone.BaseURL = "acp:codex-acp?account=other"
	if _, err := gone.AgentModels(); err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("err = %v", err)
	}
	own := agentWith(t, "acp:codex-acp", lender("openai"))
	own.BaseURL = "acp:codex-acp"
	if source, err := own.AgentModels(); source != nil || err != nil {
		t.Fatalf("source = %v, err = %v", source, err)
	}
}

func TestAgentAddressNamesTheModelAccount(t *testing.T) {
	for _, raw := range []string{"acp:claude-acp?account=abc", "acp:command?account=abc&path=my-agent"} {
		address, err := ParseAgentAddress(raw)
		if err != nil || address.Account != "abc" || address.String() != raw {
			t.Fatalf("%s = %+v %q %v", raw, address, address.String(), err)
		}
		own := address
		own.Account = ""
		if own.ID() != address.ID() {
			t.Fatal("another model account changed the agent's identity")
		}
	}
	if _, err := ParseAgentAddress("acp:claude-acp?env=A=b"); err == nil {
		t.Fatal("a registry agent took an env value")
	}
}
