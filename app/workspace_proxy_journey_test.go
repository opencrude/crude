package app

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/internal/network"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/projectstore"
)

// proxyFixture answers every model list and remembers who signed in.
type proxyFixture struct {
	*httptest.Server
	calls atomic.Int32
	user  atomic.Value
}

func newProxyFixture(t *testing.T, name string) *proxyFixture {
	t.Helper()
	fixture := &proxyFixture{}
	fixture.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.calls.Add(1)
		fixture.user.Store(r.Header.Get("Proxy-Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":[{"id":%q}]}`, name)
	}))
	t.Cleanup(fixture.Close)
	return fixture
}

// Two workspaces of one core use one account through different proxies, over
// the real settings owner, disk and framed RPC. The account's server does not
// exist, so a request that goes around a proxy fails.
func TestEachWorkspaceUsesItsOwnProxy(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	before := network.Current()
	defer func() { _ = network.ConfigureDefault(before) }()
	application, first, second := newProxyFixture(t, "application"), newProxyFixture(t, "first"), newProxyFixture(t, "second")

	agents := session.DefaultAgentsConfig()
	policy := network.DefaultSettings()
	policy.SetProxy(network.Proxy{Mode: network.ProxyModeCustom, URL: application.URL})
	account := provider.Account{ID: "fixture", Label: "Fixture", ProviderID: "openai", APIKey: "key", Connection: provider.Template{Name: "Fixture", ProviderURL: "http://models.invalid/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	if err := SaveFileConfig(FileConfig{Agents: &agents, Network: &policy, Accounts: map[string]provider.Account{"fixture": account}, LocalHistory: &setting.LocalHistory{Enabled: "off"}}); err != nil {
		t.Fatal(err)
	}
	roots := []string{t.TempDir(), t.TempDir()}
	start := func() (*core.Runtime, *coreclient.Client, []string) {
		a, err := New(Opts{FC: LoadFileConfig()})
		if err != nil {
			t.Fatal(err)
		}
		runtime, err := core.New(func(path string) (*workspace.Workspace, error) { return a.newWorkspace(path, &appLogger{}) }, filepath.Join(t.TempDir(), "receipts.db"))
		if err != nil {
			t.Fatal(err)
		}
		server, carrier := net.Pipe()
		go func() { _ = core.ServeConnection(t.Context(), runtime, server) }()
		client, err := coreclient.Dial(t.Context(), coreclient.SingleCarrier(carrier), "workspace-proxy")
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, root := range roots {
			var attached coreprotocol.AttachResult
			if err := client.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, attached.WorkspaceID)
		}
		return runtime, client, ids
	}
	runtime, client, ids := start()
	defer func() { _ = client.Close(); _ = runtime.Close() }()

	save := func(id string, edits ...setting.Edit) error {
		return client.Call(t.Context(), id, coreprotocol.WorkspaceOverridesSet, &coreprotocol.WorkspacePreferencesRequest{Edits: edits}, &coreprotocol.WorkspacePreferencesResult{})
	}
	edit := func(field string, value any) setting.Edit {
		raw, _ := json.Marshal(value)
		return setting.Edit{Path: []string{"network", field}, After: raw}
	}
	model := func(id string) string {
		t.Helper()
		var out coreprotocol.AccountModelsResult
		if err := client.Call(t.Context(), id, coreprotocol.AccountModels, &coreprotocol.AccountModelsRequest{AccountID: "fixture"}, &out); err != nil {
			return "failed: " + err.Error()
		}
		if len(out.Models) == 0 {
			return "none"
		}
		return out.Models[0].ID
	}
	expect := func(want ...string) {
		t.Helper()
		for i, id := range ids {
			if got := model(id); got != want[i] {
				t.Fatalf("workspace %d reached the account through %q, want %q", i, got, want[i])
			}
		}
	}
	withPassword := func(address string) string {
		return strings.Replace(address, "http://", "http://person:private-word@", 1)
	}

	expect("application", "application")
	if err := save(ids[0], edit("proxy_mode", network.ProxyModeCustom), edit("proxy_url", withPassword(first.URL)), edit("no_proxy", "")); err != nil {
		t.Fatal(err)
	}
	if err := save(ids[1], edit("proxy_mode", network.ProxyModeCustom), edit("proxy_url", second.URL)); err != nil {
		t.Fatal(err)
	}
	expect("first", "second")

	// A shell sees where the proxy is, never its password.
	var fetched coreprotocol.SettingsFetchResult
	if err := client.Call(t.Context(), ids[0], coreprotocol.SettingsFetch, &coreprotocol.Empty{}, &fetched); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(fetched)
	if strings.Contains(string(raw), "private-word") {
		t.Fatal("the proxy password reached the shell")
	}
	shown := setting.StoredWorkspaceProxy(fetched.Overrides)
	address, err := network.ParseProxyAddress(shown.URL)
	if err != nil || address.User != "person" || address.Password != setting.StoredSecret || "http://"+address.Host != first.URL {
		t.Fatalf("the shell cannot show the proxy: %+v %v", address, err)
	}
	// Saving what the shell shows keeps the password, but only for its server.
	if err := save(ids[0], edit("proxy_url", shown.URL)); err != nil {
		t.Fatal(err)
	}
	expect("first", "second")
	if got, _ := first.user.Load().(string); !strings.HasPrefix(got, "Basic ") || strings.Contains(got, setting.StoredSecret) {
		t.Fatalf("the proxy got the sign-in %q", got)
	}
	address.Host = "other.example:1"
	if err := save(ids[0], edit("proxy_url", address.String())); err == nil {
		t.Fatal("a stored password went to another server")
	}
	// A workspace has no say in certificates or remote access.
	for _, field := range []string{"ca_file", "trusted_certificate_host", "remote_access_enabled"} {
		if err := save(ids[0], edit(field, "x")); err == nil {
			t.Fatalf("a workspace changed %s", field)
		}
	}

	// Commands of the workspace's agents and terminals follow it too.
	for _, w := range runtime.Workspaces() {
		want := map[string]string{projectstore.CanonicalPath(roots[0]): withPassword(first.URL), projectstore.CanonicalPath(roots[1]): second.URL}[projectstore.CanonicalPath(w.RootPath)]
		if !slices.Contains(w.Route().Environ(), "HTTPS_PROXY="+want) {
			t.Fatalf("programs of %s do not use %s", w.RootPath, want)
		}
	}

	// The choice survives a restart, and an unreachable proxy never falls back.
	_ = client.Close()
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	runtime, client, ids = start()
	expect("first", "second")
	calls := application.calls.Load() + second.calls.Load()
	if err := save(ids[0], edit("proxy_url", "http://127.0.0.1:1")); err != nil {
		t.Fatal(err)
	}
	if got := model(ids[0]); !strings.HasPrefix(got, "failed") && got != "none" || application.calls.Load()+second.calls.Load() != calls {
		t.Fatalf("an unreachable proxy fell back: %s", got)
	}

	// Back to the application's proxy, also when that changes.
	if err := save(ids[0], setting.Edit{Path: []string{"network", "proxy_mode"}}); err != nil {
		t.Fatal(err)
	}
	expect("application", "second")
	var result coreprotocol.ProxyCheckResult
	if err := client.Call(t.Context(), ids[0], coreprotocol.ProxyCheck, &coreprotocol.ProxyCheckRequest{Scope: setting.ScopeWorkspace, Proxy: &network.Proxy{Mode: network.ProxyModeCustom, URL: "http://127.0.0.1:1"}}, &result); !strings.Contains(usertext.Reason(err), "No proxy answers at 127.0.0.1:1") {
		t.Fatalf("the test of a dead proxy said: %v", err)
	}
}
