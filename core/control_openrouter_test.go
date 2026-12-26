package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
)

func TestControlGatewayOpenRouterRules(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	const (
		accountID = "official"
		model     = "author/chat:free"
		neighbor  = "author/other"
	)
	account := provider.Account{
		ID: accountID, ProviderID: "custom", Label: "Team Router", APIKey: "fixture-private-api-key",
		OAuth: &provider.OAuthCredentials{AccessToken: "fixture-private-access-token", RefreshToken: "fixture-private-refresh-token"},
		Connection: provider.Template{
			Name: "Team Router", AuthType: provider.AuthProtocol, APIStandard: "openai-responses", ProviderURL: "https://eu.openrouter.ai/api/v1",
			Headers: map[string]string{"X-Private": "fixture-private-header-value"}, ExtraBody: map[string]any{"fixture_extra": "fixture-private-body-value"},
		},
	}
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-private-key" {
			t.Errorf("incorrect directory method or auth")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/v1/providers":
			fmt.Fprint(w, `{"data":[{"slug":"new-studio"}]}`)
		case "/v1/models/author/chat:free/endpoints":
			fmt.Fprint(w, `{"data":{"id":"author/chat:free","endpoints":[{"tag":"new-studio/eu","pricing":{"prompt":"0","completion":"0"},"uptime_last_5m":98}]}}`)
		default:
			http.Error(w, "fixture-private-http-body", http.StatusBadGateway)
		}
	}))
	defer server.Close()
	preset := provider.DefaultTemplates()["openrouter"]
	preset.APIStandard, preset.ProviderURL = "anthropic", server.URL+"/v1"
	stored := setting.App{Accounts: map[string]provider.Account{
		accountID:   account,
		"preset":    {ID: "preset", ProviderID: "openrouter", Label: "Preset", APIKey: "fixture-private-key", Connection: preset},
		"unrelated": {ID: "unrelated", ProviderID: "custom", Label: "Unrelated", Connection: provider.Template{APIStandard: "openai", ProviderURL: "https://openrouter.ai.example.test/api/v1"}},
	}}
	var commits atomic.Int32
	runtime, err := New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
		ws.SetAppDefaults(stored)
		ws.OnAppAccountCommit = func(change setting.AccountChange) (setting.App, error) {
			commits.Add(1)
			if change.Before == nil || change.After == nil || change.ID != accountID || !reflect.DeepEqual(stored.Accounts[accountID], *change.Before) {
				return setting.App{}, fmt.Errorf("incorrect account change")
			}
			after := *change.After
			after.Connection.OpenRouter = nil
			if !reflect.DeepEqual(after, account) {
				return setting.App{}, fmt.Errorf("account save changed a connection field")
			}
			stored.Accounts[accountID] = *change.After
			return setting.CloneApp(stored), nil
		}
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })

	ctx := t.Context()
	root := t.TempDir()
	connect := func(name string, effects ...control.Effect) (*coreclient.Client, string) {
		t.Helper()
		c := controlWireClient(t, runtime, name)
		var attached coreprotocol.AttachResult
		if err := c.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
			t.Fatal(err)
		}
		if err := c.Call(ctx, attached.WorkspaceID, coreprotocol.ControlClientRegister, &coreprotocol.ControlClientGrant{Effects: effects}, nil); err != nil {
			t.Fatal(err)
		}
		return c, attached.WorkspaceID
	}
	client, wsID := connect("routing-editor", control.Read, control.Write, control.Delete)
	readOnly, _ := connect("routing-reader", control.Read)
	next := 0
	execute := func(c *coreclient.Client, cmd, resource string, arguments any) (control.Result, error) {
		t.Helper()
		next++
		id := fmt.Sprintf("routing-%d", next)
		raw, err := json.Marshal(arguments)
		if err != nil {
			t.Fatal(err)
		}
		request := control.Request{ID: id, CommandID: cmd, Target: control.Target{ResourceID: resource}, Input: raw}
		var out control.Result
		_, err = c.CallWith(ctx, wsID, coreprotocol.ControlExecute, &request, &out, coreclient.CallOptions{ID: id})
		for _, private := range []string{"fixture-private-", "eu.openrouter.ai", "X-Private", "fixture_extra"} {
			if strings.Contains(string(out.Output), private) || out.Fault != nil && strings.Contains(out.Fault.Message, private) {
				t.Fatalf("%s exposed private connection data", cmd)
			}
		}
		return out, err
	}
	success := func(c *coreclient.Client, cmd string, arguments any, view any) {
		t.Helper()
		out, err := execute(c, cmd, "", arguments)
		if err != nil || out.State != control.Committed || out.Fault != nil {
			t.Fatalf("%s = %+v, %v", cmd, out, err)
		}
		if err := json.Unmarshal(out.Output, view); err != nil {
			t.Fatal(err)
		}
	}
	fail := func(c *coreclient.Client, cmd, resource string, arguments any, want control.FaultCode) {
		t.Helper()
		out, err := execute(c, cmd, resource, arguments)
		if err != nil || out.State != control.Failed || out.Fault == nil || out.Fault.Code != want {
			t.Fatalf("%s = %+v, %v, want %s", cmd, out, err, want)
		}
	}

	var catalog coreprotocol.ControlDescriptors
	if err := client.Call(ctx, wsID, coreprotocol.ControlDescribe, &coreprotocol.ControlDescribeRequest{Query: "openrouter.save_rule"}, &catalog); err != nil {
		t.Fatal(err)
	}
	save := slices.IndexFunc(catalog, func(d control.Descriptor) bool { return d.ID == "openrouter.save_rule" })
	if save < 0 || catalog[save].Effect != control.Write || catalog[save].Validate() != nil {
		t.Fatalf("OpenRouter save discovery: %+v", catalog)
	}
	var schema struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(catalog[save].Input.Document, &schema); err != nil || !slices.Equal(schema.Required, []string{"id", "expected_revision", "rule"}) || len(schema.Properties) != 4 {
		t.Fatalf("OpenRouter save schema: %s (%v)", catalog[save].Input.Document, err)
	}
	var ruleSchema map[string]any
	if err := json.Unmarshal(schema.Properties["rule"], &ruleSchema); err != nil {
		t.Fatal(err)
	}
	wantRule := control.StructSchema(reflect.TypeFor[provider.OpenRouterRule]())
	if !reflect.DeepEqual(ruleSchema["properties"], wantRule["properties"]) || ruleSchema["additionalProperties"] != false {
		t.Fatalf("OpenRouter save schema does not match the rule: %s", schema.Properties["rule"])
	}

	// The general account list names accounts and connection types, and no
	// credential.
	var raw json.RawMessage
	success(readOnly, "accounts.list", map[string]any{}, &raw)
	var inventory controlAccountList
	if err := json.Unmarshal(raw, &inventory); err != nil || len(inventory.Accounts) < 2 || len(inventory.Connections) == 0 {
		t.Fatalf("accounts.list = %s (%v)", raw, err)
	}
	if i := slices.IndexFunc(inventory.Accounts, func(a controlAccount) bool { return a.ID == accountID }); i < 0 || inventory.Accounts[i].Name != account.Label || !inventory.Accounts[i].HasCredentials {
		t.Fatalf("accounts.list omitted the account: %s", raw)
	}
	if account.APIKey == "" || strings.Contains(string(raw), account.APIKey) {
		t.Fatalf("accounts.list leaked a key or the fixture has none")
	}

	var list openRouterAccountList
	success(readOnly, "openrouter.inspect", map[string]any{}, &list)
	if len(list.Accounts) != 2 || list.Accounts[0].ID != accountID || list.Accounts[0].Label != account.Label || list.Accounts[1].ID != "preset" || list.Accounts[0].Revision == "" {
		t.Fatalf("eligible accounts = %+v", list.Accounts)
	}
	revision := list.Accounts[0].Revision
	if len(list.Providers) != 0 {
		t.Fatal("account overview included an unsolicited provider directory")
	}
	var directory openRouterAccountRules
	success(readOnly, "openrouter.inspect", map[string]any{"id": "preset", "providers": true}, &directory)
	if !slices.Equal(directory.Providers, []string{"new-studio"}) || reads.Load() != 1 {
		t.Fatalf("control did not read the selected gateway: %d requests, %d suggestions", reads.Load(), len(directory.Providers))
	}
	var endpoints openRouterAccountRules
	success(readOnly, "openrouter.inspect", map[string]any{"id": "preset", "providers": true, "model": model}, &endpoints)
	if len(endpoints.Endpoints) != 1 || endpoints.Endpoints[0].Tag != "new-studio/eu" || *endpoints.Endpoints[0].Input != 0 || *endpoints.Endpoints[0].Uptime != 98 {
		t.Fatalf("missing endpoint data: %+v", endpoints)
	}
	var catalogResult coreprotocol.AccountModelsResult
	if err := client.Call(ctx, wsID, coreprotocol.AccountModels, &coreprotocol.AccountModelsRequest{AccountID: "preset", OpenRouterModel: new(model)}, &catalogResult); err != nil ||
		!reflect.DeepEqual(&endpoints.OpenRouterDirectory, catalogResult.Directory) || reads.Load() != 2 {
		t.Fatalf("Settings and control did not share the directory: %+v, %v, %d requests", catalogResult, err, reads.Load())
	}
	var unavailable openRouterAccountRules
	success(readOnly, "openrouter.inspect", map[string]any{"id": "preset", "providers": true, "model": "another/model"}, &unavailable)
	if unavailable.DirectoryError == "" || unavailable.Revision == "" || len(unavailable.Providers) != 0 {
		t.Fatalf("directory error hid the account or showed unrelated providers: %+v", unavailable)
	}
	defaultArgs := map[string]any{"id": accountID, "expected_revision": revision, "rule": map[string]any{"only": []string{"groq", "together"}, "allow_fallbacks": false}}
	fail(readOnly, "openrouter.save_rule", "", defaultArgs, control.Denied)
	fail(client, "openrouter.save_rule", "preset", defaultArgs, control.Invalid)
	fail(client, "openrouter.inspect", "", map[string]any{"id": "unrelated"}, control.Unavailable)
	fail(client, "openrouter.save_rule", "", map[string]any{"id": accountID, "rule": map[string]any{"zdr": true}}, control.Invalid)
	fail(client, "openrouter.save_rule", "", map[string]any{"id": accountID, "model": nil, "expected_revision": revision, "rule": map[string]any{"zdr": true}}, control.Invalid)
	fail(client, "openrouter.save_rule", "", map[string]any{"id": accountID, "expected_revision": revision, "rule": map[string]any{"max_input_price": -1}}, control.Invalid)
	fail(client, "openrouter.save_rule", "", map[string]any{"id": accountID, "expected_revision": revision, "rule": map[string]any{"api_key": "do-not-accept"}}, control.Invalid)
	if out, err := execute(client, "settings.set", "", map[string]any{
		"scope": "application", "path": "accounts.official.connection.openrouter.default.zdr", "value": true,
	}); err == nil && (out.Fault == nil || out.Fault.Code != control.Denied) {
		t.Fatalf("ordinary settings bypassed the account owner: %+v", out)
	}
	if commits.Load() != 0 {
		t.Fatal("a rejected request reached the account save owner")
	}

	var saved openRouterAccountRules
	success(client, "openrouter.save_rule", defaultArgs, &saved)
	if saved.Default == nil || saved.Default.AllowFallbacks == nil || *saved.Default.AllowFallbacks || saved.Revision == revision {
		t.Fatalf("default rule was not saved: %+v", saved)
	}
	fail(client, "openrouter.save_rule", "", defaultArgs, control.Stale)
	modelArgs := map[string]any{"id": accountID, "model": model, "expected_revision": saved.Revision, "rule": map[string]any{
		"only": []string{"groq"}, "zdr": true, "sort": "price", "sort_partition": "none",
		"preferred_max_latency": map[string]float64{"p90": 1.5, "p99": 3},
	}}
	saved = openRouterAccountRules{}
	success(client, "openrouter.save_rule", modelArgs, &saved)
	modelArgs["model"], modelArgs["expected_revision"], modelArgs["rule"] = neighbor, saved.Revision, map[string]any{"only": []string{"together"}}
	saved = openRouterAccountRules{}
	success(client, "openrouter.save_rule", modelArgs, &saved)
	var all, exact, other openRouterAccountRules
	success(client, "openrouter.inspect", map[string]any{"id": accountID}, &all)
	success(client, "openrouter.inspect", map[string]any{"id": accountID, "model": model}, &exact)
	success(client, "openrouter.inspect", map[string]any{"id": accountID, "model": "author/chat"}, &other)
	if len(all.Models) != 2 || exact.Model != model || len(exact.Models) != 1 || !exact.Models[model].ZDR ||
		exact.Effective == nil || !exact.Effective.ZDR || !slices.Equal(exact.Effective.Only, []string{"groq"}) ||
		exact.Effective.SortPartition != "none" || exact.Effective.MaxLatency["p90"] != 1.5 || exact.Effective.MaxLatency["p99"] != 3 ||
		exact.Effective.AllowFallbacks == nil || *exact.Effective.AllowFallbacks {
		t.Fatalf("exact model rule or effective result incorrect: %+v", exact)
	}
	if len(other.Models) != 0 || other.Effective == nil || other.Effective.ZDR || !slices.Equal(other.Effective.Only, []string{"groq", "together"}) {
		t.Fatalf("model without the suffix must use the default: %+v", other)
	}

	remove := map[string]any{"id": accountID, "model": model, "expected_revision": exact.Revision}
	fail(readOnly, "openrouter.remove_rule", "", remove, control.Denied)
	var removed openRouterAccountRules
	success(client, "openrouter.remove_rule", remove, &removed)
	if removed.Effective == nil || removed.Effective.ZDR || !slices.Equal(removed.Effective.Only, []string{"groq", "together"}) || removed.Default == nil {
		t.Fatalf("removing model did not expose inherited default: %+v", removed)
	}
	fail(client, "openrouter.remove_rule", "", remove, control.Stale)
	delete(remove, "model")
	remove["expected_revision"] = removed.Revision
	success(client, "openrouter.remove_rule", remove, new(openRouterAccountRules))
	all = openRouterAccountRules{}
	success(client, "openrouter.inspect", map[string]any{"id": accountID}, &all)
	if all.Default != nil || len(all.Models) != 1 || !slices.Equal(all.Models[neighbor].Only, []string{"together"}) || commits.Load() != 5 {
		t.Fatalf("removing default changed its neighbor: %+v; commits = %d", all, commits.Load())
	}
}
