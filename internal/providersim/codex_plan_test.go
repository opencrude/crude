package providersim

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func planCall(t *testing.T, s *Server, method, path, body string, signedIn bool) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, mountURL(s, Codex)+"/backend-api/wham/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if signedIn {
		req.Header.Set("Authorization", "Bearer token")
		req.Header.Set("ChatGPT-Account-Id", "acct")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestCodexPlanRoutesReportUsageAndRedeemOnce(t *testing.T) {
	s := New(t, WithPlan(Plan{
		Type:    "pro",
		Windows: []PlanWindow{{UsedPercent: 80, Length: 5 * time.Hour, ResetsIn: time.Hour}},
		Resets:  []PlanReset{{ID: "a", ExpiresIn: time.Hour}, {ID: "b", ExpiresIn: 2 * time.Hour}},
	}))
	if status, _ := planCall(t, s, http.MethodGet, "usage", "", false); status != http.StatusUnauthorized {
		t.Fatalf("an unsigned read answered %d", status)
	}
	status, usage := planCall(t, s, http.MethodGet, "usage", "", true)
	limit, _ := usage["rate_limit"].(map[string]any)
	primary, _ := limit["primary_window"].(map[string]any)
	if status != http.StatusOK || usage["plan_type"] != "pro" || primary["used_percent"] != 80.0 || primary["limit_window_seconds"] != 18000.0 {
		t.Fatalf("usage = %d %v", status, usage)
	}
	if _, offers := planCall(t, s, http.MethodGet, "rate-limit-reset-credits", "", true); offers["available_count"] != 2.0 {
		t.Fatalf("offers = %v", offers)
	}
	if _, out := planCall(t, s, http.MethodPost, "rate-limit-reset-credits/consume", `{"redeem_request_id":"r1","credit_id":"b"}`, true); out["code"] != "reset" || out["windows_reset"] != 1.0 {
		t.Fatalf("redeem = %v", out)
	}
	// The request ID is the idempotency key: a repeat spends nothing.
	if _, out := planCall(t, s, http.MethodPost, "rate-limit-reset-credits/consume", `{"redeem_request_id":"r1","credit_id":"a"}`, true); out["code"] != "already_redeemed" {
		t.Fatalf("repeated redeem = %v", out)
	}
	if _, out := planCall(t, s, http.MethodPost, "rate-limit-reset-credits/consume", `{"redeem_request_id":"r2"}`, true); out["code"] != "nothing_to_reset" {
		t.Fatalf("redeem with nothing used = %v", out)
	}
	if redeems := s.PlanRedeems(); len(redeems) != 2 || redeems[0] != (PlanRedeem{RequestID: "r1", CreditID: "b"}) {
		t.Fatalf("redeems = %+v", redeems)
	}
	if _, offers := planCall(t, s, http.MethodGet, "rate-limit-reset-credits", "", true); offers["available_count"] != 1.0 {
		t.Fatalf("offers after one reset = %v", offers)
	}
}

func TestCodexPlanRoutesWithoutPlanAnswerNotFound(t *testing.T) {
	s := New(t)
	if status, _ := planCall(t, s, http.MethodGet, "usage", "", true); status != http.StatusNotFound {
		t.Fatalf("usage without a plan answered %d", status)
	}
}
