package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/types/accounting"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
)

func TestControlAccountUsageSharesSavedRead(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/backend-api/wham/usage" || r.Method != "GET" {
			t.Error("unexpected route")
			w.WriteHeader(404)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer private-good":
			fmt.Fprint(w, `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":42,"limit_window_seconds":18000,"reset_after_seconds":600}},"credits":{"balance":"14.1","has_credits":true},"rate_limit_reset_credits":{"available_count":0},"email":"private@example.test"}`)
		case "Bearer private-refused":
			http.Error(w, "private-body", http.StatusForbidden)
		case "Bearer private-broken":
			fmt.Fprint(w, `{"email":"private@example.test"}`)
		default:
			t.Error("wrong credential")
			w.WriteHeader(401)
		}
	}))
	defer server.Close()
	accounts := map[string]provider.Account{}
	for _, id := range []string{"good", "refused", "broken"} {
		conn := provider.DefaultTemplates()["chatgpt"]
		conn.ProviderURL = server.URL + "/backend-api/codex"
		accounts[id] = provider.Account{ID: id, ProviderID: "chatgpt", Label: "Team " + id, Connection: conn, OAuth: &provider.OAuthCredentials{AccessToken: "private-" + id, AccountID: "private-id", ExpiresAt: time.Now().Add(time.Hour).Unix()}}
	}
	accounts["unknown"] = provider.Account{ID: "unknown", ProviderID: "custom", Label: "private@example.test", APIKey: "private-key", Connection: provider.Template{Name: "Custom", APIStandard: "openai", ProviderURL: server.URL + "/v1", AuthType: provider.AuthProtocol}}
	accounts["program"] = provider.Account{ID: "program", ProviderID: "acp-kimi-code", Label: "Kimi", Connection: provider.DefaultTemplates()["acp-kimi-code"]}
	cfg := &session.Config{Accounts: accounts, AccountManager: provider.NewAccountManager(accounts, nil)}
	home := t.TempDir()
	runtime, err := New(func(root string) (*workspace.Workspace, error) {
		w := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
		w.SetAppDefaults(setting.App{Accounts: accounts, UI: setting.UI{ShowUsageRing: new(false)}})
		w.SetBackendConfig(cfg, home)
		return w, nil
	}, filepath.Join(home, "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	c := controlWireClient(t, runtime, "usage-reader")
	ctx := t.Context()
	var attached coreprotocol.AttachResult
	if err := c.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attached); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, attached.WorkspaceID, coreprotocol.ControlClientRegister, &coreprotocol.ControlClientGrant{Effects: []control.Effect{control.Read}}, nil); err != nil {
		t.Fatal(err)
	}
	type row struct {
		ID                     string `json:"account_id"`
		Name, Service, Problem string
		Usage                  *accounting.PlanUsage
	}
	query := func(id, args string) []row {
		t.Helper()
		req := control.Request{ID: id, CommandID: "accounts.usage", Input: json.RawMessage(args)}
		var result control.Result
		if _, err := c.CallWith(ctx, attached.WorkspaceID, coreprotocol.ControlExecute, &req, &result, coreclient.CallOptions{ID: id}); err != nil {
			t.Fatal(err)
		}
		if result.State != control.Committed || result.Fault != nil {
			t.Fatalf("usage unavailable: %+v", result.Fault)
		}
		for _, s := range []string{"private-", "@example.test", server.URL, "offers"} {
			if strings.Contains(string(result.Output), s) {
				t.Fatal("account data escaped")
			}
		}
		var out struct{ Accounts []row }
		if err := json.Unmarshal(result.Output, &out); err != nil {
			t.Fatal(err)
		}
		return out.Accounts
	}
	one := query("only", `{"account_ids":["good"]}`)
	if len(one) != 1 || one[0].ID != "good" || one[0].Name != "Team good" || one[0].Service == "" || one[0].Usage == nil || one[0].Usage.Plan != "plus" || one[0].Usage.ReadAt.IsZero() || len(one[0].Usage.Windows) != 1 || one[0].Usage.Windows[0].UsedPercent != 42 || one[0].Usage.Windows[0].ResetsAt.IsZero() || one[0].Usage.Credits == nil || one[0].Usage.Credits.Balance != "14.1" || calls.Load() != 1 {
		t.Fatal("single account did not return plan and window")
	}
	var ui coreprotocol.AccountPlanUsageResult
	if err := c.Call(ctx, attached.WorkspaceID, coreprotocol.AccountPlanUsage, &coreprotocol.AccountPlanUsageRequest{AccountID: "good", Read: accounting.PlanDetails}, &ui); err != nil || !ui.Usage.ReadAt.Equal(one[0].Usage.ReadAt) {
		t.Fatalf("settings missed shared reading: %v", err)
	}
	for _, id := range []string{"all", "repeat"} {
		rows := query(id, `{}`)
		if len(rows) != 5 || calls.Load() != 3 {
			t.Fatalf("rows=%d reads=%d", len(rows), calls.Load())
		}
		for _, r := range rows {
			if r.ID != "good" && (r.Problem == "" || r.Usage != nil) {
				t.Errorf("no definite problem for %s", r.ID)
			}
		}
	}
	for i, raw := range []string{`{"account_ids":null}`, `{"account_ids":[]}`, `{"account_ids":["good","good"]}`, `{"account_ids":[" "]}`, `{"unknown":true}`} {
		id := fmt.Sprintf("bad-%d", i)
		req := control.Request{ID: id, CommandID: "accounts.usage", Input: json.RawMessage(raw)}
		var result control.Result
		if _, err := c.CallWith(ctx, attached.WorkspaceID, coreprotocol.ControlExecute, &req, &result, coreclient.CallOptions{ID: id}); err == nil && result.Fault == nil {
			t.Errorf("ambiguous filter %s accepted", raw)
		}
	}
	missing := query("missing", `{"account_ids":["missing"]}`)
	if len(missing) != 1 || missing[0].Problem == "" || calls.Load() != 3 {
		t.Error("unknown ID did not fail closed")
	}
	// Read the same pushed meter over both the control and Settings wires.
	p, err := cfg.ConnectionProvider("program")
	if err != nil {
		t.Fatal(err)
	}
	var probes atomic.Int32
	p.BindProgramPlan(provider.ProgramPlan{Quota: func(context.Context) (accounting.PlanUsage, error) {
		probes.Add(1)
		return accounting.PlanUsage{ReadAt: time.Now(), Meters: []accounting.PlanMeter{{Name: "Credits", Unit: "USD", Remaining: "0.00", UsedPercent: new(100.0)}}}, nil
	}})
	program := query("live", `{"account_ids":["program"]}`)
	if len(program) != 1 || program[0].Usage == nil || len(program[0].Usage.Meters) != 1 || program[0].Usage.Meters[0].Remaining != "0.00" {
		t.Fatal("control lost zero balance")
	}
	var snapshot coreprotocol.AccountPlanUsageResult
	if err := c.Call(ctx, attached.WorkspaceID, coreprotocol.AccountPlanUsage, &coreprotocol.AccountPlanUsageRequest{AccountID: "program", Read: accounting.PlanDetails}, &snapshot); err != nil || len(snapshot.Usage.Meters) != 1 || snapshot.Usage.Meters[0].UsedPercent == nil || *snapshot.Usage.Meters[0].UsedPercent != 100 || probes.Load() != 1 {
		t.Fatalf("Settings lost or repeated the meter read: %v", err)
	}

}
