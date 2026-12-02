package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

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

// PlanUsageSupported reads only the connection's protocol declaration.
func PlanUsageSupported(connection Template) bool {
	id, _ := canonicalProtocolID(connection.APIStandard)
	protocol, ok := ProtocolByID(id)
	if !ok {
		return false
	}
	_, ok = protocol.(PlanUsageEndpoint)
	return ok
}

// PlanUsage reads the account's plan usage windows, credits and redeemable
// usage resets. A failed read of the reset list keeps the usage and the
// reset count the usage reply carries.
func (p *Provider) PlanUsage(ctx context.Context) (accounting.PlanUsage, error) {
	endpoint, client, err := p.planEndpoint()
	if err != nil {
		return accounting.PlanUsage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, planReadTimeout)
	defer cancel()
	body, err := client.planCall(ctx, http.MethodGet, endpoint.PlanUsageURL(client.base, planUsagePath), nil)
	if err != nil {
		return accounting.PlanUsage{}, err
	}
	usage, err := endpoint.DecodePlanUsage(body, time.Now())
	if err != nil {
		return accounting.PlanUsage{}, errPlanRead
	}
	if offers, err := client.planCall(ctx, http.MethodGet, endpoint.PlanUsageURL(client.base, planOffersPath), nil); err == nil {
		if resets, err := endpoint.DecodePlanResetOffers(offers); err == nil {
			usage.Resets = resets
		}
	} else if ctx.Err() != nil {
		return accounting.PlanUsage{}, ctx.Err()
	}
	return usage, nil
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
	payload, err := endpoint.EncodePlanReset(requestID, offerID)
	if err != nil {
		return accounting.PlanResetResult{}, PlanUsageError("Could not prepare the reset request. Try again.")
	}
	ctx, cancel := context.WithTimeout(ctx, planReadTimeout)
	defer cancel()
	body, err := client.planCall(ctx, http.MethodPost, endpoint.PlanUsageURL(client.base, planRedeemPath), payload)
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
func (c *Client) planCall(ctx context.Context, method string, endpoint *url.URL, body []byte) ([]byte, error) {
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
		return nil, PlanUsageError("The account is busy (HTTP 429). Try again in a moment.")
	case resp.StatusCode/100 != 2:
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
