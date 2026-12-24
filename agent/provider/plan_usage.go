package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"crude/internal/retry"
	"crude/types/accounting"
)

// PlanUsageEndpoint is implemented by protocols whose backend reports a
// subscription account's included usage and lets the account redeem usage
// resets. The protocol owns the paths and the wire shapes; Provider owns
// credentials, transport and errors.
type PlanUsageEndpoint interface {
	// PlanUsageURL resolves one plan endpoint ("usage",
	// "rate-limit-reset-credits", "rate-limit-reset-credits/consume")
	// against the account's base URL.
	PlanUsageURL(base *url.URL, endpoint string) *url.URL
	DecodePlanUsage(body []byte, now time.Time) (accounting.PlanUsage, error)
	DecodePlanResetOffers(body []byte) (accounting.PlanResets, error)
	EncodePlanReset(requestID, offerID string) ([]byte, error)
	DecodePlanReset(body []byte) (accounting.PlanResetResult, error)
}

const (
	planUsagePath   = "usage"
	planOffersPath  = "rate-limit-reset-credits"
	planRedeemPath  = "rate-limit-reset-credits/consume"
	planBodyLimit   = 256 << 10
	planReadTimeout = 20 * time.Second
)

// PlanUsageError is a complete user-facing sentence about a plan usage read
// or reset. It never carries a provider body, which can echo account details.
type PlanUsageError string

func (e PlanUsageError) Error() string { return string(e) }

const (
	errPlanUnsupported = PlanUsageError("This account does not report plan usage.")
	errPlanSignIn      = PlanUsageError("The account sign-in is not accepted. Sign in again in Settings → Accounts.")
	errPlanRead        = PlanUsageError("Could not read the plan usage reply. Try again.")
	errPlanConnection  = PlanUsageError("Could not reach the account. Check the network and try again.")
)

// PlanUsageSupported checks the connection's authentication and protocol.
func PlanUsageSupported(connection Template) bool {
	if connection.AuthType != AuthChatGPT {
		return false
	}
	id, _ := canonicalProtocolID(connection.APIStandard)
	protocol, ok := ProtocolByID(id)
	if !ok {
		return false
	}
	_, ok = protocol.(PlanUsageEndpoint)
	return ok
}

// planReads belongs to the saved credential slot, not a provider instance,
// workspace or shell. A reconnect replaces the slot. The gate orders reads
// and redemptions without holding the manager or OAuth lock over HTTP.
type planReads struct {
	gate          chan struct{}
	usage         accounting.PlanUsage
	checkedOffers bool
	problem       error
	recheck       time.Time
}

func newPlanReads() planReads {
	return planReads{gate: make(chan struct{}, 1)}
}

func (p *Provider) acquirePlan(ctx context.Context) (*planReads, error) {
	if p == nil || p.authType != AuthChatGPT {
		return nil, errPlanUnsupported
	}
	p.authMu.RLock()
	binding := p.binding
	p.authMu.RUnlock()
	var reads *planReads
	if binding != nil {
		reads = &binding.slot.plan
	} else {
		// A detached credential has no saved account to share with.
		local := newPlanReads()
		reads = &local
	}
	select {
	case reads.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		reads.release()
		return nil, err
	}
	// Recheck the binding after waiting, including on cache hits.
	if auth := p.OAuth(); auth == nil || auth.AccessToken == "" && auth.RefreshToken == "" {
		reads.release()
		return nil, errPlanSignIn
	}
	return reads, nil
}

func (s *planReads) release() { <-s.gate }

// PlanUsage coalesces overlapping reads for one saved sign-in. Only an
// account editor needs the separate list of redeemable offers.
func (p *Provider) PlanUsage(ctx context.Context, read accounting.PlanRead) (accounting.PlanUsage, error) {
	fresh := accounting.PlanFreshFor
	switch read {
	case accounting.PlanBackground:
		fresh = accounting.PlanPollInterval
	case accounting.PlanDetails:
		fresh = accounting.PlanReadFloor
	case accounting.PlanSummary:
	default:
		return accounting.PlanUsage{}, errPlanUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, planReadTimeout)
	defer cancel()
	s, err := p.acquirePlan(ctx)
	if err != nil {
		return accounting.PlanUsage{}, err
	}
	defer s.release()
	now := time.Now()
	if change := s.usage.NextChange(); !change.IsZero() && !now.Before(change) {
		fresh = accounting.PlanReadFloor
	}
	needUsage := now.Sub(s.usage.ReadAt) >= fresh
	// A refused offer lookup must not hide a successful usage reading.
	if !needUsage && (read != accounting.PlanDetails || s.checkedOffers) {
		return clonePlanUsage(s.usage), nil
	}
	if now.Before(s.recheck) {
		return accounting.PlanUsage{}, s.problem
	}
	endpoint, client, err := p.planEndpoint()
	if err != nil {
		return accounting.PlanUsage{}, err
	}
	defer client.CloseIdleConnections()
	if needUsage {
		body, err := client.planCall(ctx, http.MethodGet, endpoint.PlanUsageURL(client.base, planUsagePath), nil, s)
		if err != nil {
			return accounting.PlanUsage{}, err
		}
		usage, err := endpoint.DecodePlanUsage(body, time.Now())
		if err != nil {
			s.problem, s.recheck = errPlanRead, time.Now().Add(accounting.PlanFreshFor)
			return accounting.PlanUsage{}, s.problem
		}
		s.usage, s.checkedOffers = usage, usage.Resets.Known && usage.Resets.Available == 0
	}
	if read == accounting.PlanDetails && !s.checkedOffers {
		offers, err := client.planCall(ctx, http.MethodGet, endpoint.PlanUsageURL(client.base, planOffersPath), nil, s)
		if err == nil {
			if resets, err := endpoint.DecodePlanResetOffers(offers); err == nil {
				s.usage.Resets = resets
			}
		} else if ctx.Err() != nil {
			return accounting.PlanUsage{}, ctx.Err()
		}
		s.checkedOffers = true
	}
	return clonePlanUsage(s.usage), nil
}

func clonePlanUsage(u accounting.PlanUsage) accounting.PlanUsage {
	u.Windows = slices.Clone(u.Windows)
	u.Limits = slices.Clone(u.Limits)
	for i := range u.Limits {
		u.Limits[i].Windows = slices.Clone(u.Limits[i].Windows)
	}
	u.Resets.Offers = slices.Clone(u.Resets.Offers)
	if u.Monthly != nil {
		u.Monthly = new(*u.Monthly)
	}
	if u.Credits != nil {
		u.Credits = new(*u.Credits)
	}
	return u
}

// RedeemPlanReset spends one usage reset. requestID makes the request
// idempotent: repeating it with the same ID never spends a second reset.
// offerID selects a reset; empty lets the provider choose.
func (p *Provider) RedeemPlanReset(ctx context.Context, requestID, offerID string) (accounting.PlanResetResult, error) {
	if strings.TrimSpace(requestID) == "" || len(requestID) > 128 || len(offerID) > 512 || !utf8.ValidString(offerID) {
		return accounting.PlanResetResult{}, PlanUsageError("The reset request is not valid. Try again.")
	}
	endpoint, client, err := p.planEndpoint()
	if err != nil {
		return accounting.PlanResetResult{}, err
	}
	defer client.CloseIdleConnections()
	payload, err := endpoint.EncodePlanReset(requestID, offerID)
	if err != nil {
		return accounting.PlanResetResult{}, PlanUsageError("Could not prepare the reset request. Try again.")
	}
	ctx, cancel := context.WithTimeout(ctx, planReadTimeout)
	defer cancel()
	s, err := p.acquirePlan(ctx)
	if err != nil {
		return accounting.PlanResetResult{}, err
	}
	defer s.release()
	if time.Now().Before(s.recheck) {
		return accounting.PlanResetResult{}, s.problem
	}
	// Even an uncertain redeem requires a new read. No older read can race
	// this invalidation and restore the pre-reset percentage.
	s.usage, s.checkedOffers = accounting.PlanUsage{}, false
	body, err := client.planCall(ctx, http.MethodPost, endpoint.PlanUsageURL(client.base, planRedeemPath), payload, s)
	if err != nil {
		return accounting.PlanResetResult{}, err
	}
	result, err := endpoint.DecodePlanReset(body)
	if err != nil {
		return accounting.PlanResetResult{}, PlanUsageError("Could not read the reset reply. Check plan usage before you try again.")
	}
	return result, nil
}

func (p *Provider) planEndpoint() (PlanUsageEndpoint, *Client, error) {
	if p == nil {
		return nil, nil, errPlanUnsupported
	}
	proto := p.Protocol()
	endpoint, ok := proto.(PlanUsageEndpoint)
	if !ok {
		return nil, nil, errPlanUnsupported
	}
	if err := p.Validate(); err != nil {
		return nil, nil, errPlanConnection
	}
	client, err := p.Client(WithMaxAttempts(1), WithResponseLimit(planBodyLimit))
	if err != nil {
		return nil, nil, errPlanConnection
	}
	return endpoint, client, nil
}

// planCall sends one attempt. Plan endpoints are account metadata, not model
// requests, so they take no inference slot and never retry by themselves.
func (c *Client) planCall(ctx context.Context, method string, endpoint *url.URL, body []byte, reads *planReads) (data []byte, problem error) {
	// Never queue automatic retries. Share a failed GET for the minimum
	// refresh interval, and honor a rate limit across views of this account.
	var delay time.Duration
	defer func() {
		if problem == nil || ctx.Err() != nil || method != http.MethodGet && delay == 0 {
			return
		}
		reads.problem, reads.recheck = problem, time.Now().Add(max(accounting.PlanFreshFor, delay))
	}()
	// A missing or refused sign-in is the user's next step, not a network
	// fault; resolve it before the request so the two stay distinct.
	if _, err := c.headerSource(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errPlanSignIn
	}
	resp, err := c.do(ctx, method, endpoint, body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errPlanConnection
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, errPlanSignIn
	case resp.StatusCode == http.StatusNotFound:
		return nil, errPlanUnsupported
	case resp.StatusCode == http.StatusTooManyRequests:
		delay = retry.ServerDelay(resp, time.Minute, time.Now())
		return nil, PlanUsageError("The account is busy (HTTP 429). Try again later.")
	case resp.StatusCode/100 != 2:
		delay = retry.ServerDelay(resp, 0, time.Now())
		return nil, PlanUsageError(fmt.Sprintf("The account could not answer (HTTP %d). Try again later.", resp.StatusCode))
	}
	payload, err := readBounded(resp.Body, planBodyLimit)
	if err != nil {
		if errors.Is(err, ErrResponseTooLarge) {
			return nil, errPlanRead
		}
		return nil, errPlanConnection
	}
	if !json.Valid(payload) {
		return nil, errPlanRead
	}
	return payload, nil
}
