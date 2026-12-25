package provider

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"crude/internal/retry"
	"crude/types/accounting"
)

// StreamInterruptionKind identifies typed evidence that an accepted streaming
// response ended before its protocol terminal event. It classifies recovery;
// the stream owner still decides whether replay is safe from accepted output.
type StreamInterruptionKind string

const (
	StreamInterruptionMissingTerminal StreamInterruptionKind = "missing_terminal_event"
	StreamInterruptionProtocolError   StreamInterruptionKind = "protocol_disconnect_event"
	// StreamInterruptionTransport is a failed read of an established response
	// body while the caller was still waiting: the network, proxy or provider
	// broke the stream (for example a lost HTTP/2 connection or a peer reset).
	StreamInterruptionTransport StreamInterruptionKind = "transport_read_failure"
)

// ErrResponseTooLarge marks a provider response or stream frame beyond its
// configured bound. It is deterministic, so it is never a transport retry.
var ErrResponseTooLarge = errors.New("provider response too large")

// StreamInterruptionError preserves protocol/transport evidence for a stream
// that did not reach its terminal event. Cause remains available to errors.Is
// and errors.As (for example io.ErrUnexpectedEOF or a structured APIError).
type StreamInterruptionError struct {
	Protocol string
	Event    string
	Kind     StreamInterruptionKind
	Cause    error
}

func (e *StreamInterruptionError) Error() string {
	if e == nil {
		return ""
	}
	prefix := "provider stream interrupted"
	if e.Protocol != "" {
		prefix = e.Protocol + " stream interrupted"
	}
	if e.Event != "" {
		prefix += " at " + e.Event
	}
	if e.Cause != nil {
		return prefix + ": " + e.Cause.Error()
	}
	return prefix
}

func (e *StreamInterruptionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func permanentAPIError(code string) bool {
	code = strings.ToLower(code)
	if quotaAPIError(code) {
		return true
	}
	for _, kind := range []string{"invalid_api_key", "authentication_error", "permission_denied", "permission_error", "invalid_request", "context_length_exceeded", "model_not_found", "not_found", "request_too_large", "unsupported", "content_policy", "content_filter"} {
		if strings.Contains(code, kind) {
			return true
		}
	}
	return false
}

func quotaAPIError(code string) bool {
	code = strings.ToLower(code)
	for token := range strings.FieldsSeq(code) {
		// https://aistudio.google.com/docs/api-errors.md#api-error-codes
		// Interactions distinguishes its daily quota from short throttling.
		switch token {
		case "quota_exceeded", "enforced_spend_limit_reached":
			return true
		// The ChatGPT backend's plan limits (openai/codex
		// codex-rs/codex-api/src/api_bridge.rs): the included usage is
		// spent until error.resets_at, or the plan does not include it.
		case "usage_limit_reached", "usage_not_included":
			return true
		}
	}
	return strings.Contains(code, "insufficient_quota") || strings.Contains(code, "billing") || strings.Contains(code, "credit_balance")
}

func rateLimitAPIError(codes string) bool {
	for code := range strings.FieldsSeq(strings.ToLower(codes)) {
		switch code {
		case "429", "rate_limit", "rate_limit_error", "rate_limit_exceeded", "too_many_requests":
			return true
		}
	}
	return false
}

// AccountRejection identifies a quota limit or a provider instruction not
// to retry. Neither verdict says whether the model supports compaction.
type AccountRejection struct {
	cause error
	quota bool
	// planLimit is a subscription plan's usage limit, which resets by
	// itself and can be reset early with a redeemable usage reset.
	planLimit bool
	// RecheckAt is zero unless the provider named a time to try again.
	RecheckAt time.Time
}

func (e *AccountRejection) Error() string {
	if action := e.Action(); action != "" {
		return e.Reason() + " " + action
	}
	return e.Reason()
}
func (e *AccountRejection) Unwrap() error { return e.cause }

// Reason states why the provider rejected the request.
func (e *AccountRejection) Reason() string {
	switch {
	case e.planLimit && !e.RecheckAt.IsZero():
		return "The plan usage limit is reached. It resets " + accounting.WhenText(e.RecheckAt, time.Now()) + "."
	case e.planLimit:
		return "The plan usage limit is reached."
	case e.quota && !e.RecheckAt.IsZero():
		return "The provider quota is used up until " + accounting.WhenText(e.RecheckAt, time.Now()) + "."
	case e.quota:
		return "The provider quota is used up."
	}
	return "The provider asked Crude not to retry this request."
}

// Action names the repair. The caller says how to resume its operation.
func (e *AccountRejection) Action() string {
	switch {
	case e.planLimit:
		return "Wait for the limit to reset or change the account. If available, select Use usage reset in Settings → Accounts."
	case e.quota:
		return "Add credit or change the account."
	}
	return ""
}

// RejectedAccount returns only positive quota or retry-veto evidence. It
// retains the original error for recovery and diagnostics.
func RejectedAccount(err error) *AccountRejection {
	if prior, ok := errors.AsType[*AccountRejection](err); ok {
		return prior
	}
	if err == nil || errors.Is(err, context.Canceled) {
		return nil
	}
	var veto *streamRetryVetoError
	vetoed := errors.As(err, &veto)
	var codes string
	var until time.Time
	if s, ok := errors.AsType[*StatusError](err); ok {
		codes, until = s.Code+" "+s.APIType+" "+s.APICode, s.recheckAt
		vetoed = s.RetryHint == "false"
	} else if a, ok := errors.AsType[*APIError](err); ok {
		codes = a.codes()
		if a.details.RetryDelay > 0 {
			until = time.Now().Add(a.details.RetryDelay)
		}
		if a.resetsAt.After(until) {
			until = a.resetsAt
		}
	}
	quota := quotaAPIError(codes)
	if !quota && !vetoed {
		return nil
	}
	plan := strings.Contains(strings.ToLower(codes), "usage_limit_reached")
	return &AccountRejection{cause: err, quota: quota, planLimit: plan, RecheckAt: until}
}

// retryableAPIStatus gives explicit HTTP/status evidence precedence over a
// generic error-envelope label. Gateways use invalid_request_error for timeouts,
// throttling and upstream outages too. Specific permanent codes, an identified
// invalid parameter and explicit retry vetoes still fail closed. Do not inspect
// diagnostic prose or make this policy depend on the chosen wire protocol.
func retryableAPIStatus(status int, codes, param, retryHint string) bool {
	if retryHint == "false" || param != "" {
		return false
	}
	for code := range strings.FieldsSeq(strings.ToLower(codes)) {
		if (code == "invalid_request" || code == "invalid_request_error") && param == "" {
			continue
		}
		if permanentAPIError(code) {
			return false
		}
	}
	switch status {
	case 400, 401, 402, 403, 404, 413, 422:
		return false
	}
	return retryHint == "true" || isRetryableStatus(status)
}

// FailureClass is the single provider-failure classification every recovery
// decision derives from.
type FailureClass int

const (
	// FailureTransient covers transport and every failure without positive
	// evidence of permanence. Networks, proxies, HTTP/2 stacks and gateways
	// keep inventing new disconnect shapes; an allowlist of transient errors
	// misclassifies each new one as a settings fault and leaves the agent dead
	// until a human notices. The burden of proof is on permanence.
	FailureTransient FailureClass = iota
	// FailurePermanent has positive evidence that repeating the same request
	// cannot succeed until someone changes credentials, quota, the request,
	// the endpoint, trust or network policy, or that the provider vetoed retry.
	FailurePermanent
	// FailureUnrecognizedVerdict is an error object the provider deliberately
	// returned without any recognizable type, code or status. It may be a
	// transient backend fault or a deterministic rejection, so it is never
	// fast-retried inside one request and is retried only a bounded number of
	// times by the supervisor before asking for attention.
	FailureUnrecognizedVerdict
)

// Classify returns the failure class of err; nil and cancellation are not
// failures and classify as transient only for completeness.
func Classify(err error) FailureClass {
	if err == nil || errors.Is(err, context.Canceled) {
		return FailureTransient
	}
	if _, ok := errors.AsType[*streamRetryVetoError](err); ok {
		return FailurePermanent
	}
	if _, ok := errors.AsType[*StreamInterruptionError](err); ok {
		// Typed interruption evidence was classified at the stream boundary,
		// where permanent in-stream evidence already outranked it.
		return FailureTransient
	}
	if errors.Is(err, ErrResponseTooLarge) {
		return FailurePermanent
	}
	if _, ok := errors.AsType[*SetupError](err); ok {
		return FailurePermanent
	}
	if status, ok := errors.AsType[*StatusError](err); ok {
		if status.Retryable() {
			return FailureTransient
		}
		return FailurePermanent
	}
	if api, ok := errors.AsType[*APIError](err); ok {
		if api.Param != "" {
			return FailurePermanent
		}
		code := strings.ToLower(api.codes())
		if status, err := strconv.Atoi(api.Code); err == nil {
			if retryableAPIStatus(status, code, api.Param, "") {
				return FailureTransient
			}
			return FailurePermanent
		}
		if permanentAPIError(code) || refusedInput(api.Message, api.Param, code) != "" {
			return FailurePermanent
		}
		if rateLimitAPIError(code) {
			return FailureTransient
		}
		for _, kind := range []string{"overload", "temporar", "api_error", "server_error", "internal_error", "timeout", "unavailable", "gateway_stream_terminated", "stream_error"} {
			if strings.Contains(code, kind) {
				return FailureTransient
			}
		}
		return FailureUnrecognizedVerdict
	}
	var unknownAuthority x509.UnknownAuthorityError
	var certificateInvalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	if errors.As(err, &unknownAuthority) || errors.As(err, &certificateInvalid) || errors.As(err, &hostname) {
		return FailurePermanent
	}
	var endpoint *url.Error
	if errors.As(err, &endpoint) && endpoint.Op == "parse" {
		return FailurePermanent
	}
	return FailureTransient
}

// Permanent reports positive evidence that a human must act before this
// request can succeed. It is the only "needs attention" authority.
func Permanent(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled) && Classify(err) == FailurePermanent
}

// Retryable decides whether the request owner may retry now, within its own
// bounded attempt budget and before any output was accepted (the agent owns
// continuation of partial output). Only transient failures qualify, and not
// when an immediate retry cannot help: a revoked binding, a spent budget, or a resolver
// that just reported the host does not exist. The supervisor still recovers
// those over time; see agent.classifyRecoveryError.
func Retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, errAccountChanged) || Classify(err) != FailureTransient {
		return false
	}
	if _, ok := errors.AsType[*StreamInterruptionError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*ExhaustedError](err); ok {
		return false
	}
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsNotFound {
		return false
	}
	return true
}

// ErrorSummary is for quiet user-facing lifecycle chrome. The original error
// remains available in diagnostic logs, including its provider request ID.
func ErrorSummary(err error) string {
	if errors.Is(err, errAccountChanged) {
		return "The account changed. Check the account in Settings."
	}
	if rejection := RejectedAccount(err); rejection != nil {
		var native *AccountRejection
		if !rejection.quota || rejection.planLimit || errors.As(err, &native) {
			return rejection.Reason()
		}
		return "Provider quota or billing limit reached"
	}
	if exhausted, ok := errors.AsType[*ExhaustedError](err); ok {
		err = exhausted.Cause
	}
	if status, ok := errors.AsType[*StatusError](err); ok {
		codes := status.Code + " " + status.APIType + " " + status.APICode
		if strings.Contains(strings.ToLower(codes), "api_key_invalid") || strings.Contains(strings.ToLower(codes), "unauthenticated") {
			return "Provider authentication failed"
		}
		switch status.StatusCode {
		case 401:
			return "Provider authentication failed"
		case 403:
			return "Provider access denied"
		case 404:
			return "Provider endpoint or model not found"
		case 413:
			return "Request is too large for the provider"
		case 429:
			return "Provider rate limit reached"
		case 408, 504:
			return "Provider response timed out"
		case 400, 422:
			if kind := refusedInput(firstNonEmptyString(status.providerMessage, status.Message), status.Param, codes); kind != "" {
				return "The provider rejected " + kind + " input. Choose a model that supports it and send another message."
			}
			return "Provider rejected the request"
		default:
			if status.StatusCode >= 500 {
				return "Provider is temporarily unavailable"
			}
		}
	}
	if _, ok := errors.AsType[*StreamInterruptionError](err); ok {
		return "Connection to the provider was interrupted"
	}
	if api, ok := errors.AsType[*APIError](err); ok {
		code := api.codes()
		if rateLimitAPIError(code) {
			return "Provider rate limit reached"
		}
		if Retryable(api) {
			return "Provider stream was interrupted"
		}
		if kind := refusedInput(api.Message, api.Param, code); kind != "" {
			return "The provider rejected " + kind + " input. Choose a model that supports it and send another message."
		}
		return "Provider rejected the request"
	}
	var stalled *ProgressStallError
	if errors.As(err, &stalled) || errors.Is(err, context.DeadlineExceeded) {
		return "Provider response timed out"
	}
	if Retryable(err) {
		return "Connection to the provider was interrupted"
	}
	return "Provider request failed"
}

// AdvisedRetryDelay is the wait a provider error carries from the server
// (Retry-After, retry-after-ms or google.rpc.RetryInfo) within the retry
// ceiling, or zero when the server advised none. Every automatic retry waits
// at least this long.
func AdvisedRetryDelay(err error) time.Duration {
	if status, ok := errors.AsType[*StatusError](err); ok {
		return retry.Clamp(status.RetryAfter)
	}
	if cooldown, ok := errors.AsType[*nativeCooldown](err); ok {
		return retry.Clamp(time.Until(cooldown.until))
	}
	if api, ok := errors.AsType[*APIError](err); ok {
		return retry.Clamp(api.details.RetryDelay)
	}
	return 0
}
