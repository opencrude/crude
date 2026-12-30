package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/internal/network"
	"crude/types/accounting"
)

func TestAccountUsageCatalog(t *testing.T) {
	for _, id := range []string{"openrouter", "deepseek", "ollama-cloud", "minimax", "chatgpt", "acp-kimi-code"} {
		if !PlanUsageSupported(DefaultTemplates()[id]) {
			t.Errorf("no usage for %s", id)
		}
	}
	for _, base := range []string{"https://api.moonshot.ai/v1", "https://api.moonshot.cn/v1"} {
		if !PlanUsageSupported(Template{APIStandard: "openai", AuthType: AuthProtocol, ProviderURL: base}) {
			t.Error(base)
		}
	}
	for _, base := range []string{"https://openrouter.ai.example/api/v1", "https://api.deepseek.com/proxy/v1", "http://api.deepseek.com/v1", "https://api.deepseek.com/v1?key=x", "https://other@api.deepseek.com/v1"} {
		if PlanUsageSupported(Template{APIStandard: "openai", AuthType: AuthProtocol, ProviderURL: base}) {
			t.Error("unsafe endpoint:", base)
		}
	}
}

// Sources for the wire fixtures:
// https://openrouter.ai/docs/api/api-reference/api-keys/get-current-api-key
// https://openrouter.ai/docs/api/api-reference/credits/get-remaining-credits
// https://api-docs.deepseek.com/api/get-user-balance
// https://platform.kimi.ai/docs/api/balance and https://platform.kimi.com/docs/api/balance
// https://docs.ollama.com/api/balance and https://docs.ollama.com/api/cloud-usage
// https://platform.minimax.io/docs/m-plan/usage-rules
func TestAccountUsageDecoders(t *testing.T) {
	for _, tc := range []struct {
		base                   string
		index                  int
		body, name, unit, left string
		count                  int
	}{
		{"https://openrouter.ai/api/v1", 0, `{"data":{"usage":2,"limit":10,"limit_remaining":8,"limit_reset":"daily","budgets":[{"scope":"member","spend_usd":0,"limit_usd":2,"remaining_usd":2,"resets_at":"2027-01-02T00:00:00Z"}]}}`, "Key total", "USD", "", 3},
		{"https://openrouter.ai/api/v1", 1, `{"data":{"total_credits":0.3,"total_usage":0.1,"grant_credits":3,"grant_usage":1}}`, "Account", "USD", "0.2", 2},
		{"https://api.deepseek.com/v1", 0, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"10.00"},{"currency":"USD","total_balance":"0.00"}]}`, "Balance", "CNY", "10.00", 2},
		{"https://api.moonshot.cn/v1", 0, `{"status":true,"code":0,"data":{"available_balance":49.58894}}`, "Balance", "CNY", "49.58894", 1},
		{"https://api.moonshot.ai/v1", 0, `{"data":{"available_balance":0}}`, "Balance", "USD", "0", 1},
		{"https://ollama.com/api", 0, `{"included":{"balance_usd":72.5,"allowance_usd":100,"period":{"until":"2027-01-01T00:00:00Z"}},"purchased":{"balance_usd":25}}`, "Included", "USD", "72.5", 2},
		{"https://ollama.com/api", 0, `{"included":{"session":{"remaining_percent":75},"weekly":{"remaining_percent":40}}}`, "Session", "", "", 2},
		{"https://ollama.com/api", 1, `{"range":"24h","totals":{"usage_usd":0.01718}}`, "Usage", "USD", "", 1},
		{"https://api.minimax.io/v1", 0, `{"model_remains":[{"current_interval_used_percent":"8%","end_time":1796731215319,"current_weekly_used_percent":"19%","weekly_end_time":1797274352477}],"base_resp":{"status_code":0}}`, "5 hours", "", "", 2},
	} {
		endpoint := planServices[tc.base].Resources[tc.index]
		now := time.Unix(1, 0)
		got, err := endpoint.DecodePlanUsage([]byte(tc.body), now)
		if err != nil || len(got.Meters) != tc.count || got.Meters[0].Name != tc.name || got.Meters[0].Unit != tc.unit || got.Meters[0].Remaining != tc.left || got.ReadAt != now {
			t.Fatalf("%s: %+v %v", tc.name, got, err)
		}
		if tc.name == "5 hours" && (got.NextChange().UnixMilli() != 1796731215319 || *got.Meters[1].UsedPercent != 19) {
			t.Fatal("wrong reset or weekly percentage")
		}
		if tc.name == "Session" && *got.Meters[0].UsedPercent != 25 {
			t.Fatal("remaining is not used")
		}
		for _, invalid := range []string{`{}`, `{"data":{"available_balance":"private","usage":"private"}}`, `{"data":{"available_balance":null}}`} {
			if _, err := endpoint.DecodePlanUsage([]byte(invalid), now); err == nil {
				t.Errorf("%s accepted malformed answer", tc.name)
			}
		}
	}
}

func TestAccountUsageHTTPUsesRouteAndSavedSlot(t *testing.T) {
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != "usage.invalid" || r.Header.Get("Authorization") != "Bearer fixture" || r.Method != "GET" {
			t.Error("wrong account or route")
		}
		switch r.URL.Path {
		case "/api/v1/key":
			fmt.Fprint(w, `{"data":{"usage":3,"limit":10,"limit_remaining":7}}`)
		case "/api/v1/credits":
			http.Redirect(w, r, "http://other.invalid/private", http.StatusFound)
		default:
			t.Error("followed redirect or read reset offers")
		}
	}))
	defer proxy.Close()
	const base = "http://usage.invalid/api/v1"
	// A private test origin, reached only through the local proxy.
	planServices[base] = planServices["https://openrouter.ai/api/v1"]
	defer delete(planServices, base)
	conn := DefaultTemplates()["openrouter"]
	conn.ProviderURL = base
	a := Account{ID: "a", ProviderID: "openrouter", Connection: conn, APIKey: "fixture"}
	route := new(network.Route)
	route.UseProxy(&network.Proxy{Mode: network.ProxyModeCustom, URL: proxy.URL})
	manager := NewAccountManager(map[string]Account{"a": a}, nil).Via(route)
	bind := func() *Provider {
		p := FromPreset("openrouter", "", base)
		if err := manager.Bind(p, a.ID); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, kind := range []accounting.PlanRead{accounting.PlanSummary, accounting.PlanDetails, accounting.PlanBackground} {
		usage, err := bind().PlanUsage(t.Context(), kind)
		if err != nil || len(usage.Meters) != 2 || usage.Notice == "" || *usage.Meters[1].UsedPercent != 30 {
			t.Fatalf("missing partial usage: %v %+v", err, usage)
		}
		*usage.Meters[1].UsedPercent = 0
	}
	// A secondary refusal must not hide good primary data when a Settings
	// refresh falls after the read floor but inside the refusal cooldown.
	bind().binding.slot.plan.usage.ReadAt = time.Now().Add(-2 * accounting.PlanReadFloor)
	if usage, err := bind().PlanUsage(t.Context(), accounting.PlanDetails); err != nil || len(usage.Meters) != 2 || calls.Load() != 2 {
		t.Fatal("partial data disappeared during cooldown")
	}
	if _, err := bind().RedeemPlanReset(t.Context(), "x", ""); err == nil || calls.Load() != 2 {
		t.Fatalf("duplicate request or accepted reset: %d", calls.Load())
	}
	if _, err := bind().PlanUsage(t.Context(), accounting.PlanRead("unknown")); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("bad read exposed data")
	}
}

func TestAccountUsageRejectsEchoedBillingData(t *testing.T) {
	for _, body := range []string{`{"credits":{"balance":"private@example.test"}}`, `{"spend_control":{"individual_limit":{"limit":"2","used":"private-key","unit":"credits"}}}`, `{"rate_limit":{"primary_window":{"used_percent":10,"reset_at":9223372036854775807}}}`} {
		if _, err := (&CodexStandard{}).DecodePlanUsage([]byte(body), time.Now()); err == nil {
			t.Error("malformed billing data accepted")
		}
	}
}

func TestAccountUsageKeyBudgetAndFreeWindow(t *testing.T) {
	endpoint := planServices["https://openrouter.ai/api/v1"].Resources[0]
	u, err := endpoint.DecodePlanUsage([]byte(`{"data":{"usage":30,"free_model_daily_requests":{"used":12,"limit":50,"remaining":38},"budgets":[{"scope":"key_limit","limit_usd":10,"spend_usd":4,"remaining_usd":6,"reset_interval":"weekly","resets_at":"2027-01-03T00:00:00Z"}]}}`), time.Now())
	if err != nil || len(u.Meters) != 3 || u.Meters[1].Used != "4" || u.Meters[1].ResetsAt.IsZero() || u.Meters[2].Unit != "requests" || u.Meters[2].Remaining != "38" {
		t.Fatal("lost the daily request count or conflated it with the key budget")
	}
}
