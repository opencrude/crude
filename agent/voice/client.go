package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/internal/audio"

	"github.com/coder/websocket"
)

// Client runs one voice service on one account. The account's provider
// supplies its address, credentials (refreshed per request), proxy and
// trust settings; the client never copies a credential.
type Client struct {
	account *provider.Provider
	service Service
	http    *http.Client
	now     func() time.Time
	// mediaIP, when set, limits the addresses a WebRTC call may use. Tests
	// stay on loopback: a port on a network adapter makes the Windows
	// firewall ask the person about every new test program.
	mediaIP func(net.IP) bool
}

// Open prepares a client for a service of the account bound to p.
func Open(p *provider.Provider, s Service) (*Client, error) {
	if p == nil {
		return nil, errors.New("the account for voice is unavailable. Choose another account in Settings")
	}
	hc, err := p.HTTPClient()
	if err != nil {
		return nil, err
	}
	// A redirect must not transfer custom account headers or a recording
	// to another origin. Preserve stricter checks from the network owner.
	previous := hc.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && (req.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(req.URL.Host, via[0].URL.Host)) {
			return http.ErrUseLastResponse
		}
		if previous != nil {
			return previous(req, via)
		}
		if len(via) >= 10 {
			return errors.New("too many voice service redirects")
		}
		return nil
	}
	return &Client{account: p, service: s, http: hc, now: time.Now}, nil
}

// Service is the catalog entry the client runs.
func (c *Client) Service() Service { return c.service }

// SpeechRequest is text to speak and how to speak it. Empty fields take the
// service's defaults.
type SpeechRequest struct {
	Text  string
	Model string
	Voice string
	// Style is a natural-language direction ("calm, slow, warm") for
	// services that take one, or one of the service's Styles.
	Style string
	// Speed is the speaking rate, 1 for normal; zero leaves it out.
	Speed float64
	// Language is a BCP 47 hint for services that need one.
	Language string
}

// TranscriptionRequest is speech to turn into text.
type TranscriptionRequest struct {
	Audio audio.Clip
	Model string
	// Language is an ISO 639-1 hint; empty detects it.
	Language string
	// Prompt is vocabulary or context that improves accuracy (names,
	// identifiers in the current project).
	Prompt string
}

// Transcript is the text of a recording.
type Transcript struct {
	Text     string
	Language string
}

// Sink receives streamed speech as mono PCM at rate. Returning an error
// stops the stream.
type Sink func(samples []int16, rate int) error

// Saved is encoded speech for a file.
type Saved struct {
	Data []byte
	// Format is the file format ("mp3", "wav", ...).
	Format string
}

// ErrUnsupported reports a request the service cannot do.
var ErrUnsupported = errors.New("this voice service cannot do that")

func (c *Client) model(requested string) string {
	if requested != "" {
		return requested
	}
	return c.service.AutomaticModel(c.now())
}

func (c *Client) voice(requested, model string) string {
	if requested != "" {
		return requested
	}
	return c.service.DefaultVoiceFor(model)
}

// endpoint resolves a catalog path against the account's API base. A WebSocket
// service on an HTTP base switches the scheme.
func (c *Client) endpoint(path string, socket bool) (*url.URL, error) {
	ref, err := url.Parse(path)
	if err != nil {
		return nil, fmt.Errorf("voice: catalog path %q: %w", path, err)
	}
	var u *url.URL
	if ref.IsAbs() {
		u = ref
	} else {
		base, err := url.Parse(strings.TrimSpace(c.account.BaseURL))
		if err != nil || base.Scheme == "" || base.Host == "" {
			return nil, errors.New("the account has no address. Add the address in Settings > Accounts")
		}
		if !strings.HasSuffix(base.Path, "/") {
			base.Path += "/"
		}
		u = base.ResolveReference(ref)
	}
	if socket {
		switch u.Scheme {
		case "https":
			u.Scheme = "wss"
		case "http":
			u.Scheme = "ws"
		}
	}
	return u, nil
}

// headers resolves the account's credentials and connection headers. The
// chat protocol's own feature flags (OpenAI-Beta and similar) are removed:
// they select chat behavior, not voice.
func (c *Client) headers(ctx context.Context) (http.Header, error) {
	h, err := c.account.RequestHeaders(ctx)
	if err != nil {
		return nil, fmt.Errorf("the account could not sign in: %w", err)
	}
	h.Del("Openai-Beta")
	h.Del("Content-Type")
	h.Del("Accept")
	return h, nil
}

// post sends one HTTP request and returns a successful response. A failed
// response is closed and becomes a statusError.
func (c *Client) post(ctx context.Context, u *url.URL, contentType string, body io.Reader, extra map[string]string) (*http.Response, error) {
	return c.do(ctx, http.MethodPost, u, contentType, body, extra)
}

func (c *Client) do(ctx context.Context, method string, u *url.URL, contentType string, body io.Reader, extra map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	h, err := c.headers(ctx)
	if err != nil {
		return nil, err
	}
	req.Header = h
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for key, value := range c.service.Headers {
		req.Header.Set(key, value)
	}
	for key, value := range extra {
		req.Header.Set(key, value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("could not reach the voice service: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, readStatusError(resp)
	}
	return resp, nil
}

// maxJSONResponse bounds a JSON answer; maxAudioResponse bounds encoded
// speech (about an hour of 24 kHz PCM).
const (
	maxJSONResponse  = 8 << 20
	maxAudioResponse = 192 << 20
)

// StatusError is a refused voice request. Message is the service's own
// explanation when it gave one in JSON, shortened; the request is never echoed.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	switch {
	case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
		return fmt.Sprintf("The account refused the voice request (HTTP %d). Check the account in Settings > Accounts.", e.Status)
	case e.Status == http.StatusTooManyRequests:
		return "The voice service is at its rate limit or quota (HTTP 429). Try again later."
	case e.Message != "":
		return fmt.Sprintf("The voice service refused the request (HTTP %d): %s", e.Status, e.Message)
	default:
		return fmt.Sprintf("The voice service refused the request (HTTP %d). Check the voice model in Settings > Voice.", e.Status)
	}
}

func readStatusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	return &StatusError{Status: resp.StatusCode, Message: errorMessage(body)}
}

// errorMessage takes the explanation out of the usual JSON error shapes.
func errorMessage(body []byte) string {
	var doc any
	if json.Unmarshal(body, &doc) != nil {
		return ""
	}
	for _, path := range []string{"error.message", "message", "detail", "error", "base_resp.status_msg", "msg"} {
		if s := lookupString(doc, path); s != "" {
			return shorten(s, 240)
		}
	}
	return ""
}

func shorten(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// RefusedError is a live call that opened, but whose service does not take the
// settings that Crude needs. It would talk without them, as somebody else.
type RefusedError struct{ Message string }

func (e *RefusedError) Error() string {
	return "The voice service does not support this call: " + e.Message + " Choose another model in Settings > Voice."
}

var errMediaProxy = errors.New("the proxy refused voice media")
var errMediaLost = errors.New("the proxy media path is unavailable")

// errNoPath ends a call whose packets no longer arrive.
var errNoPath = errors.New("the voice call lost its network path")

// Lost reports a failure that can pass. The proof is on permanence, as for
// every other provider failure: networks keep inventing new ways to break.
func Lost(err error) bool {
	if _, plain := errors.AsType[PlainError](err); plain || err == nil || errors.Is(err, context.Canceled) || errors.Is(err, errMediaProxy) {
		return false
	}
	if _, refused := errors.AsType[*RefusedError](err); refused {
		return false
	}
	if status, ok := errors.AsType[*StatusError](err); ok {
		return status.Status == http.StatusRequestTimeout || status.Status >= 500
	}
	return !provider.Permanent(err) && websocket.CloseStatus(err) != websocket.StatusPolicyViolation
}

// Refused reports that the service, or the way to it, does not allow this kind
// of voice. Another way to talk can still work with the same account.
func Refused(err error) bool {
	_, status := errors.AsType[*StatusError](err)
	_, refused := errors.AsType[*RefusedError](err)
	return status || refused || errors.Is(err, errMediaProxy) || errors.Is(err, errMediaLost)
}

// PlainError is a problem that is not the voice service's, in words for the
// person.
type PlainError string

func (e PlainError) Error() string { return string(e) }

// PublicError keeps credential-bearing transport URLs, provider diagnostics
// and echoed request headers out of the voice stream and tool results.
func PublicError(err error) string {
	if plain, ok := errors.AsType[PlainError](err); ok {
		return string(plain)
	}
	if errors.Is(err, errMediaProxy) || errors.Is(err, errMediaLost) {
		return "ChatGPT voice cannot use your proxy. Choose another live account or Separate services in Settings › Voice. Or let it connect directly in Settings › Proxy: it then sees your real address."
	}
	if status, ok := errors.AsType[*StatusError](err); ok {
		return (&StatusError{Status: status.Status}).Error()
	}
	if _, refused := errors.AsType[*RefusedError](err); refused {
		return "This model does not support a call with Crude on your account. Choose another model in Settings › Voice."
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The voice service did not respond. Check the connection."
	}
	if errors.Is(err, context.Canceled) {
		return "Voice stopped."
	}
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
		return "Crude cannot connect to the voice service. Check the network, the VPN and Settings › Proxy."
	}
	if _, network := errors.AsType[net.Error](err); Lost(err) && (network || errors.Is(err, errNoPath) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)) {
		return "The connection to the voice service was lost. Check the network."
	}
	return "The voice service could not complete the request. Check the account and model in Settings > Voice."
}
