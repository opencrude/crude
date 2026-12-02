package providersim

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// The ChatGPT backend reports a subscription's plan usage and redeems usage
// resets on account routes beside the Codex inference prefix, as the Codex
// client reads them (openai/codex codex-rs/backend-client/src/client.rs and
// client/rate_limit_resets.rs; payloads from codex-backend-openapi-models
// RateLimitStatusPayload, RateLimitWindowSnapshot and CreditStatusDetails):
//
//	GET  /backend-api/wham/usage
//	GET  /backend-api/wham/rate-limit-reset-credits
//	POST /backend-api/wham/rate-limit-reset-credits/consume
//
// Every route needs the sign-in (Authorization: Bearer) and the workspace
// (ChatGPT-Account-Id) the client sends. Without WithPlan the routes answer
// 404, as for an account whose plan reports nothing.

// Plan is a simulated ChatGPT subscription.
type Plan struct {
	// Type is the plan name ("plus", "pro", ...).
	Type string
	// Windows are the main limit's rolling windows, shortest first; the
	// wire carries at most two.
	Windows []PlanWindow
	// Credits is the purchased credit balance; empty means no credits.
	Credits string
	// Resets are the usage resets the account can redeem.
	Resets []PlanReset
}

// PlanWindow is one usage window of a plan limit.
type PlanWindow struct {
	UsedPercent int
	Length      time.Duration
	ResetsIn    time.Duration
}

// PlanReset is one redeemable usage reset.
type PlanReset struct {
	ID        string
	ExpiresIn time.Duration
}

// PlanRedeem is one accepted redeem request.
type PlanRedeem struct {
	RequestID string
	CreditID  string
}

type planState struct {
	plan     Plan
	redeems  []PlanRedeem
	outcomes map[string]string
}

// WithPlan serves the plan usage routes on the Codex wire. A redeem spends
// the named reset (or the first one) and frees every used window; a repeated
// request ID spends nothing, as the backend's idempotency key does.
func WithPlan(plan Plan) Option {
	return func(s *Server) {
		if len(plan.Windows) > 2 {
			s.t.Fatalf("simulate Codex plan: the wire carries at most two windows")
		}
		s.plan = &planState{plan: clonePlan(plan), outcomes: map[string]string{}}
	}
}

// PlanRedeems returns the accepted redeem requests in order.
func (s *Server) PlanRedeems() []PlanRedeem {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plan == nil {
		return nil
	}
	return append([]PlanRedeem(nil), s.plan.redeems...)
}

func clonePlan(plan Plan) Plan {
	plan.Windows = append([]PlanWindow(nil), plan.Windows...)
	plan.Resets = append([]PlanReset(nil), plan.Resets...)
	return plan
}

func (s *Server) codexPlan(handle func(*planState, Request, time.Time) (int, any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := receive(Codex, r)
		switch {
		case err != nil:
			req.Violation = err.Error()
		case !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("ChatGPT-Account-Id") == "":
			req.Violation = "plan routes need the ChatGPT sign-in and account"
		}
		s.observe(req)
		if req.Violation != "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"detail": req.Violation})
			return
		}
		s.mu.Lock()
		state := s.plan
		var status int
		var body any
		if state != nil {
			status, body = handle(state, req, time.Now())
		}
		s.mu.Unlock()
		if state == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
			return
		}
		writeJSON(w, status, body)
	}
}

func planUsage(state *planState, _ Request, now time.Time) (int, any) {
	plan := state.plan
	limit := map[string]any{"allowed": true, "limit_reached": false}
	names := []string{"primary_window", "secondary_window"}
	for index, window := range plan.Windows {
		if window.UsedPercent >= 100 {
			limit["allowed"], limit["limit_reached"] = false, true
		}
		limit[names[index]] = map[string]any{
			"used_percent":         window.UsedPercent,
			"limit_window_seconds": int64(window.Length / time.Second),
			"reset_after_seconds":  int64(window.ResetsIn / time.Second),
			"reset_at":             now.Add(window.ResetsIn).Unix(),
		}
	}
	credits := map[string]any{"has_credits": plan.Credits != "", "unlimited": false}
	if plan.Credits != "" {
		credits["balance"] = plan.Credits
	}
	return http.StatusOK, map[string]any{
		"plan_type": plan.Type, "rate_limit": limit, "credits": credits,
		"rate_limit_reset_credits": map[string]any{"available_count": len(plan.Resets)},
	}
}

func planResets(state *planState, _ Request, now time.Time) (int, any) {
	credits := make([]any, 0, len(state.plan.Resets))
	for _, reset := range state.plan.Resets {
		credits = append(credits, map[string]any{
			"id": reset.ID, "status": "available",
			"expires_at": now.Add(reset.ExpiresIn).UTC().Format(time.RFC3339),
		})
	}
	return http.StatusOK, map[string]any{"credits": credits, "available_count": len(state.plan.Resets)}
}

func planRedeem(state *planState, req Request, _ time.Time) (int, any) {
	var body struct {
		RequestID string `json:"redeem_request_id"`
		CreditID  string `json:"credit_id"`
	}
	if err := json.Unmarshal(req.Raw, &body); err != nil || strings.TrimSpace(body.RequestID) == "" {
		return http.StatusUnprocessableEntity, map[string]any{"detail": "redeem_request_id is required"}
	}
	if _, seen := state.outcomes[body.RequestID]; seen {
		return http.StatusOK, map[string]any{"code": "already_redeemed", "windows_reset": 0}
	}
	state.redeems = append(state.redeems, PlanRedeem{RequestID: body.RequestID, CreditID: body.CreditID})
	index := -1
	for i, reset := range state.plan.Resets {
		if body.CreditID == "" || reset.ID == body.CreditID {
			index = i
			break
		}
	}
	code, freed := "no_credit", 0
	if index >= 0 {
		for i := range state.plan.Windows {
			if state.plan.Windows[i].UsedPercent > 0 {
				state.plan.Windows[i].UsedPercent = 0
				freed++
			}
		}
		code = "nothing_to_reset"
		if freed > 0 {
			code = "reset"
			state.plan.Resets = append(state.plan.Resets[:index], state.plan.Resets[index+1:]...)
		}
	}
	state.outcomes[body.RequestID] = code
	return http.StatusOK, map[string]any{"code": code, "windows_reset": freed}
}

func registerCodexPlanRoutes(s *Server, mux *http.ServeMux) {
	mux.HandleFunc("GET /backend-api/wham/usage", s.codexPlan(planUsage))
	mux.HandleFunc("GET /backend-api/wham/rate-limit-reset-credits", s.codexPlan(planResets))
	mux.HandleFunc("POST /backend-api/wham/rate-limit-reset-credits/consume", s.codexPlan(planRedeem))
}
