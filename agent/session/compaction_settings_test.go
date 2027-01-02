package session

import (
	"sync"
	"testing"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/types/setting"
)

func TestAgentChoiceWinsOverTheCompactionPage(t *testing.T) {
	cfg := &Config{}
	percent, keep := cfg.compactionChoice(nil, nil)
	cfg.Agents.Compaction = setting.Compaction{Percent: new(70), KeepTokens: new(setting.MinContextRetentionTokens)}
	if gotPercent, gotKeep := cfg.compactionChoice(nil, nil); gotPercent != 70 || gotKeep != setting.MinContextRetentionTokens {
		t.Fatalf("an agent without a choice compacts at %d and keeps %d", gotPercent, gotKeep)
	}
	if got, _ := cfg.compactionChoice(new(0), nil); got != turnloop.CompactionOff {
		t.Fatalf("an agent that never compacts got %d", got)
	}
	// Auto is a choice of the agent, not a missing one.
	if got, _ := cfg.compactionChoice(new(setting.AutomaticCompaction), nil); got != percent {
		t.Fatalf("an agent on Auto got %d, want %d", got, percent)
	}
	cfg.Agents.Compaction = setting.Compaction{}
	if gotPercent, gotKeep := cfg.compactionChoice(nil, nil); gotPercent != percent || gotKeep != keep {
		t.Fatal("removing the choice did not restore the default")
	}
}

// The saved writer reaches every connection, and an account can differ.
func TestCompactionWriterReachesEveryAccount(t *testing.T) {
	cfg := testConfig()
	ApplyWorkspaceAgentDefaults(cfg, setting.Agents{Compaction: setting.Compaction{Writer: setting.CompactionErrand}})
	if got := ConfigToSettings(cfg).Agents.Compaction.Writer; got != setting.CompactionErrand {
		t.Fatalf("the saved writer came back as %q", got)
	}
	p, err := cfg.providerForCategory(cfg.ActiveDefaultCategory())
	if err != nil {
		t.Fatal(err)
	}
	if p.CompactionMethod() != provider.CompactionErrandOnly || p.UsesNativeCompaction() {
		t.Fatalf("the connection compacts with %q", p.CompactionMethod())
	}
	main := cfg.ActiveDefaultCategory()
	account := cfg.Accounts[main.AccountID]
	for _, method := range []string{provider.CompactionProviderOnly, provider.CompactionProviderFirst} {
		account.Connection.Protocol = &provider.ProtocolSettings{Compaction: method}
		cfg.Accounts[main.AccountID] = account
		p, err = cfg.providerForCategory(main)
		if err != nil {
			t.Fatal(err)
		}
		if p.CompactionMethod() != method {
			t.Fatalf("the account's choice %q lost to %q", method, p.CompactionMethod())
		}
	}
}

// Errand writes /compact unless the person lets the writer decide.
func TestManualCompactionFollowsTheWriterWhenErrandIsNotAsked(t *testing.T) {
	for _, tc := range []struct{ manual, want string }{
		{"", "authority-errand-model"},
		{setting.CompactionManualAutomatic, "authority-main-model"},
	} {
		s, _ := compactableSession(t)
		var mu sync.Mutex
		var model string
		server := providersim.New(t)
		server.Respond(func(r providersim.Request) providersim.Turn {
			mu.Lock()
			model = r.Model
			mu.Unlock()
			return providersim.Text("<<<intent>>>\n- keep the request\n<<<work>>>\n- evidence retained\n<<<state>>>\n- clean\n<<<continuation>>>\n- None").WithoutUsage()
		})
		account := s.cfg.Accounts["account"]
		account.Connection.ProviderURL = server.BaseURL(providersim.Chat)
		s.cfg.Accounts["account"] = account
		s.cfg.Agents.Compaction = setting.Compaction{Writer: setting.CompactionNative, Manual: tc.manual}
		if result := s.HandleCompact(); result.Error != "" {
			t.Fatal(result.Error)
		}
		mu.Lock()
		if model != tc.want {
			t.Errorf("manual=%q: %s wrote the summary, want %s", tc.manual, model, tc.want)
		}
		mu.Unlock()
	}
}

func TestCompactionLimitsBelongToTheirSnapshot(t *testing.T) {
	policy := setting.Compaction{Percent: new(60), KeepTokens: new(9000)}
	app := setting.CloneApp(setting.App{Agents: setting.Agents{Compaction: policy}})
	runtime := CloneAgentsConfig(AgentsConfig{Compaction: policy})
	*app.Agents.Compaction.Percent = 0
	*runtime.Compaction.KeepTokens = 4000
	if *policy.Percent != 60 || *policy.KeepTokens != 9000 {
		t.Fatal("a snapshot changed the active compaction policy")
	}
}
