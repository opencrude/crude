package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	webSearchBodyLimit        = 1 << 20
	webSearchQueryLimit       = 4 << 10
	webSearchObservationLimit = 512
)

// webSearchError is a complete user-facing message, also shown in the
// latest outcome. It never includes provider-supplied diagnostics.
type webSearchError string

func (e webSearchError) Error() string { return string(e) }

const (
	errWebSearchUnsupported = webSearchError("This account cannot search the web. Choose another account.")
	errWebSearchConnection  = webSearchError("Could not open the search connection. Check the account and Network settings.")
	errWebSearchAuth        = webSearchError("Could not use the account key. Check the account in Settings.")
	errWebSearchReplay      = webSearchError("A request header permits repeat searches. Remove the idempotency header in Settings.")
	errWebSearchRead        = webSearchError("Could not read the search response. Try again.")
	errWebSearchNoSources   = webSearchError("The account did not return search sources. Choose a model that can search the web.")
)

type webSearchTimeoutError struct{}

func (webSearchTimeoutError) Error() string { return "The search did not finish in time." }
func (webSearchTimeoutError) Unwrap() error { return context.DeadlineExceeded }

// WebSearchSource is source evidence from native search, not generated prose.
// Snippet is empty when the protocol does not report an excerpt.
type WebSearchSource struct{ URL, Title, Snippet string }

// WebSearchSupport reads the search capability of a saved account without
// probing it. Support does not prove that a selected model can search.
func WebSearchSupport(account Account) (supported, needsModel bool) {
	if account.ID == "" || account.OAuth != nil || account.Connection.AuthType == AuthChatGPT {
		return false, false
	}
	id, _ := canonicalProtocolID(account.Connection.APIStandard)
	protocol, _ := ProtocolByID(id)
	search := webSearchFor(account.SupportsOpenRouter(), protocol)
	return search.kind != WebSearchNone, search.kind == WebSearchTool
}

type webSearchDefinition struct {
	codec    WebSearchCodec
	kind     WebSearchKind
	path     string   // optional override resolved against the account's API base
	protocol Protocol // alternate protocol for this request only
}

// webSearchFor is shared by the Settings picker, route saves, observations
// and requests. A gateway capability does not enable generic Chat Completions.
func webSearchFor(openRouter bool, protocol Protocol) webSearchDefinition {
	if openRouter {
		return webSearchDefinition{
			codec: openRouterSearchCodec{}, kind: WebSearchTool, path: "responses", protocol: &OpenAIResponsesStandard{},
		}
	}
	if protocol == nil {
		return webSearchDefinition{}
	}
	info := protocol.Info()
	if codec, ok := protocol.(WebSearchCodec); ok &&
		(info.WebSearch == WebSearchTool || (info.WebSearch == WebSearchEndpoint && info.WebSearchPath != "")) {
		return webSearchDefinition{codec: codec, kind: info.WebSearch, path: info.WebSearchPath}
	}
	return webSearchDefinition{}
}

// WebSearchObservation describes the latest search outcome for an account and,
// for hosted tools, the specific model. It contains no query or result content.
type WebSearchObservation struct {
	Working bool
	Detail  string
	Results int
	Latency time.Duration
	At      time.Time
}

// A distinct, non-zero-sized token keeps observations separate after removal
// and re-addition without retaining a slot or its credentials in the cache.
type webSearchGeneration struct{ _ byte }

type webSearchObservationKey struct {
	scope, account, model string
	generation            *webSearchGeneration
}

type webSearchRecord struct {
	observation WebSearchObservation
	sequence    uint64
}

type webSearchObservationStore struct {
	sync.Mutex
	entries  map[webSearchObservationKey]webSearchRecord
	sequence uint64
}

var webSearchObservations = webSearchObservationStore{}

func (p *Provider) webSearchObservationKey(model string) webSearchObservationKey {
	router := p.SupportsOpenRouter()
	if webSearchFor(router, p.Protocol()).kind != WebSearchTool {
		model = ""
	}
	p.authMu.RLock()
	key := webSearchObservationKey{account: p.AccountID, model: model}
	if p.binding != nil {
		key.generation = p.binding.slot.search
	}
	p.authMu.RUnlock()
	// A successful search on a different upstream route is not evidence that
	// the newly permitted providers can search with this model.
	if router {
		key.scope = p.requestScope("web-search-v1", model)
	} else {
		key.scope = p.ReplayScope()
	}
	return key
}

// WebSearchObservation returns the last outcome in this process. Endpoint
// searches are scoped to the account and do not distinguish models.
func (p *Provider) WebSearchObservation(model string) (WebSearchObservation, bool) {
	if p == nil {
		return WebSearchObservation{}, false
	}
	return webSearchObservations.get(p.webSearchObservationKey(model))
}

func (s *webSearchObservationStore) get(key webSearchObservationKey) (WebSearchObservation, bool) {
	s.Lock()
	defer s.Unlock()
	record, ok := s.entries[key]
	return record.observation, ok
}

func (s *webSearchObservationStore) record(key webSearchObservationKey, started time.Time, count int, err error) {
	s.Lock()
	defer s.Unlock()
	at := time.Now()
	observation := WebSearchObservation{Working: err == nil, Results: count, Latency: at.Sub(started), At: at}
	if err != nil {
		observation.Detail = err.Error()
	}
	if s.entries == nil {
		s.entries = make(map[webSearchObservationKey]webSearchRecord)
	}
	if _, exists := s.entries[key]; !exists && len(s.entries) >= webSearchObservationLimit {
		// The time is for display. On a coarse clock many results share it.
		var oldest webSearchObservationKey
		var oldestSequence uint64
		for k, v := range s.entries {
			if oldestSequence == 0 || v.sequence < oldestSequence {
				oldest, oldestSequence = k, v.sequence
			}
		}
		delete(s.entries, oldest)
	}
	s.sequence++
	s.entries[key] = webSearchRecord{observation, s.sequence}
}

// SearchWeb sends one fixed, stateless request through the account's native
// search. The model is required for hosted search tools and ignored for an
// account search endpoint. It does not inherit chat context or request extras.
func (p *Provider) SearchWeb(ctx context.Context, model, query string, limit int) (sources []WebSearchSource, err error) {
	started := time.Now()
	searchCtx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	var key webSearchObservationKey
	if p != nil {
		key = p.webSearchObservationKey(model)
	}
	defer func() {
		if ctx.Err() == context.Canceled {
			sources, err = nil, context.Canceled
			return
		}
		if searchCtx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			sources, err = nil, webSearchTimeoutError{}
		}
		if p != nil {
			webSearchObservations.record(key, started, len(sources), err)
		}
	}()
	if err := searchCtx.Err(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errWebSearchUnsupported
	}
	search := webSearchFor(p.SupportsOpenRouter(), p.Protocol())
	if search.kind == WebSearchNone {
		return nil, errWebSearchUnsupported
	}
	if search.kind == WebSearchEndpoint {
		model = ""
	} else if len(model) > 1024 || strings.TrimSpace(model) != model || model == "" ||
		!utf8.ValidString(model) || strings.ContainsFunc(model, unicode.IsControl) {
		return nil, webSearchError("The search model is not valid. Choose a model that can search the web.")
	}
	if len(query) > webSearchQueryLimit || strings.TrimSpace(query) == "" ||
		!utf8.ValidString(query) || strings.ContainsRune(query, 0) {
		return nil, webSearchError("Use a non-empty search query of at most 4 KiB of text.")
	}
	if limit < 1 || limit > 10 {
		return nil, webSearchError("Request 1 to 10 search results.")
	}
	if err := onceAuth(p); err != nil {
		return nil, errWebSearchAuth
	}
	if onceReplayHeader(p.authHeader) {
		return nil, errWebSearchReplay
	}
	if err := p.Validate(); err != nil {
		return nil, errWebSearchConnection
	}
	c, err := p.Client(WithMaxAttempts(1), WithResponseLimit(webSearchBodyLimit))
	if err != nil {
		return nil, errWebSearchConnection
	}
	defer c.CloseIdleConnections()
	hc := *c.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.hc = &hc
	source := c.headerSource
	base := c.base
	if search.protocol != nil {
		// The separate search API uses its own default headers, but respects
		// the account's selected auth method and does not change its base.
		source = p.headerSource(search.protocol, "")
		base, err = resolveAPIBase(p.BaseURL, "")
		if err != nil {
			return nil, errWebSearchConnection
		}
	}
	c.headerSource = func(ctx context.Context) (http.Header, error) {
		if err := onceAuth(p); err != nil {
			return nil, errWebSearchAuth
		}
		headers, err := source(ctx)
		if err != nil {
			return nil, errWebSearchAuth
		}
		// These headers can make an inference POST replayable by the transport.
		for key := range headers {
			if onceReplayHeader(key) {
				return nil, errWebSearchReplay
			}
		}
		return headers, nil
	}
	var endpoint *url.URL
	if search.path != "" {
		endpoint = decisionURL(base, search.path)
	} else {
		endpoint = c.chatURL(&ChatRequest{Model: model, Stream: false})
	}
	wire := search.codec.EncodeWebSearch(model, query, limit)
	if err := p.applyOpenRouter(model, wire); err != nil {
		return nil, err
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, webSearchError("Could not prepare the search request. Check the account in Settings.")
	}
	requestCtx, cancelRequest := c.withTimeout(searchCtx)
	defer cancelRequest()
	defer func() {
		if requestCtx.Err() != nil {
			sources, err = nil, requestCtx.Err()
		}
	}()
	resp, err := c.modelPost(requestCtx, endpoint, body)
	if err != nil {
		if errors.Is(err, errWebSearchAuth) {
			return nil, errWebSearchAuth
		}
		if errors.Is(err, errWebSearchReplay) {
			return nil, errWebSearchReplay
		}
		return nil, errWebSearchConnection
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		// Error bodies can echo the query or account secrets. Do not read them.
		return nil, webSearchStatusError(resp.StatusCode, search.kind == WebSearchTool)
	}
	reply, err := readBounded(resp.Body, c.dial.MaxResponseBytes)
	if err != nil {
		return nil, errWebSearchRead
	}
	sources, err = search.codec.DecodeWebSearch(reply, limit)
	if search.kind == WebSearchEndpoint && errors.Is(err, errWebSearchNoSources) {
		err = webSearchError("The account did not return usable search sources. Try a different account.")
	}
	return sources, err
}

func webSearchStatusError(status int, needsModel bool) error {
	switch status {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		if needsModel {
			return webSearchError(fmt.Sprintf("The account rejected the search request (HTTP %d). Choose a model that can search the web.", status))
		}
		return webSearchError(fmt.Sprintf("The account rejected the search request (HTTP %d). Check the account in Settings.", status))
	case http.StatusUnauthorized, http.StatusForbidden:
		return webSearchError(fmt.Sprintf("The account refused the key (HTTP %d). Check the account in Settings.", status))
	case http.StatusTooManyRequests:
		return webSearchError("Rate limit or quota reached (HTTP 429).")
	default:
		return webSearchError(fmt.Sprintf("The search failed (HTTP %d). Try again later.", status))
	}
}

// checkedWebSearchSources applies the same source safety and size limits to
// every wire format. An actual empty search is distinct from an unsafe reply.
func checkedWebSearchSources(sources []WebSearchSource, limit int) ([]WebSearchSource, error) {
	if len(sources) == 0 || limit <= 0 {
		return nil, nil
	}
	var results []WebSearchSource
	seen := make(map[string]bool)
	for _, source := range sources {
		if len(source.URL) > 8<<10 || !utf8.ValidString(source.URL) || strings.ContainsFunc(source.URL, unicode.IsControl) {
			continue
		}
		destination, err := url.Parse(source.URL)
		if err != nil || destination.User != nil || destination.Hostname() == "" ||
			(destination.Scheme != "http" && destination.Scheme != "https") {
			continue
		}
		destination.Fragment, destination.RawFragment = "", ""
		destination.Host = strings.ToLower(destination.Host)
		key := destination.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		source.Title = strings.Join(strings.Fields(source.Title), " ")
		if source.Title == "" || len(source.Title) > 512 || strings.ContainsFunc(source.Title, unicode.IsControl) {
			source.Title = clipSearchText(destination.Hostname(), 512)
		}
		source.Snippet = clipSearchText(strings.Join(strings.Fields(source.Snippet), " "), 600)
		results = append(results, source)
		if len(results) == limit {
			break
		}
	}
	if len(results) == 0 {
		return nil, errWebSearchNoSources
	}
	return results, nil
}

func clipSearchText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
