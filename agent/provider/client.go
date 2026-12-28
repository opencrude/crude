package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"crude/internal/logger"
	"crude/internal/metrics"
	"crude/internal/network"
	"crude/internal/retry"
	"crude/types/reasoning"
)

// Client performs API calls against one provider endpoint using one wire
// protocol. It owns everything transport-shaped so workflows never build
// URLs, headers, or retry loops themselves:
//
//   - URL resolution from the configured base URL and the protocol's
//     declared paths (see resolveAPIBase for the base-URL convention)
//   - header composition: static protocol headers, auth (with OAuth token
//     refresh), per-session headers, and provider extras
//   - request encoding, including protocol extras merged into the body
//   - a retry loop with exponential backoff, jitter, and server-hinted
//     delays (Retry-After / retry-after-ms)
//   - response framing: SSE, newline-delimited JSON, or a single JSON
//     document
//   - bounded reads and typed errors (StatusError, ErrModelsUnsupported,
//     ErrUnauthorized)
//
// A Client is cheap to build per turn; it holds no conversation state beyond
// a stable session ID for protocols that require one.
type Client struct {
	connection   *Provider
	binding      *accountBinding // Never follow a later Bind on the provider.
	media        mediaSource
	tierScope    string
	capacity     learnedLimitKey
	yield        context.CancelFunc // optional scorer only; serving requests never yield
	proto        Protocol
	base         *url.URL
	hc           *http.Client
	borrowedHTTP bool
	dial         DialConfig

	// headerSource resolves the full request header set for an attempt,
	// including credential refresh.
	headerSource func(ctx context.Context) (http.Header, error)

	// requestExtras are merged into every chat request body.
	requestExtras map[string]any

	// mediaReplayRecovery permits evidence-based full-context recovery when a
	// gateway proves it cannot reconstruct valid inline images from a stored
	// Responses prefix.
	mediaReplayRecovery bool
	boundary            bool

	onRetry           func(attempt int, delay time.Duration, err error)
	retryInterrupt    <-chan struct{}
	retryRouteChanged <-chan struct{}
	onUploadProgress  func(uploaded, total int64)
	onRequestEncoded  func(body []byte)
	onRequestAccepted func()
	stall             progressTimeouts
}

// ClientOption configures a Client at construction.
type ClientOption func(*Client)

// WithHeaderSource replaces the default header resolution. The source is
// invoked once per attempt and must return the complete header set.
func WithHeaderSource(source func(ctx context.Context) (http.Header, error)) ClientOption {
	return func(c *Client) { c.headerSource = source }
}

// WithHTTPClient overrides the underlying *http.Client (test injection).
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *Client) {
		c.hc = hc
		c.borrowedHTTP = true
	}
}

// CloseIdleConnections retires the pool when the client owner is done.
// A client supplied by WithHTTPClient retains its own lifetime.
func (c *Client) CloseIdleConnections() {
	if !c.borrowedHTTP {
		c.hc.CloseIdleConnections()
	}
}

// WithResponseLimit bounds buffered response and error bodies for small,
// specialized requests. It never increases the provider's existing limit.
func WithResponseLimit(bytes int64) ClientOption {
	return func(c *Client) {
		if bytes > 0 && bytes < c.dial.MaxResponseBytes {
			c.dial.MaxResponseBytes = bytes
		}
	}
}

// WithRequestExtras sets fields merged into every chat request body. Keys
// overwrite what the protocol encoded (shallow merge).
func WithRequestExtras(extra map[string]any) ClientOption {
	return func(c *Client) { c.requestExtras = extra }
}

// WithMediaReplayRecovery controls adaptive stored inline-image recovery.
func WithMediaReplayRecovery(enabled bool) ClientOption {
	return func(c *Client) { c.mediaReplayRecovery = enabled }
}

// OnRequestEncoded registers a callback receiving the fully encoded request
// body (after extras merge) for each chat request; used for turn logging.
func OnRequestEncoded(fn func(body []byte)) ClientOption {
	return func(c *Client) { c.onRequestEncoded = fn }
}

// OnRequestAccepted registers a callback fired after the chat endpoint has
// accepted a request with a successful HTTP response. It is later than body
// encoding/upload and earlier than the first decoded model update.
func OnRequestAccepted(fn func()) ClientOption {
	return func(c *Client) { c.onRequestAccepted = fn }
}

// OnRetry registers a callback fired before each retry wait.
func OnRetry(fn func(attempt int, delay time.Duration, err error)) ClientOption {
	return func(c *Client) { c.onRetry = fn }
}

// ErrRetryWaitInterrupted reports that a wait between attempts ended because
// the caller signalled an interrupt. No attempt was in flight,
// so the caller can send the request again at once.
var ErrRetryWaitInterrupted = errors.New("the wait before the next attempt was interrupted")

// InterruptRetryWait ends a wait between attempts when interrupt is closed. An
// attempt in flight is never interrupted.
func InterruptRetryWait(interrupt <-chan struct{}) ClientOption {
	return func(c *Client) { c.retryInterrupt = interrupt }
}

// OnRetryRouteChange ends a retry wait so the owner can apply a new route.
// It cannot cancel an attempt already in flight.
func OnRetryRouteChange(changed <-chan struct{}) ClientOption {
	return func(c *Client) { c.retryRouteChanged = changed }
}

// YieldToServing marks an optional request. When the provider has refused more
// requests at once and an agent needs the place, yield ends it.
func YieldToServing(yield context.CancelFunc) ClientOption {
	return func(c *Client) { c.yield = yield }
}

// WithMaxAttempts overrides the resolved retry-attempt count for one client.
// It is used by agent-level policy and tests without mutating the shared
// Provider configuration.
func WithMaxAttempts(attempts int) ClientOption {
	return func(c *Client) {
		if attempts > 0 {
			c.dial.MaxAttempts = attempts
		}
	}
}

// OnUploadProgress registers a callback for upload progress during request
// streaming. It is called with percentage-deduplicated (uploaded, total)
// byte counts.
func OnUploadProgress(fn func(uploaded, total int64)) ClientOption {
	return func(c *Client) { c.onUploadProgress = fn }
}

// WithProgressTimeouts overrides zero-progress detection. It is primarily a
// fault-injection/test seam; production uses conservative adaptive defaults.
func WithProgressTimeouts(startup, floor, ceiling time.Duration) ClientOption {
	return func(c *Client) {
		c.stall = progressTimeouts{Startup: startup, Floor: floor, Ceiling: ceiling, Margin: floor / 4}
	}
}

// NewClient builds a Client for a protocol at a base URL. headers may be nil
// to use only the protocol's static headers plus a bearer token from apiKey.
func NewClient(proto Protocol, baseURL, apiKey string, dial DialConfig, opts ...ClientOption) (*Client, error) {
	return newClient(network.Application, proto, baseURL, apiKey, dial, opts...)
}

func newClient(route *network.Route, proto Protocol, baseURL, apiKey string, dial DialConfig, opts ...ClientOption) (*Client, error) {
	if proto == nil {
		return nil, fmt.Errorf("provider: protocol is nil")
	}
	info := proto.Info()
	base, err := resolveAPIBase(baseURL, info.Root)
	if err != nil {
		return nil, fmt.Errorf("provider %s: invalid base URL: %w", info.ID, err)
	}
	if info.ChatPath == "" {
		return nil, fmt.Errorf("provider %s: protocol declares no chat path", info.ID)
	}
	if dial.MaxAttempts < 1 {
		dial.MaxAttempts = 1
	}
	stall := dial.progressTimeouts()
	if err := stall.validate(); err != nil {
		return nil, fmt.Errorf("provider: %w", err)
	}
	hc, err := newHTTPClient(route, dial)
	if err != nil {
		return nil, fmt.Errorf("provider network configuration: %w", err)
	}
	c := &Client{
		connection:          &Provider{StandardName: info.ID, BaseURL: base.String(), APIKey: apiKey},
		proto:               proto,
		base:                base,
		hc:                  hc,
		dial:                dial,
		stall:               stall,
		mediaReplayRecovery: info.Options.MediaReplayRecovery,
	}
	if apiKey != "" {
		c.headerSource = staticHeaderSource(proto, apiKey)
	} else {
		c.headerSource = func(context.Context) (http.Header, error) {
			return protocolHeaders(proto), nil
		}
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// Protocol returns the wire protocol this client speaks.
func (c *Client) Protocol() Protocol { return c.proto }

// resolveAPIBase normalizes a configured base URL against the protocol's
// canonical API root. The convention: a base URL that is a bare origin
// (no path) receives the protocol's Root segment; a base URL that already
// carries a path is kept as-is, because proxies and gateways mount APIs at
// arbitrary prefixes. Trailing slashes are trimmed.
func resolveAPIBase(raw, root string) (*url.URL, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return nil, fmt.Errorf("base URL is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("base URL %q has no scheme or host", raw)
	}
	if (parsed.Path == "" || parsed.Path == "/") && root != "" {
		parsed.Path = root
	}
	return parsed, nil
}

// joinPath appends a leaf path to a resolved base URL.
func joinPath(base *url.URL, leaf string) *url.URL {
	joined := *base
	joined.Path = strings.TrimRight(joined.Path, "/") + "/" + strings.TrimLeft(leaf, "/")
	return &joined
}

// protocolHeaders returns the static headers a protocol requires.
func protocolHeaders(proto Protocol) http.Header {
	headers := http.Header{}
	if ph, ok := proto.(ProtocolHeaders); ok {
		for key, values := range ph.Headers() {
			for _, value := range values {
				headers.Set(key, value)
			}
		}
	}
	return headers
}

// staticHeaderSource builds a header source from a static API key, applying
// the protocol's auth header convention (Bearer by default).
func staticHeaderSource(proto Protocol, apiKey string) func(context.Context) (http.Header, error) {
	return func(context.Context) (http.Header, error) {
		headers := protocolHeaders(proto)
		if apiKey != "" {
			if pa, ok := proto.(ProtocolAuth); ok {
				for key, values := range pa.AuthHeaders(apiKey) {
					for _, value := range values {
						headers.Set(key, value)
					}
				}
			} else {
				headers.Set("Authorization", "Bearer "+apiKey)
			}
		}
		return headers, nil
	}
}

// newHTTPClient builds the transport used for all API traffic. No overall
// client timeout is set: streaming turns may legitimately run for minutes,
// so deadlines are enforced per request via context instead.
func newHTTPClient(route *network.Route, dial DialConfig) (*http.Client, error) {
	transport, err := route.Transport(dial.ConnectTimeout, dial.TLSHandshakeTimeout)
	if err != nil {
		return nil, err
	}
	// Only the provider's progress watchdog owns response-header waiting.
	return &http.Client{Transport: transport}, nil
}

// --- chat ---

// Complete returns a single response, including on stream-only Responses transports.
func (c *Client) Complete(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	c = c.checkpointClient(req)
	req = c.withContinuationPolicy(withStreamFlag(req, false))
	scope := req.ResponseContinuationScope
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	req = c.compatibleRequest(ctx, req)
	body, err := c.encodeChatRequest(req)
	if err != nil {
		return nil, err
	}
	floor, watch := PlanResponseContinuation(req).Floor, watchChain(req)
	var lastErr error
	reencodes := 0
	for attempt := 1; attempt <= c.dial.MaxAttempts; attempt++ {
		resp, err := c.modelPost(ctx, c.chatURL(req), body)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if !Retryable(err) {
				return nil, err
			}
			lastErr = err
			if attempt == c.dial.MaxAttempts {
				break
			}
			if waitErr := c.backoff(ctx, attempt, nil, err); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			statusErr := readStatusError(resp, c.dial.MaxResponseBytes)
			if err := c.checkBinding(); err != nil {
				return nil, err
			}
			if next, replacement, ok := c.adaptRejected(ctx, req, body, statusErr, reencodes, responseSlot(resp)); ok {
				req, body, reencodes = next, replacement, reencodes+1
				attempt--
				continue
			}
			full, replacement, recovered, recoveryErr := c.rebaseContinuation(req, statusErr)
			if recoveryErr != nil {
				return nil, recoveryErr
			}
			if recovered {
				req, body, floor, watch = full, replacement, 0, 0
				attempt--
				continue
			}
			lastErr = statusErr
			if !statusErr.Retryable() {
				return nil, statusErr
			}
			if attempt == c.dial.MaxAttempts {
				return nil, wrapExhausted(statusErr, c.dial.MaxAttempts)
			}
			if waitErr := c.backoff(ctx, attempt, resp, statusErr); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		// Body reads have a zero-progress monitor and may fail retryably even
		// after headers were accepted.
		payload, err := c.readCompletionBody(resp)
		if err != nil {
			lastErr = fmt.Errorf("read response: %w", err)
			if attempt < c.dial.MaxAttempts && Retryable(err) {
				if waitErr := c.backoff(ctx, attempt, nil, err); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, lastErr
		}
		decoded, err := c.proto.DecodeResponse(payload)
		if err != nil {
			if !strings.EqualFold(strings.TrimSpace(resp.Header.Get("x-should-retry")), "false") {
				if next, replacement, ok := c.adaptRejected(ctx, req, body, err, reencodes, responseSlot(resp)); ok {
					req, body, reencodes = next, replacement, reencodes+1
					attempt--
					continue
				}
			}
			if Retryable(err) && attempt < c.dial.MaxAttempts {
				if waitErr := c.backoff(ctx, attempt, nil, err); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, err
		}
		if decoded.Usage != nil && decoded.Usage.PromptTokens < watch {
			ProveChain(scope, false)
		}
		if floor > 0 {
			kept := decoded.Usage != nil && decoded.Usage.PromptTokens >= floor
			ProveChain(scope, kept)
			floor = 0
			if !kept {
				if req, body, err = c.wholeConversation(req); err != nil {
					return nil, err
				}
				attempt--
				continue
			}
		}
		if decoded.ContinuationID != "" && scope != "" && len(decoded.Choices) > 0 {
			msg := &decoded.Choices[0].Message
			hash := MessagePrefixHash(req.Messages)
			// A later projection checks the same proof as streamed turns.
			// Without it the new anchor loses its output items on the next read.
			if c.connection != nil {
				msg.ReplayScope, msg.ReplayPrefixHash = c.connection.ReplayScope(), hash
				msg.ReplayAccount, msg.ReplaySourceModel = c.connection.AccountID, req.Model
				msg.ProviderItems = StampProviderItems(msg.ProviderItems, c.connection, req.Model, hash)
			}
			reference := &ResponseReference{ID: decoded.ContinuationID, Scope: scope, InputHash: hash}
			if decoded.Usage != nil {
				reference.Reported(req, decoded.Usage.PromptTokens)
			}
			BindResponseReference(msg, reference)
		}
		return decoded, nil
	}
	return nil, wrapExhausted(lastErr, c.dial.MaxAttempts)
}

// Stream performs a streaming chat request. Retry semantics: attempts are
// made transparently until model output is accepted. Accounting-only updates
// do not commit a stochastic response; content, reasoning, tool calls and opaque
// provider items do. Next returns io.EOF after the terminal update.
func (c *Client) Stream(ctx context.Context, req *ChatRequest) (*ChatStream, error) {
	c = c.checkpointClient(req)
	req = c.withContinuationPolicy(withStreamFlag(req, true))
	ctx, cancel := c.withTimeout(ctx)
	req = c.compatibleRequest(ctx, req)
	body, err := c.encodeChatRequest(req)
	if err != nil {
		cancel()
		return nil, err
	}
	modelStreams.Add(1)
	return &ChatStream{
		client:               c,
		ctx:                  ctx,
		cancel:               cancel,
		body:                 body,
		request:              req,
		floor:                PlanResponseContinuation(req).Floor,
		watch:                watchChain(req),
		reasoningContentKind: req.ReasoningContentKind,
		started:              time.Now(),
	}, nil
}

// ChatStream is a decoded, ordered view of one streaming response.
type ChatStream struct {
	request *ChatRequest
	// floor holds the updates of a delta that has to prove its conversation:
	// a reply without it must never reach the reader or start a tool.
	floor                int
	held                 []StreamUpdate
	watch                int // the same floor for a delta that is not held
	client               *Client
	reasoningContentKind reasoning.Kind
	ctx                  context.Context
	cancel               context.CancelFunc
	body                 []byte
	resp                 *http.Response
	reader               streamEventReader
	decoder              StreamDecoder
	attempt              int
	reencodes            int
	yielded              bool
	sawDone              bool
	sawEvent             bool
	closed               bool
	started              time.Time
	finished             bool // metrics: the open-stream gauge was released
}

// brokenTransport says unexpected EOF where err says EOF, and keeps the types
// that classify the failure.
func brokenTransport(err error) error {
	switch e := err.(type) {
	case *ExhaustedError:
		return &ExhaustedError{Attempts: e.Attempts, Cause: brokenTransport(e.Cause)}
	case *url.Error:
		return &url.Error{Op: e.Op, URL: e.URL, Err: brokenTransport(e.Err)}
	}
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return fmt.Errorf("%w: %v", io.ErrUnexpectedEOF, err)
}

// finish releases the stream's metrics once, recording a complete response.
func (s *ChatStream) finish(complete bool) {
	if s.finished {
		return
	}
	s.finished = true
	modelStreams.Add(-1)
	if complete {
		modelResponse.Since(s.request.Model, s.started)
	}
}

// Next returns the next decoded stream update. It returns io.EOF after the
// terminal update. Errors before model output has been accepted are retried
// transparently when retryable; errors after output has been seen
// are surfaced as-is so callers can preserve the partial result.
func (s *ChatStream) Next() (_ StreamUpdate, err error) {
	// Only the end of a complete response is io.EOF. A connection that broke
	// with EOF must not read as one, or a failed turn looks finished.
	defer func() {
		if err != nil && err != io.EOF && errors.Is(err, io.EOF) {
			err = brokenTransport(err)
		}
	}()
	if s.floor == 0 && len(s.held) > 0 {
		update := s.held[0]
		s.held = s.held[1:]
		return update, nil
	}
	if s.closed {
		return StreamUpdate{}, io.EOF
	}
	defer func() {
		if s.closed && len(s.held) == 0 {
			s.finish(false)
			s.cancel()
		}
	}()
	for {
		if s.resp == nil {
			s.held = nil
			if err := s.establish(); err != nil {
				s.closed = true
				return StreamUpdate{}, err
			}
		}
		event, err := s.reader.next()
		if err != nil {
			retryVeto := s.resp != nil && strings.EqualFold(strings.TrimSpace(s.resp.Header.Get("x-should-retry")), "false")
			s.closeResp()
			if errors.Is(err, io.EOF) {
				if terminal, ok := s.decoder.(eofTerminalDecoder); ok && terminal.CompleteAtEOF() {
					s.sawDone = true
				}
				if !s.sawDone {
					// The connection closed before a terminal event. If
					// nothing was yielded, this is retryable transport
					// trouble; otherwise the partial result stands.
					err = &StreamInterruptionError{
						Protocol: s.client.proto.Info().ID,
						Kind:     StreamInterruptionMissingTerminal,
						Cause:    fmt.Errorf("%w: provider stream ended without terminal event", io.ErrUnexpectedEOF),
					}
				} else if s.floor > 0 {
					if update, ok, err := s.settleChain(); ok || err != nil {
						return update, err
					}
					continue
				} else {
					s.done()
					return StreamUpdate{}, io.EOF
				}
			} else if s.ctx.Err() == nil && !errors.Is(err, ErrResponseTooLarge) {
				// The established body failed to read while we still wanted it.
				// That is the transport breaking the stream, whatever sentinel
				// the HTTP stack uses ("http2: client connection lost", a peer
				// RST_STREAM, a reset socket, ...).
				if _, ok := errors.AsType[*StreamInterruptionError](err); !ok {
					err = &StreamInterruptionError{Protocol: s.client.proto.Info().ID, Kind: StreamInterruptionTransport, Cause: err}
				}
			}
			if retryVeto {
				err = &streamRetryVetoError{cause: err}
			}
			if s.canRetryStream(err) {
				if waitErr := s.client.backoff(s.ctx, s.attempt, nil, err); waitErr != nil {
					s.closed = true
					return StreamUpdate{}, waitErr
				}
				continue
			}
			s.closed = true
			return StreamUpdate{}, err
		}
		first := !s.sawEvent
		s.sawEvent = true
		update, err := s.decoder.Decode(event)
		if err != nil {
			if s.client.boundary && first {
				var api *APIError
				if errors.As(err, &api) && (rateLimitAPIError(api.codes()) || quotaAPIError(api.codes())) {
					err = &firstEventRateLimit{api}
				}
			}
			if strings.EqualFold(strings.TrimSpace(s.resp.Header.Get("x-should-retry")), "false") {
				err = &streamRetryVetoError{cause: err}
			}
			// In-band refusals use the same account capacity as HTTP errors.
			// Never mark a stream for replay once it delivered model output.
			slot := responseSlot(s.resp)
			if slot != nil && !s.yielded && s.ctx.Err() == nil {
				if api, ok := errors.AsType[*APIError](err); ok {
					api.capacityAdjusted = slot.refused(err)
				}
			}
			s.closeResp()
			if !s.yielded && s.ctx.Err() == nil {
				if s.adaptRejected(err, slot) {
					continue
				}
				full, body, recovered, recoveryErr := s.client.rebaseContinuation(s.request, err)
				if recoveryErr != nil {
					s.closed = true
					return StreamUpdate{}, recoveryErr
				}
				if recovered {
					s.request, s.body, s.floor, s.watch = full, body, 0, 0
					s.attempt--
					continue
				}
			}
			if s.canRetryStream(err) {
				if waitErr := s.client.backoff(s.ctx, s.attempt, nil, err); waitErr != nil {
					s.closed = true
					return StreamUpdate{}, waitErr
				}
				continue
			}
			s.closed = true
			return StreamUpdate{}, err
		}
		annotateFlattenedReasoning(&update, s.reasoningContentKind)
		if update.Done {
			s.sawDone = true
		}
		if isEmptyUpdate(update) && !update.Done {
			continue // framing-only event (comments, keep-alives)
		}
		if s.floor > 0 {
			s.held = append(s.held, update)
			if !update.Done {
				continue
			}
			if update, ok, err := s.settleChain(); ok || err != nil {
				return update, err
			}
			continue
		}
		if isEmptyUpdate(update) && update.Done {
			s.done()
			return StreamUpdate{}, io.EOF
		}
		if update.Usage != nil && update.Usage.PromptTokens < s.watch {
			ProveChain(s.request.ResponseContinuationScope, false)
		}
		// Accounting/framing alone does not commit model output. Once content,
		// reasoning, tools or opaque state is accepted, replay is never safe.
		output := update.ContentDelta != "" || update.ReasoningText() != "" || len(update.ToolCalls) > 0 || len(update.ProviderItems) > 0
		if output && !s.yielded {
			modelFirstOutput.Since(s.request.Model, s.started)
		}
		modelOutput.Add(uint64(updateOutputSize(update)))
		s.yielded = s.yielded || output
		if update.Done {
			s.done()
		}
		return update, nil
	}
}

func annotateFlattenedReasoning(update *StreamUpdate, kind reasoning.Kind) {
	if update == nil {
		return
	}
	for i := range update.Reasoning {
		if update.Reasoning[i].Kind == reasoning.Unknown {
			if kind == reasoning.InferredSummary || kind == reasoning.InferredRaw {
				update.Reasoning[i].Kind = kind
			} else {
				update.Reasoning[i].Kind = reasoning.Provisional
			}
		}
	}
}

func (s *ChatStream) canRetryStream(err error) bool {
	if s.attempt >= s.client.dial.MaxAttempts || !Retryable(err) {
		return false
	}
	return !s.yielded && s.ctx.Err() == nil
}

// settleChain ends the reply to a delta that had to prove its conversation. A
// reply that kept it is released to the reader. One that lost it is discarded
// and the whole conversation is sent in its place.
func (s *ChatStream) settleChain() (StreamUpdate, bool, error) {
	input := 0
	for _, update := range s.held {
		if update.Usage != nil {
			input = update.Usage.PromptTokens
		}
	}
	kept := input >= s.floor
	ProveChain(s.request.ResponseContinuationScope, kept)
	s.floor = 0
	if kept {
		s.yielded = true
		s.done()
		update := s.held[0]
		s.held = s.held[1:]
		return update, true, nil
	}
	s.closeResp()
	s.held, s.sawDone, s.sawEvent = nil, false, false
	full, body, err := s.client.wholeConversation(s.request)
	if err != nil {
		s.closed = true
		return StreamUpdate{}, false, err
	}
	s.request, s.body, s.watch = full, body, 0
	s.attempt--
	return StreamUpdate{}, false, nil
}

// done marks the stream finished and releases the response body.
func (s *ChatStream) done() {
	s.sawDone = true
	s.closed = true
	s.closeResp()
	s.finish(true)
}

// Close releases the underlying response, if any.
func (s *ChatStream) Close() error {
	s.finish(false)
	s.closed = true
	s.closeResp()
	if s.cancel != nil {
		s.cancel()
	}
	return nil
}

func (s *ChatStream) closeResp() {
	if s.resp != nil {
		_ = s.resp.Body.Close()
		s.resp = nil
	}
}

// establish runs the attempt loop until a 2xx streaming response with a
// framing reader is available, retrying transport errors and retryable
// statuses. It is called whenever a request must be (re)issued and no
// update has been yielded yet.
func (s *ChatStream) establish() error {
	c := s.client
	for s.attempt < c.dial.MaxAttempts {
		s.attempt++
		if err := s.ctx.Err(); err != nil {
			return err
		}
		resp, err := c.modelPost(s.ctx, c.chatURL(s.request), s.body)
		if err != nil {
			if ctxErr := s.ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if !Retryable(err) {
				return err
			}
			if s.attempt >= c.dial.MaxAttempts {
				return &ExhaustedError{Attempts: s.attempt, Cause: err}
			}
			if waitErr := c.backoff(s.ctx, s.attempt, nil, err); waitErr != nil {
				return waitErr
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			statusErr := readStatusError(resp, c.dial.MaxResponseBytes)
			if err := c.checkBinding(); err != nil {
				return err
			}
			if s.adaptRejected(statusErr, responseSlot(resp)) {
				continue
			}
			full, body, recovered, recoveryErr := c.rebaseContinuation(s.request, statusErr)
			if recoveryErr != nil {
				return recoveryErr
			}
			if recovered {
				s.request, s.body, s.floor, s.watch = full, body, 0, 0
				s.attempt--
				continue
			}
			if !statusErr.Retryable() {
				return statusErr
			}
			if s.attempt >= c.dial.MaxAttempts {
				return wrapExhausted(statusErr, s.attempt)
			}
			if waitErr := c.backoff(s.ctx, s.attempt, resp, statusErr); waitErr != nil {
				return waitErr
			}
			continue
		}
		reader, singleJSON, err := newStreamEventReader(resp, c.proto.Info().Streaming)
		if err != nil {
			_ = resp.Body.Close()
			return err
		}
		s.resp = resp
		s.reader = reader
		if singleJSON {
			s.decoder = chatResponseDecoder{proto: c.proto}
		} else {
			s.decoder = c.proto.NewStreamDecoder()
		}
		if c.onRequestAccepted != nil {
			c.onRequestAccepted()
		}
		modelConnect.Since(s.request.Model, s.started)
		return nil
	}
	return &ExhaustedError{Attempts: s.attempt, Cause: errors.New("stream not established")}
}

// --- models ---

// ListModels retrieves the provider's model list, following the protocol's
// pagination. Returns ErrModelsUnsupported when the protocol or endpoint
// does not offer a listing, and ErrUnauthorized when credentials are
// rejected.
func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
	lister, ok := c.proto.(ModelLister)
	info := c.proto.Info()
	if !ok || info.ModelsPath == "" {
		return nil, fmt.Errorf("%w: %s protocol has no models endpoint", ErrModelsUnsupported, info.ID)
	}

	// Model listing is a short interactive request; bound it even when the
	// dialer does not set an overall timeout.
	timeout := c.dial.RequestTimeout
	if timeout <= 0 {
		timeout = listingRequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var models []ModelInfo
	cursor := ""
	seen := map[string]struct{}{}
	for {
		endpoint := lister.ModelsURL(c.base, cursor)
		resp, err := c.do(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("%w: %s returned 404 for %s", ErrModelsUnsupported, info.ID, endpoint.Path)
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("%w: %s rejected the credentials (HTTP %d)", ErrUnauthorized, info.ID, resp.StatusCode)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			statusErr := readStatusError(resp, c.dial.MaxResponseBytes)
			return nil, statusErr
		}
		payload, err := readBounded(resp.Body, maxModelsResponseBytes)
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read models response: %w", err)
		}
		page, err := lister.DecodeModelsPage(payload)
		if err != nil {
			return nil, fmt.Errorf("parse models response: %w", err)
		}
		models = append(models, page.Models...)
		if page.Next == "" {
			break
		}
		if _, cyclic := seen[page.Next]; cyclic {
			return nil, fmt.Errorf("models pagination repeated cursor %q", page.Next)
		}
		seen[page.Next] = struct{}{}
		cursor = page.Next
	}

	sort.Slice(models, func(i, j int) bool {
		return strings.ToLower(models[i].ID) < strings.ToLower(models[j].ID)
	})
	if err := activeTierStore().replace(ctx, c.tierScope, c.binding, models); err != nil {
		return nil, fmt.Errorf("save model tiers: %w", err)
	}
	if err := c.rememberInputs(ctx, models); err != nil {
		return nil, fmt.Errorf("save model input support: %w", err)
	}
	c.applyInputLimits(models)
	return models, nil
}

const maxModelsResponseBytes = 16 << 20

// --- internals ---

// withTimeout applies the dialer's overall request timeout, if configured.
func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if c.dial.RequestTimeout > 0 {
		return context.WithTimeout(ctx, c.dial.RequestTimeout)
	}
	return context.WithCancel(ctx)
}

// chatURL resolves the chat endpoint for one request. Protocols that name
// the model or the streaming method in the path build it themselves.
func (c *Client) chatURL(req *ChatRequest) *url.URL {
	if endpoint, ok := c.proto.(ChatEndpoint); ok && req != nil {
		return endpoint.ChatURL(c.base, req.Model, req.Stream)
	}
	return joinPath(c.base, c.proto.Info().ChatPath)
}

// encodeChatRequest serializes the request and merges request extras.
func (c *Client) encodeChatRequest(req *ChatRequest) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("request is nil")
	}
	req = c.withContinuationPolicy(req)
	body, err := c.proto.EncodeRequest(req)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	learner, learns := c.proto.(ModelLimitLearner)
	if len(c.requestExtras) > 0 || learns || c.connection != nil && c.connection.openRouter != nil {
		merged, err := decodeJSONObject(body)
		if err != nil {
			return nil, fmt.Errorf("merge request extras: %w", err)
		}
		mergeExtras(merged, c.requestExtras, nestedExtraKeys(c.proto))
		if tier, ok := merged["service_tier"].(string); ok && c.tierScope != "" {
			if offered, listed := activeTierStore().get(c.tierScope)[req.Model]; listed && tier != "default" && !slices.Contains(offered.Offered, tier) {
				delete(merged, "service_tier")
			}
		}
		if learns {
			key := c.modelLimitKey(learner, req.Model)
			learner.FinalizeRequest(merged, func(kind LearnedLimit) bool {
				key.kind = kind
				return slices.Contains(req.projection.limits, kind) || key.scope != "" && activeLearnedLimits().get(key) != 0
			})
		}
		if err := c.connection.applyOpenRouter(req.Model, merged); err != nil {
			return nil, err
		}
		if body, err = json.Marshal(merged); err != nil {
			return nil, fmt.Errorf("marshal request extras: %w", err)
		}
	}
	if c.onRequestEncoded != nil {
		c.onRequestEncoded(body)
	}
	return body, nil
}

func (c *Client) withContinuationPolicy(req *ChatRequest) *ChatRequest {
	if req == nil {
		return req
	}
	allowed := req.ResponseContinuationScope != "" &&
		c.proto.Info().ID == "openai-responses" &&
		c.requestExtras["store"] != false &&
		c.requestExtras["truncation"] != "auto"
	for _, key := range []string{"input", "instructions", "model", "conversation", "previous_response_id"} {
		if _, exists := c.requestExtras[key]; exists {
			allowed = false
		}
	}
	// A boundary request cannot send its work a second time.
	allowed = allowed && (!c.boundary || PlanResponseContinuation(req).Floor == 0)
	if allowed && req.MediaReplayRecovery == c.mediaReplayRecovery {
		return req
	}
	copy := *req
	if !allowed {
		copy.ResponseContinuationScope = ""
	}
	copy.MediaReplayRecovery = c.mediaReplayRecovery
	return &copy
}

// A rejected reference is a failed context lookup, not an accepted model
// generation. Recover once within the same deadline, before any output, using
// the authoritative full local request. Other errors keep normal retry policy.
func (c *Client) rebaseContinuation(req *ChatRequest, cause error) (*ChatRequest, []byte, bool, error) {
	if c.boundary || c.proto.Info().ID != "openai-responses" || req == nil || RejectedAccount(cause) != nil {
		return nil, nil, false, nil
	}
	plan := planResponseContinuation(req, false)
	if plan.PreviousResponseID == "" {
		return nil, nil, false, nil
	}
	rejectedReference := continuationUnavailable(cause)
	rejectedMediaReplay := c.mediaReplayRecovery && continuationMediaReplayRejected(req, plan, cause)
	if !rejectedReference && !rejectedMediaReplay {
		return nil, nil, false, nil
	}
	full, body, err := c.wholeConversation(req)
	if err != nil {
		return nil, nil, false, err
	}
	if rejectedMediaReplay {
		if err := RecordResponseMediaReplayLimitation(req.ResponseContinuationScope); err != nil {
			logIf(func(lg *logger.Logger) {
				lg.Warn("RESPONSES", "media_replay_limitation_save_failed", "error", err.Error())
			})
		}
		logIf(func(lg *logger.Logger) {
			scope := req.ResponseContinuationScope
			if len(scope) > 12 {
				scope = scope[:12]
			}
			lg.Warn("RESPONSES", "media_replay_recovered", "scope", scope)
		})
	}
	if c.onRequestEncoded != nil {
		c.onRequestEncoded(bytes.Clone(body))
	}
	if c.onRetry != nil {
		c.onRetry(1, 0, cause)
	}
	return full, body, true, nil
}

// wholeConversation encodes req without its stored prefix.
func (c *Client) wholeConversation(req *ChatRequest) (*ChatRequest, []byte, error) {
	full := *req
	full.ResponseContinuationScope = ""
	body, err := c.encodeChatRequest(&full)
	return &full, body, err
}

// decodeJSONObject decodes an encoded request body for merging. Numbers stay
// json.Number, so large integers in tool arguments keep their exact digits.
func decodeJSONObject(body []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("request body is not a JSON object")
	}
	return object, nil
}

// maxLearnedReencodes bounds the re-encodes one request may make while it
// learns limits. It is shared by all schema and feature adaptations.
const maxLearnedReencodes = 5

// mergeExtras writes src into dst. A nested key whose values are objects on
// both sides merges field by field; src wins for every field it sets.
func mergeExtras(dst, src map[string]any, nested []string) {
	for key, value := range src {
		next, objectValue := value.(map[string]any)
		current, objectCurrent := dst[key].(map[string]any)
		if objectValue && objectCurrent && slices.Contains(nested, key) {
			combined := cloneAnyMap(current)
			for field, item := range next {
				combined[field] = cloneAnyValue(item)
			}
			dst[key] = combined
			continue
		}
		dst[key] = cloneAnyValue(value)
	}
}

func nestedExtraKeys(proto Protocol) []string {
	if nested, ok := proto.(NestedRequestExtras); ok {
		return nested.NestedExtraKeys()
	}
	return nil
}

func withStreamFlag(req *ChatRequest, stream bool) *ChatRequest {
	if req == nil {
		req = &ChatRequest{}
	}
	clone := *req
	clone.Stream = stream
	if stream && clone.StreamOptions == nil {
		// Crude charges each request and sizes context from usage. Chat
		// Completions streams send usage only on request.
		clone.StreamOptions = &StreamOptions{IncludeUsage: true}
	}
	return &clone
}

// do issues one HTTP attempt with composed headers, upload progress, and
// bounded error reporting. It does not inspect the response body.
func (c *Client) do(ctx context.Context, method string, endpoint *url.URL, body []byte) (*http.Response, error) {
	watch, attemptCtx := newProgressWatch(ctx, c.stall)
	attemptCtx = httptrace.WithClientTrace(attemptCtx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { watch.gotConn(info.Conn) },
	})
	var reader io.Reader
	var getBody func() (io.ReadCloser, error)
	if body != nil {
		progress := newUploadProgressReader(bytes.NewReader(body), int64(len(body)), c.onUploadProgress)
		reader = &watchedUploadReader{inner: progress, watch: watch, total: int64(len(body))}
		getBody = func() (io.ReadCloser, error) {
			progress := newUploadProgressReader(bytes.NewReader(body), int64(len(body)), c.onUploadProgress)
			return io.NopCloser(&watchedUploadReader{inner: progress, watch: watch, total: int64(len(body))}), nil
		}
	} else {
		watch.setPhase("response headers")
	}
	req, err := http.NewRequestWithContext(attemptCtx, method, endpoint.String(), reader)
	if err != nil {
		watch.stop()
		return nil, fmt.Errorf("create request: %w", err)
	}
	if body != nil {
		req.Body = io.NopCloser(reader)
		req.GetBody = getBody
		if c.onUploadProgress != nil {
			c.onUploadProgress(0, int64(len(body)))
		}
		req.ContentLength = int64(len(body))
	}
	headers, err := c.headerSource(attemptCtx)
	if err != nil {
		cause := context.Cause(attemptCtx)
		watch.stop()
		if stalled, ok := errors.AsType[*ProgressStallError](cause); ok {
			return nil, stalled
		}
		return nil, fmt.Errorf("resolve request headers: %w", err)
	}
	for key, values := range headers {
		for _, value := range values {
			req.Header.Set(key, value)
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream, application/x-ndjson, application/json")
	}
	// A slot wait or header callback may outlive this client's binding.
	// Check even for anonymous endpoints and custom header sources.
	if err := c.checkBinding(); err != nil {
		watch.stop()
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		cause := context.Cause(attemptCtx)
		watch.stop()
		if stalled, ok := errors.AsType[*ProgressStallError](cause); ok {
			return nil, stalled
		}
		return nil, err
	}
	if body != nil {
		// The request was handed to the transport; report completion.
		reportUploadComplete(int64(len(body)), c.onUploadProgress)
	}
	watch.setPhase("download")
	resp.Body = &watchedReadCloser{inner: resp.Body, watch: watch, ctx: attemptCtx}
	return resp, nil
}

func (c *Client) checkBinding() error {
	if err := c.binding.check(); err != nil {
		return err
	}
	if c.connection != nil && c.connection.boundAccount() != c.binding {
		return errAccountChanged
	}
	return nil
}

// backoff waits before the next attempt, firing the retry callback.
func (c *Client) backoff(ctx context.Context, attempt int, resp *http.Response, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.checkBinding(); err != nil {
		return err
	}
	// Some APIs advise the delay in the error body (google.rpc.RetryInfo),
	// which readStatusError already consumed into the typed error.
	delay := max(serverHintedDelay(resp, attempt, c.dial), AdvisedRetryDelay(cause))
	logIf(func(lg *logger.Logger) {
		lg.Warn("RETRY", "attempt", "protocol", c.proto.Info().ID, "attempt", attempt,
			"backoff_ms", delay.Milliseconds(), "error", cause.Error())
	})
	if c.onRetry != nil {
		c.onRetry(attempt, delay, cause)
	}
	modelRetries.Inc()
	metrics.Note(metrics.GroupAgents, "Provider retry", c.proto.Info().ID, cause.Error(), "warn")
	err := retry.WaitInterruptible(ctx, delay, c.retryInterrupt, c.retryRouteChanged)
	if errors.Is(err, retry.ErrInterrupted) {
		return ErrRetryWaitInterrupted
	}
	return err
}

// ExhaustedError reports that every attempt failed.
type ExhaustedError struct {
	Attempts int
	Cause    error
}

func (e *ExhaustedError) Error() string {
	return fmt.Sprintf("request failed after %d attempts: %v", e.Attempts, e.Cause)
}
func (e *ExhaustedError) Unwrap() error { return e.Cause }

// StatusError is a non-2xx HTTP response with its parsed message.
type StatusError struct {
	capacityAdjusted bool
	// Keep the provider's undecorated message for feature matching. Message
	// includes diagnostic prefixes such as Gemini's uppercase INVALID_ARGUMENT.
	providerMessage string
	Param           string
	APIType         string
	APICode         string
	StatusCode      int
	Message         string
	RequestID       string
	Code            string
	RetryHint       string
	// RetryAfter is a bounded server-advised cooldown, retained when a request
	// attempt budget is exhausted so the supervising task can pace recovery.
	RetryAfter time.Duration
	recheckAt  time.Time // Account limits can outlast the automatic cooldown ceiling.
}

func (e *StatusError) Error() string {
	message := e.Message
	if message == "" {
		message = http.StatusText(e.StatusCode)
	}
	if e.RequestID != "" {
		message += " (request " + e.RequestID + ")"
	}
	return fmt.Sprintf("API %d: %s", e.StatusCode, message)
}

// Retryable reports whether the status classically warrants a retry.
func (e *StatusError) Retryable() bool {
	return retryableAPIStatus(e.StatusCode, e.Code+" "+e.APIType+" "+e.APICode, e.Param, e.RetryHint)
}

// readStatusError consumes a non-2xx response into a StatusError, parsing
// the provider's error envelope when present.
func readStatusError(resp *http.Response, maxBody int64) *StatusError {
	defer resp.Body.Close()
	body, readErr := readBounded(resp.Body, min64(maxBody, 1<<20))
	// Some streaming endpoints frame an error response as SSE even when the
	// status is not 2xx (the Gemini Interactions API).
	body = sseErrorPayload(body)
	message := strings.TrimSpace(string(body))
	if readErr != nil {
		message = readErr.Error()
	}

	var envelope struct {
		Error   *wireError      `json:"error"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		if envelope.Error != nil && envelope.Error.Message != "" {
			message = envelope.Error.Message
			if label := firstNonEmptyString(envelope.Error.Type, envelope.Error.Status); label != "" {
				message = label + ": " + message
			}
			// A numeric code that repeats the HTTP status adds nothing.
			if code := fmt.Sprint(envelope.Error.Code); envelope.Error.Code != nil && code != "" && code != strconv.Itoa(resp.StatusCode) {
				message = fmt.Sprintf("%v: %s", envelope.Error.Code, message)
			}
		} else if envelope.Message != "" {
			message = envelope.Message
		} else if len(envelope.Detail) != 0 && envelope.Detail[0] == '"' {
			_ = json.Unmarshal(envelope.Detail, &message)
		}
	} else {
		// Native Ollama uses a string instead of an error object.
		var simple struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &simple) == nil && simple.Error != "" {
			envelope.Error = &wireError{Message: simple.Error}
			message = simple.Error
		}
	}
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	api := &APIError{}
	if envelope.Error != nil {
		api = envelope.Error.decoded()
	}
	code := api.codes()
	google := api.details
	now := time.Now()
	retryAfter := retry.ServerDelay(resp, 0, now)
	if google.RetryDelay > retryAfter {
		retryAfter = retry.Clamp(google.RetryDelay)
	}
	// A retry deadline is timing evidence, not a billing verdict.
	advised, hasAdvice := retry.AdvisedDelay(resp, now)
	advised = max(advised, google.RetryDelay)
	var recheckAt time.Time
	if hasAdvice || google.RetryDelay > 0 {
		recheckAt = now.Add(advised)
	}
	// A plan usage limit names its own end, which outlasts any retry advice.
	if api.resetsAt.After(recheckAt) {
		recheckAt = api.resetsAt
	}
	status := &StatusError{
		providerMessage: api.Message,
		Param:           api.Param,
		APIType:         api.Type,
		APICode:         api.Code,
		StatusCode:      resp.StatusCode,
		Message:         message,
		RequestID:       firstNonEmptyString(resp.Header.Get("request-id"), resp.Header.Get("x-request-id")),
		Code:            code,
		RetryHint:       strings.ToLower(strings.TrimSpace(resp.Header.Get("x-should-retry"))),
		RetryAfter:      retryAfter,
		recheckAt:       recheckAt,
	}
	// Ollama Cloud repeats the request ID in its error string. Match the
	// provider's verdict without that suffix only when the header agrees.
	// Preserve the complete message for diagnostics.
	if status.RequestID != "" {
		status.providerMessage = strings.TrimSuffix(status.providerMessage, " (ref: "+status.RequestID+")")
	}
	if slot := responseSlot(resp); slot != nil {
		status.capacityAdjusted = slot.refused(status)
	}
	return status
}

// sseErrorPayload returns the data of the first SSE event in body, or body
// unchanged when it is not SSE-framed.
func sseErrorPayload(body []byte) []byte {
	trimmed := bytes.TrimSpace(body)
	if !bytes.HasPrefix(trimmed, []byte("event:")) && !bytes.HasPrefix(trimmed, []byte("data:")) {
		return body
	}
	for line := range bytes.SplitSeq(trimmed, []byte("\n")) {
		if data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
			return bytes.TrimSpace(data)
		}
	}
	return body
}

func readBounded(reader io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrResponseTooLarge, limit)
	}
	return body, nil
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// --- response framing ---

// streamEventReader yields protocol-agnostic stream events from a response
// body of a given framing.
type streamEventReader interface {
	next() (StreamEvent, error)
}

// newStreamEventReader picks the framing for a 2xx response body. Content
// type wins when it is explicit; otherwise the protocol's declared framing
// is the default, with a JSON sniff protecting against servers that ignore
// the stream flag and answer with one JSON document.
// newStreamEventReader picks the framing reader for a response. The returned
// boolean reports a single-JSON payload, which must be decoded through the
// protocol's non-streaming response schema rather than its event schema.
func newStreamEventReader(resp *http.Response, declared StreamFraming) (streamEventReader, bool, error) {
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	body := bufio.NewReader(resp.Body)
	switch mediaType {
	case "application/x-ndjson", "application/json-seq":
		return &ndjsonEventReader{reader: body}, false, nil
	case "application/json":
		// Some gateways label NDJSON streams "application/json". A second
		// top-level value in the body wins over the header.
		if peeked, _ := body.Peek(ndjsonSniffBytes); looksLikeNDJSON(peeked) {
			return &ndjsonEventReader{reader: body}, false, nil
		}
		reader, err := newSingleJSONEventReader(body)
		return reader, true, err
	case "text/event-stream":
		return &sseEventReader{reader: NewSSEReader(body)}, false, nil
	}
	if declared == FramingNDJSON {
		// A server that ignored stream=true answers with one (possibly
		// pretty-printed) document, which line framing would shred. Sniff:
		// a single top-level value routes through the non-streaming schema.
		peeked, _ := body.Peek(ndjsonSniffBytes)
		if trimmed := bytes.TrimSpace(peeked); len(trimmed) > 0 && !looksLikeNDJSON(peeked) {
			reader, err := newSingleJSONEventReader(body)
			return reader, true, err
		}
		return &ndjsonEventReader{reader: body}, false, nil
	}
	peeked, _ := body.Peek(512)
	trimmed := bytes.TrimSpace(peeked)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		reader, err := newSingleJSONEventReader(body)
		return reader, true, err
	}
	return &sseEventReader{reader: NewSSEReader(body)}, false, nil
}

// ndjsonSniffBytes bounds the body prefix inspected for framing detection.
const ndjsonSniffBytes = 4096

// looksLikeNDJSON reports whether the inspected prefix holds more than one
// top-level JSON value. A first value that runs past the inspected prefix
// (unexpected EOF) is assumed to be a single document; misrouted payloads
// still recover through the decoders' own tolerance.
func looksLikeNDJSON(peeked []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(peeked))
	var value json.RawMessage
	if err := dec.Decode(&value); err != nil {
		return false
	}
	return len(bytes.TrimSpace(peeked[dec.InputOffset():])) > 0
}

// chatResponseDecoder adapts a protocol's non-streaming response decoder to
// the stream decoder interface. It is selected when a provider answers a
// streaming request with one JSON document (Content-Type application/json or
// a JSON-sniffed body), whose schema follows the non-streaming response,
// which differs from the event schema for several protocols.
type chatResponseDecoder struct {
	proto Protocol
}

func (d chatResponseDecoder) Decode(event StreamEvent) (StreamUpdate, error) {
	resp, err := d.proto.DecodeResponse(event.Data)
	if err != nil {
		return StreamUpdate{}, err
	}
	update := chatResponseToUpdate(resp)
	update.Done = true
	return update, nil
}

// chatResponseToUpdate flattens a non-streaming response into a single
// terminal update.
func chatResponseToUpdate(resp *ChatResponse) StreamUpdate {
	var update StreamUpdate
	if resp == nil {
		return update
	}
	update.CheckpointUsage = resp.CheckpointUsage
	update.ContinuationID = resp.ContinuationID
	update.ContinuationReason = resp.ContinuationReason
	if len(resp.Choices) > 0 {
		choice := resp.Choices[0]
		update.FinishReason = choice.FinishReason
		message := choice.Message
		update.ContentDelta = message.ContentString()
		trace := firstNonEmpty(message.ReasoningContent, message.Reasoning)
		display := message.ReasoningDisplay
		if display.Start > 0 && display.Start < len(trace) {
			update.Reasoning = append(update.Reasoning, reasoning.Delta{Text: strings.TrimSuffix(trace[:display.Start], "\n\n"), Kind: display.Kind, BlockID: "initial"})
			trace = trace[display.Start:]
		}
		update.Reasoning = append(update.Reasoning, reasoning.Delta{Text: trace, Kind: display.Kind, BlockID: firstNonEmpty(display.BlockID, "latest")})
		for _, call := range message.ToolCalls {
			update.ToolCalls = append(update.ToolCalls, ToolCallDelta{
				Index: call.Index, ID: call.ID, Type: call.Type,
				Name: call.Function.Name, Arguments: call.Function.Arguments,
				ReplaceArguments: true,
			})
		}
		update.ProviderItems = message.ProviderItems
	}
	if resp.Usage != nil {
		usage := resp.Usage.normalized()
		usage.ServiceTier = resp.ServiceTier
		update.Usage = &usage
	}
	return update
}

// sseEventReader adapts SSEReader to the streamEventReader interface,
// dropping comment-only events.
type sseEventReader struct {
	reader *SSEReader
}

func (r *sseEventReader) next() (StreamEvent, error) {
	for {
		event, err := r.reader.Next()
		if err != nil {
			return StreamEvent{}, err
		}
		if len(event.Data) == 0 && event.Event == "" {
			continue
		}
		return event, nil
	}
}

// ndjsonEventReader yields one event per non-empty line of a
// newline-delimited JSON body.
type ndjsonEventReader struct {
	reader *bufio.Reader
}

func (r *ndjsonEventReader) next() (StreamEvent, error) {
	return r.nextWithin(DefaultMaxResponseBytes)
}

// A streamed record is one buffered JSON response, not the entire turn.
// Check fragments before joining them. ReadBytes would first collect the
// entire line, then copy it again, even if a provider never sent a newline.
func (r *ndjsonEventReader) nextWithin(limit int) (StreamEvent, error) {
	var line []byte
	remaining := limit
	for {
		part, err := r.reader.ReadSlice('\n')
		part = bytes.TrimSuffix(part, []byte{'\n'})
		if len(part) > remaining {
			return StreamEvent{}, fmt.Errorf("%w: JSON event exceeds %d bytes", ErrResponseTooLarge, limit)
		}
		remaining -= len(part)
		if len(line) == 0 {
			part = bytes.TrimLeft(part, " \t\r")
		}
		line = append(line, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return StreamEvent{}, err
		}
		if data := bytes.TrimSpace(line); len(data) != 0 {
			return StreamEvent{Data: data}, nil
		}
		if err != nil {
			return StreamEvent{}, err
		}
		line, remaining = nil, limit
	}
}

// singleJSONEventReader presents a full non-streaming JSON body as exactly
// one event, so protocols whose server ignored stream=true still flow
// through the stream decoder pipeline.
type singleJSONEventReader struct {
	body     []byte
	consumed bool
}

func newSingleJSONEventReader(reader *bufio.Reader) (*singleJSONEventReader, error) {
	body, err := readBounded(reader, DefaultMaxResponseBytes)
	if err != nil {
		return nil, err
	}
	return &singleJSONEventReader{body: body}, nil
}

func (r *singleJSONEventReader) next() (StreamEvent, error) {
	if r.consumed {
		return StreamEvent{}, io.EOF
	}
	r.consumed = true
	return StreamEvent{Data: r.body}, nil
}

func isEmptyUpdate(update StreamUpdate) bool {
	return update.ContentDelta == "" && update.ReasoningText() == "" &&
		len(update.ToolCalls) == 0 && len(update.ProviderItems) == 0 &&
		update.FinishReason == "" && update.Usage == nil && update.ContinuationID == "" && update.ContinuationReason == ""
}
