package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/types/accounting"
)

func TestCodexMonthlySpendingLimit(t *testing.T) {
	now := time.Unix(1796500000, 0)
	raw := []byte(`{
		"plan_type":"team",
		"spend_control":{"reached":true,"individual_limit":{
			"limit":"150.50","used":"90.30","remaining":"60.20",
			"unit":"credits","remaining_percent":40,"reset_after_seconds":3600}},
		"rate_limit_reached_type":{"kind":"workspace_member_usage_limit_reached"}
	}`)
	usage, err := (&CodexStandard{}).DecodePlanUsage(raw, now)
	if err != nil || !usage.SpendReached || usage.LimitReason != "workspace_member_usage_limit_reached" || usage.Monthly == nil {
		t.Fatalf("workspace billing: %+v, %v", usage, err)
	}
	want := accounting.PlanSpend{Limit: "150.50", Used: "90.30", Remaining: "60.20", Unit: "credits", RemainingPercent: 40, ResetsAt: now.Add(time.Hour)}
	if *usage.Monthly != want {
		t.Fatalf("monthly limit: %+v", usage.Monthly)
	}
	encoded, err := usage.MarshalMsg(nil)
	if err != nil {
		t.Fatal(err)
	}
	var restored accounting.PlanUsage
	if _, err := restored.UnmarshalMsg(encoded); err != nil || restored.Monthly == nil || restored.Monthly.Remaining != "60.20" || !restored.SpendReached || restored.LimitReason != usage.LimitReason {
		t.Fatalf("billing data lost in the shell response: %+v, %v", restored, err)
	}
}

// A ChatGPT plan limit is not a short rate limit: the backend names its end.
// Retrying until then only burns attempts, so it stops the run with the reset
// time and the next step, including a usage reset.
func TestChatGPTUsageLimitStopsWithResetTime(t *testing.T) {
	resets := time.Now().Add(3 * time.Hour).Truncate(time.Second)
	body := fmt.Sprintf(`{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","plan_type":"plus","resets_at":%d}}`, resets.Unix())
	for _, transport := range []string{"http", "stream"} {
		t.Run(transport, func(t *testing.T) {
			var err error
			switch transport {
			case "http":
				err = readStatusError(&http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, 1<<20)
			case "stream":
				var envelope struct {
					Error *wireError `json:"error"`
				}
				if json.Unmarshal([]byte(body), &envelope) != nil {
					t.Fatal("fixture")
				}
				err = envelope.Error.decoded()
			}
			if !Permanent(err) || Retryable(err) {
				t.Fatalf("plan limit is retried: permanent=%v retryable=%v", Permanent(err), Retryable(err))
			}
			rejection := RejectedAccount(err)
			if rejection == nil || !rejection.RecheckAt.Equal(resets) {
				t.Fatalf("reset time lost: %+v", rejection)
			}
			text := rejection.Error()
			if !strings.Contains(text, "plan usage limit") || !strings.Contains(text, resets.Local().Format("15:04")) || !strings.Contains(text, "usage reset") {
				t.Fatalf("message lacks the limit, reset time or next step: %q", text)
			}
			if summary := ErrorSummary(err); !strings.Contains(summary, resets.Local().Format("15:04")) {
				t.Fatalf("summary lacks the reset time: %q", summary)
			}
		})
	}
	notIncluded := readStatusError(&http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"usage_not_included","message":"x"}}`))}, 1<<20)
	if !Permanent(notIncluded) || RejectedAccount(notIncluded) == nil {
		t.Fatal("a plan without Codex usage is retried")
	}
	// An ordinary rate limit stays transient.
	ordinary := readStatusError(&http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"rate_limit_exceeded","message":"slow down"}}`))}, 1<<20)
	if Permanent(ordinary) || RejectedAccount(ordinary) != nil {
		t.Fatal("an ordinary rate limit became a plan limit")
	}
}

func TestCodexPlanUsageURLs(t *testing.T) {
	codex := &CodexStandard{}
	for base, want := range map[string]string{
		"https://chatgpt.com/backend-api/codex":  "https://chatgpt.com/backend-api/wham/usage",
		"https://chatgpt.com/backend-api/codex/": "https://chatgpt.com/backend-api/wham/usage",
		"https://gateway.example/codex":          "https://gateway.example/api/codex/usage",
	} {
		u, _ := url.Parse(base)
		if got := codex.PlanUsageURL(u, "usage").String(); got != want {
			t.Fatalf("%s: %s, want %s", base, got, want)
		}
	}
}

// The account's plan usage, credits and resets reach Crude through the same
// sign-in as inference, and a redeem request carries one idempotency key.
func TestChatGPTPlanUsageAndRedeem(t *testing.T) {
	now := time.Now()
	var mu sync.Mutex
	var redeemed []map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Plan routes carry the same sign-in and declared client release
		// as inference, as the Codex client's backend requests do.
		if r.Header.Get("chatgpt-account-id") != "acct-1" || r.Header.Get("Authorization") != "Bearer token-1" || r.Header.Get("version") != codexClientVersion {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /backend-api/wham/usage":
			fmt.Fprintf(w, `{"plan_type":"plus","rate_limit":{"allowed":true,"limit_reached":false,
				"primary_window":{"used_percent":42,"limit_window_seconds":18000,"reset_after_seconds":3600,"reset_at":%d},
				"secondary_window":{"used_percent":13.4,"limit_window_seconds":604800,"reset_after_seconds":86400,"reset_at":0}},
				"credits":{"has_credits":true,"unlimited":false,"balance":"12.50"},
				"additional_rate_limits":[{"limit_name":"GPT-6 Astra","metered_feature":"codex_astra","rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":60,"reset_at":0}}}],
				"rate_limit_reset_credits":{"available_count":2}}`, now.Add(time.Hour).Unix())
		case "GET /backend-api/wham/rate-limit-reset-credits":
			fmt.Fprint(w, `{"available_count":2,"credits":[
				{"id":"credit-1","reset_type":"codex_rate_limits","status":"available","granted_at":"2026-11-01T00:00:00Z","expires_at":"2026-12-31T00:00:00Z","title":"Full reset (Weekly + 5 hr)","description":"Ready to redeem"},
				{"id":"credit-0","reset_type":"codex_rate_limits","status":"redeemed","granted_at":"2026-10-01T00:00:00Z","expires_at":null,"title":"Old","description":null}]}`)
		case "POST /backend-api/wham/rate-limit-reset-credits/consume":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			redeemed = append(redeemed, body)
			mu.Unlock()
			fmt.Fprint(w, `{"code":"reset","windows_reset":2}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	p := codexPlanProvider(t, server.URL+"/backend-api/codex")
	usage, err := p.PlanUsage(t.Context(), accounting.PlanDetails)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Plan != "plus" || !usage.AllowedKnown || !usage.Allowed || len(usage.Windows) != 2 {
		t.Fatalf("usage = %+v", usage)
	}
	if w := usage.Windows[0]; w.UsedPercent != 42 || w.Minutes != 300 || w.ResetsAt.Unix() != now.Add(time.Hour).Unix() {
		t.Fatalf("5-hour window = %+v", w)
	}
	if w := usage.Windows[1]; w.UsedPercent != 13 || w.Minutes != 10080 || w.ResetsAt.Before(now.Add(23*time.Hour)) {
		t.Fatalf("weekly window = %+v", w)
	}
	if usage.Credits == nil || usage.Credits.Balance != "12.50" || !usage.Credits.HasCredits {
		t.Fatalf("credits = %+v", usage.Credits)
	}
	if len(usage.Limits) != 1 || usage.Limits[0].Name != "GPT-6 Astra" || !usage.Limits[0].LimitReached || usage.Limits[0].Allowed {
		t.Fatalf("named limits = %+v", usage.Limits)
	}
	if !usage.Resets.Known || usage.Resets.Available != 2 || len(usage.Resets.Offers) != 1 || usage.Resets.Offers[0].ID != "credit-1" || usage.Resets.Offers[0].ExpiresAt.IsZero() {
		t.Fatalf("resets = %+v", usage.Resets)
	}
	result, err := p.RedeemPlanReset(t.Context(), "redeem-1", "credit-1")
	if err != nil || result.Outcome != accounting.PlanResetDone || result.WindowsReset != 2 {
		t.Fatalf("redeem = %+v, %v", result, err)
	}
	if len(redeemed) != 1 || redeemed[0]["redeem_request_id"] != "redeem-1" || redeemed[0]["credit_id"] != "credit-1" {
		t.Fatalf("redeem body = %+v", redeemed)
	}
	if _, err := p.RedeemPlanReset(t.Context(), " ", ""); err == nil {
		t.Fatal("a redeem without an idempotency key was sent")
	}

	signedOut := codexPlanProvider(t, server.URL+"/backend-api/codex")
	signedOut.SetOAuth(&OAuthCredentials{AccessToken: "stale", AccountID: "acct-1", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	if _, err := signedOut.PlanUsage(t.Context(), accounting.PlanDetails); err == nil || !strings.Contains(err.Error(), "Sign in again") {
		t.Fatalf("refused sign-in = %v", err)
	}
	if _, err := (&Provider{ID: "openai", BaseURL: server.URL, StandardName: "openai-responses"}).PlanUsage(t.Context(), accounting.PlanDetails); !errors.Is(err, errPlanUnsupported) {
		t.Fatalf("API account reported plan usage: %v", err)
	}
}

func codexPlanProvider(t *testing.T, base string) *Provider {
	t.Helper()
	p := &Provider{ID: "codex", BaseURL: base, authType: AuthChatGPT}
	if err := p.SetProtocolID("codex"); err != nil {
		t.Fatal(err)
	}
	p.SetOAuth(&OAuthCredentials{AccessToken: "token-1", AccountID: "acct-1", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	return p
}
