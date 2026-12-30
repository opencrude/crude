package provider

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"crude/types/accounting"
)

// The ChatGPT backend reports plan usage on its account API beside the Codex
// inference prefix, as the Codex client reads it
// (openai/codex codex-rs/backend-client/src/client/rate_limit_resets.rs and
// codex-backend-openapi-models RateLimitStatusPayload): GET wham/usage,
// GET wham/rate-limit-reset-credits and POST
// wham/rate-limit-reset-credits/consume under https://chatgpt.com/backend-api.
// A base outside /backend-api uses the Codex API style (api/codex/...).

// PlanUsageURL implements PlanUsageEndpoint.
func (s *CodexStandard) PlanUsageURL(base *url.URL, endpoint string) *url.URL {
	root := *base
	root.RawQuery, root.Fragment = "", ""
	root.Path = strings.TrimSuffix(strings.TrimRight(root.Path, "/"), "/codex")
	root.RawPath = ""
	prefix := "api/codex"
	if strings.Contains(root.Path, "/backend-api") {
		prefix = "wham"
	}
	return joinPath(&root, prefix+"/"+endpoint)
}

type codexPlanWindow struct {
	UsedPercent       *float64 `json:"used_percent"`
	LimitWindowSecond int64    `json:"limit_window_seconds"`
	ResetAfterSeconds int64    `json:"reset_after_seconds"`
	ResetAt           int64    `json:"reset_at"`
}

type codexPlanLimit struct {
	Allowed         *bool            `json:"allowed"`
	LimitReached    bool             `json:"limit_reached"`
	PrimaryWindow   *codexPlanWindow `json:"primary_window"`
	SecondaryWindow *codexPlanWindow `json:"secondary_window"`
}

// DecodePlanUsage implements PlanUsageEndpoint.
func (s *CodexStandard) DecodePlanUsage(body []byte, now time.Time) (accounting.PlanUsage, error) {
	var payload struct {
		PlanType             string          `json:"plan_type"`
		RateLimit            *codexPlanLimit `json:"rate_limit"`
		RateLimitReachedType *struct {
			Kind string `json:"kind"`
		} `json:"rate_limit_reached_type"`
		SpendControl *struct {
			Reached    bool `json:"reached"`
			Individual *struct {
				Unit             string `json:"unit"`
				Limit            string `json:"limit"`
				Used             string `json:"used"`
				Remaining        string `json:"remaining"`
				RemainingPercent *int   `json:"remaining_percent"`
				UsedPercent      *int   `json:"used_percent"`
				ResetAt          int64  `json:"reset_at"`
				ResetAfter       int64  `json:"reset_after_seconds"`
			} `json:"individual_limit"`
		} `json:"spend_control"`
		Credits *struct {
			HasCredits bool    `json:"has_credits"`
			Unlimited  bool    `json:"unlimited"`
			Balance    *string `json:"balance"`
		} `json:"credits"`
		AdditionalRateLimits []struct {
			LimitName      string          `json:"limit_name"`
			MeteredFeature string          `json:"metered_feature"`
			RateLimit      *codexPlanLimit `json:"rate_limit"`
		} `json:"additional_rate_limits"`
		RateLimitResetCredits *struct {
			AvailableCount int `json:"available_count"`
		} `json:"rate_limit_reset_credits"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return accounting.PlanUsage{}, err
	}
	usage := accounting.PlanUsage{Plan: strings.TrimSpace(payload.PlanType), ReadAt: now}
	if reason := payload.RateLimitReachedType; reason != nil {
		usage.LimitReason = reason.Kind
	}
	if spend := payload.SpendControl; spend != nil {
		usage.SpendReached = spend.Reached
		if cap := spend.Individual; cap != nil && cap.Limit != "" && cap.Used != "" {
			if !planNumber.MatchString(cap.Used) || !planNumber.MatchString(cap.Limit) || cap.Remaining != "" && !planNumber.MatchString(cap.Remaining) || cap.Unit != "" && !billingUnit.MatchString(cap.Unit) {
				return accounting.PlanUsage{}, errPlanRead
			}
			left := -1
			if cap.RemainingPercent != nil {
				left = min(100, max(0, *cap.RemainingPercent))
			} else if cap.UsedPercent != nil {
				left = 100 - min(100, max(0, *cap.UsedPercent))
			}
			usage.Monthly = &accounting.PlanSpend{Unit: strings.TrimSpace(cap.Unit), Used: cap.Used, Limit: cap.Limit, Remaining: cap.Remaining, RemainingPercent: left, ResetsAt: planResetTime(now, cap.ResetAt, cap.ResetAfter)}
		}
	}
	if limit := payload.RateLimit; limit != nil {
		usage.AllowedKnown = limit.Allowed != nil
		usage.Allowed = limit.Allowed != nil && *limit.Allowed
		usage.LimitReached = limit.LimitReached
		usage.Windows = codexPlanWindows(limit, now)
	}
	if credits := payload.Credits; credits != nil {
		balance := ""
		if credits.Balance != nil {
			balance = strings.TrimSpace(*credits.Balance)
			if balance != "" && !planNumber.MatchString(balance) {
				return accounting.PlanUsage{}, errPlanRead
			}
		}
		usage.Credits = &accounting.PlanCredits{HasCredits: credits.HasCredits, Unlimited: credits.Unlimited, Balance: balance}
	}
	for _, extra := range payload.AdditionalRateLimits {
		name := strings.TrimSpace(extra.LimitName)
		if name == "" {
			name = strings.TrimSpace(extra.MeteredFeature)
		}
		if name == "" || extra.RateLimit == nil {
			continue
		}
		limit := accounting.PlanLimit{Name: name, LimitReached: extra.RateLimit.LimitReached, Windows: codexPlanWindows(extra.RateLimit, now)}
		limit.Allowed = extra.RateLimit.Allowed == nil || *extra.RateLimit.Allowed
		usage.Limits = append(usage.Limits, limit)
	}
	if resets := payload.RateLimitResetCredits; resets != nil {
		usage.Resets = accounting.PlanResets{Known: true, Available: max(0, resets.AvailableCount)}
	}
	if len(usage.Limits) > 64 {
		return accounting.PlanUsage{}, errPlanRead
	}
	if usage.Monthly != nil && usage.Monthly.ResetsAt.Year() > 9999 {
		return accounting.PlanUsage{}, errPlanRead
	}
	for _, w := range usage.Windows {
		if w.ResetsAt.Year() > 9999 {
			return accounting.PlanUsage{}, errPlanRead
		}
	}
	for _, limit := range usage.Limits {
		for _, w := range limit.Windows {
			if w.ResetsAt.Year() > 9999 {
				return accounting.PlanUsage{}, errPlanRead
			}
		}
	}
	if usage.Plan == "" && !usage.AllowedKnown && !usage.LimitReached && !usage.SpendReached && usage.Monthly == nil && len(usage.Windows) == 0 && len(usage.Limits) == 0 && usage.Credits == nil && !usage.Resets.Known {
		return accounting.PlanUsage{}, errPlanRead
	}
	return usage, nil
}

func planResetTime(now time.Time, at, after int64) time.Time {
	if at > 0 {
		return time.Unix(at, 0)
	}
	if after > 0 && after <= math.MaxInt64/int64(time.Second) {
		return now.Add(time.Duration(after) * time.Second)
	}
	return time.Time{}
}

func codexPlanWindows(limit *codexPlanLimit, now time.Time) []accounting.PlanWindow {
	var windows []accounting.PlanWindow
	for _, window := range []*codexPlanWindow{limit.PrimaryWindow, limit.SecondaryWindow} {
		if window == nil || window.UsedPercent == nil {
			continue
		}
		out := accounting.PlanWindow{
			UsedPercent: int(math.Round(min(100, max(0, *window.UsedPercent)))),
			Minutes:     int(max(0, window.LimitWindowSecond) / 60),
		}
		out.ResetsAt = planResetTime(now, window.ResetAt, window.ResetAfterSeconds)
		windows = append(windows, out)
	}
	return windows
}

// DecodePlanResetOffers implements PlanUsageEndpoint. Only resets the account
// can redeem now are offered.
func (s *CodexStandard) DecodePlanResetOffers(body []byte) (accounting.PlanResets, error) {
	var payload struct {
		Credits []struct {
			ID          string  `json:"id"`
			Status      string  `json:"status"`
			ExpiresAt   *string `json:"expires_at"`
			Title       *string `json:"title"`
			Description *string `json:"description"`
		} `json:"credits"`
		AvailableCount *int `json:"available_count"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return accounting.PlanResets{}, err
	}
	if payload.AvailableCount == nil {
		return accounting.PlanResets{}, fmt.Errorf("reset list without a count")
	}
	resets := accounting.PlanResets{Known: true, Available: max(0, *payload.AvailableCount)}
	for _, credit := range payload.Credits {
		if strings.TrimSpace(credit.ID) == "" || !strings.EqualFold(credit.Status, "available") {
			continue
		}
		offer := accounting.PlanResetOffer{ID: credit.ID}
		if credit.Title != nil {
			offer.Title = strings.TrimSpace(*credit.Title)
		}
		if credit.Description != nil {
			offer.Description = strings.TrimSpace(*credit.Description)
		}
		if credit.ExpiresAt != nil {
			if at, err := time.Parse(time.RFC3339, *credit.ExpiresAt); err == nil {
				offer.ExpiresAt = at
			}
		}
		resets.Offers = append(resets.Offers, offer)
	}
	return resets, nil
}

// EncodePlanReset implements PlanUsageEndpoint.
func (s *CodexStandard) EncodePlanReset(requestID, offerID string) ([]byte, error) {
	body := map[string]string{"redeem_request_id": requestID}
	if offerID != "" {
		body["credit_id"] = offerID
	}
	return json.Marshal(body)
}

// DecodePlanReset implements PlanUsageEndpoint.
func (s *CodexStandard) DecodePlanReset(body []byte) (accounting.PlanResetResult, error) {
	var payload struct {
		Code         string `json:"code"`
		WindowsReset int    `json:"windows_reset"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return accounting.PlanResetResult{}, err
	}
	outcome := accounting.PlanResetOutcome(payload.Code)
	switch outcome {
	case accounting.PlanResetDone, accounting.PlanResetNothing, accounting.PlanResetNoCredit, accounting.PlanResetAlreadyRedeemed:
	default:
		return accounting.PlanResetResult{}, fmt.Errorf("unknown reset outcome")
	}
	return accounting.PlanResetResult{Outcome: outcome, WindowsReset: max(0, payload.WindowsReset)}, nil
}
