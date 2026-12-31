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
	"sync/atomic"
	"time"
	"unicode/utf8"

	"crude/internal/retry"
	"crude/types/accounting"
)

// PlanUsageEndpoint resolves and decodes a read on the account's own origin.
// Provider owns authentication, transport, coalescing and backpressure.
type PlanUsageEndpoint interface {
	// PlanUsageURL resolves one plan endpoint ("usage",
	// "rate-limit-reset-credits", "rate-limit-reset-credits/consume")
	// against the account's base URL.
	PlanUsageURL(base *url.URL, endpoint string) *url.URL
	DecodePlanUsage(body []byte, now time.Time) (accounting.PlanUsage, error)
}

// Reporting usage does not imply the ability to spend a reset.
type planResetEndpoint interface {
	PlanUsageEndpoint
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
	errPlanUnsupported = PlanUsageError("This account does not report usage. See the billing page of the service.")
	errPlanSignIn      = PlanUsageError("Sign in again in Settings → Accounts because the service rejected the sign-in.")
	errPlanRead        = PlanUsageError("Check the account page because the service sent an invalid usage reply.")
	errPlanConnection  = PlanUsageError("Check the network because Crude could not reach the account.")
)

// PlanUsageSupported checks the connection's authentication and protocol.
func PlanUsageSupported(connection Template) bool {
	if connection.APIStandard == AgentProtocolID {
		return true
	}
	if connection.AuthType != AuthChatGPT {
		_, ok := serviceForPlan(connection.ProviderURL, connection.AuthType)
		return ok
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
	program       atomic.Pointer[ProgramPlan]
	usage         accounting.PlanUsage
	checkedOffers bool
	problem       error
	recheck       time.Time
}

func newPlanReads() planReads {
	return planReads{gate: make(chan struct{}, 1)}
}

func (p *Provider) acquirePlan(ctx context.Context) (*planReads, error) {
	if p == nil || !PlanUsageSupported(Template{APIStandard: p.ProtocolID(), AuthType: p.authType, ProviderURL: p.BaseURL}) {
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
	if binding.check() != nil {
		reads.release()
		return nil, errPlanSignIn
	}
	if p.authType == AuthChatGPT {
		if auth := p.OAuth(); auth == nil || auth.AccessToken == "" && auth.RefreshToken == "" {
			reads.release()
			return nil, errPlanSignIn
		}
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
	if p.IsExternalAgent() {
		return p.readProgramUsage(ctx, s, fresh)
	}
	service, key := serviceForPlan(p.BaseURL, p.authType)
	if change := s.usage.NextChange(); !change.IsZero() && !now.Before(change) {
		fresh = accounting.PlanReadFloor
	}
	minimum := time.Duration(service.MinimumSeconds) * time.Second
	needUsage := now.Sub(s.usage.ReadAt) >= max(minimum, fresh)
	// A refused offer lookup must not hide a successful usage reading.
	if !needUsage && (read != accounting.PlanDetails || s.checkedOffers) {
		return clonePlanUsage(s.usage), nil
	}
	if now.Before(s.recheck) {
		// The secondary resource is cooling down, not the reading itself.
		if key && s.usage.Notice != "" {
			return clonePlanUsage(s.usage), nil
		}
		return accounting.PlanUsage{}, s.problem
	}
	endpoint, client, err := p.planEndpoint()
	if err != nil {
		return accounting.PlanUsage{}, err
	}
	defer client.CloseIdleConnections()
	if needUsage {
		usage, err := client.readUsage(ctx, endpoint, s)
		if err != nil {
			if ctx.Err() == nil {
				s.usage = accounting.PlanUsage{}
				s.problem = err
				if retryAt := time.Now().Add(max(accounting.PlanFreshFor, minimum)); s.recheck.Before(retryAt) {
					s.recheck = retryAt
				}
			}
			return accounting.PlanUsage{}, err
		}
		// Some services publish key limits and account credits separately. A
		// refused supplemental read must not erase the successful first one.
		if len(service.Resources) > 1 {
			extra, err := client.readUsage(ctx, service.Resources[1], s)
			if ctx.Err() != nil {
				return accounting.PlanUsage{}, ctx.Err()
			}
			if err == nil {
				usage.Meters = append(usage.Meters, extra.Meters...)
			} else {
				usage.Notice = "The service did not return all figures; check its usage page."
			}
		}
		if key {
			usage.ReadAt = time.Now()
		}
		if client.binding.check() != nil {
			return accounting.PlanUsage{}, errPlanSignIn
		}
		s.usage, s.checkedOffers = usage, key || usage.Resets.Known && usage.Resets.Available == 0
	}
	reset, canReset := endpoint.(planResetEndpoint)
	if canReset && read == accounting.PlanDetails && !s.checkedOffers {
		offers, err := client.planCall(ctx, http.MethodGet, endpoint.PlanUsageURL(client.base, planOffersPath), nil, s)
		if err == nil {
			if resets, err := reset.DecodePlanResetOffers(offers); err == nil {
				s.usage.Resets = resets
			}
		} else if ctx.Err() != nil {
			return accounting.PlanUsage{}, ctx.Err()
		}
		s.checkedOffers = true
	}
	return clonePlanUsage(s.usage), nil
}

func (c *Client) readUsage(ctx context.Context, endpoint PlanUsageEndpoint, s *planReads) (accounting.PlanUsage, error) {
	body, err := c.planCall(ctx, http.MethodGet, endpoint.PlanUsageURL(c.base, planUsagePath), nil, s)
	if err != nil {
		return accounting.PlanUsage{}, err
	}
	usage, err := endpoint.DecodePlanUsage(body, time.Now())
	if err != nil {
		if problem, ok := errors.AsType[PlanUsageError](err); ok {
			return accounting.PlanUsage{}, problem
		}
		return accounting.PlanUsage{}, errPlanRead
	}
	return usage, nil
}

func clonePlanUsage(u accounting.PlanUsage) accounting.PlanUsage {
	u.Meters = slices.Clone(u.Meters)
	for i, m := range u.Meters {
		if m.UsedPercent != nil {
			u.Meters[i].UsedPercent = new(*m.UsedPercent)
		}
	}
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
	reset, ok := endpoint.(planResetEndpoint)
	if !ok || p.authType != AuthChatGPT {
		return accounting.PlanResetResult{}, errPlanUnsupported
	}
	payload, err := reset.EncodePlanReset(requestID, offerID)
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
	result, err := reset.DecodePlanReset(body)
	if err != nil {
		return accounting.PlanResetResult{}, PlanUsageError("Could not read the reset reply. Check plan usage before you try again.")
	}
	return result, nil
}

func (p *Provider) planEndpoint() (PlanUsageEndpoint, *Client, error) {
	if p == nil {
		return nil, nil, errPlanUnsupported
	}
	endpoint, ok := p.Protocol().(PlanUsageEndpoint)
	if service, found := serviceForPlan(p.BaseURL, p.authType); found {
		endpoint = service.Resources[0]
	} else if !ok || p.authType != AuthChatGPT {
		return nil, nil, errPlanUnsupported
	}
	if err := p.Validate(); err != nil {
		return nil, nil, errPlanConnection
	}
	client, err := p.Client(WithMaxAttempts(1), WithResponseLimit(planBodyLimit))
	if err != nil {
		return nil, nil, errPlanConnection
	}
	if _, key := endpoint.(planResource); key {
		// These documented account APIs use Bearer even if the model API
		// accepts another wire protocol. Do not copy model-specific headers.
		client.headerSource = func(ctx context.Context) (http.Header, error) {
			if client.binding != p.boundAccount() {
				return nil, errPlanSignIn
			}
			auth, err := p.resolveAuth(ctx)
			if err != nil || auth.APIKey == "" || auth.OAuth != nil {
				return nil, errPlanSignIn
			}
			return http.Header{"Authorization": {"Bearer " + auth.APIKey}}, nil
		}
	}
	// Even a same-domain redirect could move an account credential to a
	// different endpoint. A metadata read never follows a redirect.
	client.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return endpoint, client, nil
}

// planCall sends one attempt. Plan endpoints are account metadata, not model
// requests, so they take no inference slot and never retry by themselves.
func (c *Client) planCall(ctx context.Context, method string, endpoint *url.URL, body []byte, reads *planReads) (data []byte, problem error) {
	if endpoint == nil || endpoint.Scheme != c.base.Scheme || endpoint.Host != c.base.Host || endpoint.User != nil {
		return nil, errPlanUnsupported
	}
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
		if c.connection.authType != AuthChatGPT {
			return nil, PlanUsageError("The service refused this key. Check its permissions in the account console.")
		}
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
