package core

import (
	"encoding/json"
	"fmt"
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
	stored := setting.App{Accounts: map[string]provider.Account{
		accountID:   account,
		"preset":    {ID: "preset", ProviderID: "openrouter", Label: "Preset", Connection: provider.Template{APIStandard: "anthropic", ProviderURL: "https://router.example.test/v1"}},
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

	var list openRouterAccountList
	success(readOnly, "openrouter.inspect", map[string]any{}, &list)
	if len(list.Accounts) != 2 || list.Accounts[0].ID != accountID || list.Accounts[0].Label != account.Label || list.Accounts[1].ID != "preset" || list.Accounts[0].Revision == "" {
		t.Fatalf("eligible accounts = %+v", list.Accounts)
	}
	revision := list.Accounts[0].Revision
	if len(list.Providers) != 0 {
		t.Fatal("account overview included an unsolicited provider directory")
	}
	var directory openRouterAccountList
	success(readOnly, "openrouter.inspect", map[string]any{"providers": true}, &directory)
	if !slices.Equal(directory.Providers, provider.OpenRouterProviders()) || !slices.Contains(directory.Providers, "openai") {
		t.Fatal("control did not return the Settings provider suggestions")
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
