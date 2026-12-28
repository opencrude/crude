package provider

import (
	"bytes"
	"crude/types/reasoning"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// anthropicAPIVersion is the Messages API version every request sends. Since
// 2026-10-21 the API rejects the sampling parameters (temperature, top_p,
// top_k), documents in assistant messages and citations in user messages.
const anthropicAPIVersion = "2026-10-21"

// AnthropicStandard implements the native Anthropic Messages API.
type AnthropicStandard struct{}

func (s *AnthropicStandard) Info() ProtocolInfo {
	return ProtocolInfo{
		ID:             "anthropic",
		Name:           "Anthropic Messages",
		Description:    "Native Claude Messages with signed thinking blocks.",
		Root:           "/v1",
		ChatPath:       "messages",
		ModelsPath:     "models",
		WebSearch:      WebSearchTool,
		Streaming:      FramingSSE,
		ToolChoiceNone: true,
		// "fast" is fast mode (the speed parameter), not a service tier.
		Options: ProtocolOptions{NativeCompaction: "messages", ServiceTiers: []string{"auto", "standard_only", "fast"}},
	}
}

func (s *AnthropicStandard) EncodeWebSearch(model, query string, _ int) map[string]any {
	// Forced tool choice fails on several models that support server search.
	// Use automatic choice and require evidence from a search result block.
	return map[string]any{
		"model": model, "max_tokens": 1024,
		"messages": []map[string]string{{"role": "user", "content": query}},
		"tools":    []map[string]any{{"type": "web_search_20250305", "name": "web_search", "max_uses": 1}},
	}
}

func (s *AnthropicStandard) DecodeWebSearch(body []byte, limit int) ([]WebSearchSource, error) {
	var response struct {
		Content []struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, errWebSearchRead
	}
	var sources []WebSearchSource
	observed, hadEntries := false, false
	for _, block := range response.Content {
		if block.Type != "web_search_tool_result" || len(block.Content) == 0 {
			continue
		}
		if block.Content[0] == '{' {
			var failure struct {
				Type string `json:"type"`
				Code string `json:"error_code"`
			}
			if err := json.Unmarshal(block.Content, &failure); err != nil || failure.Type != "web_search_tool_result_error" {
				return nil, errWebSearchRead
			}
			return nil, anthropicWebSearchError(failure.Code)
		}
		var rows []struct {
			Type  string `json:"type"`
			URL   string `json:"url"`
			Title string `json:"title"`
		}
		if err := json.Unmarshal(block.Content, &rows); err != nil || rows == nil {
			return nil, errWebSearchRead
		}
		observed, hadEntries = true, hadEntries || len(rows) != 0
		for _, row := range rows {
			if row.Type == "web_search_result" {
				sources = append(sources, WebSearchSource{URL: row.URL, Title: row.Title})
			}
		}
	}
	if !observed || (hadEntries && len(sources) == 0) {
		return nil, errWebSearchNoSources
	}
	return checkedWebSearchSources(sources, limit)
}

func anthropicWebSearchError(code string) error {
	// Translate documented codes. Unknown codes can contain arbitrary text.
	switch code {
	case "too_many_requests":
		return webSearchError("The search reached its rate limit. Try again later.")
	case "invalid_tool_input":
		return webSearchError("The account rejected the search query. Change the query.")
	case "max_uses_exceeded":
		return webSearchError("The account reached its search limit. Try a simpler query.")
	case "query_too_long":
		return webSearchError("The search query is too long. Use a shorter query.")
	case "request_too_large":
		return webSearchError("The search request is too large. Use a shorter query.")
	default:
		return webSearchError("Web search is not available. Try again later.")
	}
}

// Headers implements ProtocolHeaders: every request carries the API version.
func (s *AnthropicStandard) Headers() http.Header {
	headers := http.Header{}
	headers.Set("anthropic-version", anthropicAPIVersion)
	return headers
}

// AuthHeaders implements ProtocolAuth: Anthropic authenticates via x-api-key.
func (s *AnthropicStandard) AuthHeaders(apiKey string) http.Header {
	if apiKey == "" {
		return nil
	}
	headers := http.Header{}
	headers.Set("x-api-key", apiKey)
	return headers
}

func (s *AnthropicStandard) EncodeRequest(req *ChatRequest) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("request is nil")
	}
	system, messages, err := encodeAnthropicMessages(req.Messages)
	if err != nil {
		return nil, err
	}

	maxTokens := req.MaxOutputTokens
	if maxTokens == 0 {
		maxTokens = req.MaxCompletionTokens
	}
	if maxTokens == 0 {
		maxTokens = req.MaxTokens
	}
	if maxTokens == 0 {
		maxTokens = 8192
	}

	wire := map[string]any{
		"model":      req.Model,
		"messages":   messages,
		"max_tokens": maxTokens,
		"stream":     req.Stream,
	}
	if len(system) > 0 {
		wire["system"] = system
	}
	if len(req.Tools) > 0 {
		wire["tools"] = encodeAnthropicTools(req.Tools)
	}
	if req.ToolChoice != nil {
		wire["tool_choice"] = encodeAnthropicToolChoice(req.ToolChoice)
	}
	// API version 2026-10-21 has no sampling parameters: a request that sends
	// temperature or top_p fails, so a role's sampling choice is not sent.
	return json.Marshal(wire)
}

type anthropicMessageParam struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

func encodeAnthropicMessages(messages []ChatMessage) (system []any, result []anthropicMessageParam, err error) {
	appendMessage := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if len(result) > 0 && result[len(result)-1].Role == role {
			result[len(result)-1].Content = append(result[len(result)-1].Content, blocks...)
			return
		}
		result = append(result, anthropicMessageParam{Role: role, Content: blocks})
	}

	for _, msg := range messages {
		if item := nativeItem(msg, "anthropic"); item != nil {
			appendMessage("assistant", []any{item.Data})
			continue
		}

		if msg.Role == "system" || msg.Role == "developer" {
			blocks, blockErr := anthropicTextAndImageBlocks(msg, false)
			if blockErr != nil {
				return nil, nil, blockErr
			}
			if len(blocks) > 0 {
				applyCacheControlToLastBlock(blocks, msg.CacheControl)
			}
			for _, block := range blocks {
				if blockMap, ok := block.(map[string]any); ok && blockMap["type"] == "text" {
					system = append(system, block)
				}
			}
			continue
		}

		switch msg.Role {
		case "tool":
			content := any(msg.ContentString())
			if !msg.Content.IsText() {
				contentBlocks, blockErr := anthropicTextAndImageBlocks(msg, true)
				if blockErr != nil {
					return nil, nil, blockErr
				}
				content = contentBlocks
			}
			block := map[string]any{
				"type":        "tool_result",
				"tool_use_id": msg.ToolCallID,
				"content":     content,
			}
			if msg.ToolError {
				block["is_error"] = true
			}
			applyAnthropicCacheControl(block, msg.CacheControl)
			appendMessage("user", []any{block})
		case "assistant":
			blocks := make([]any, 0, len(msg.ProviderItems)+len(msg.ToolCalls)+1)
			hasExactReplay := false
			for _, item := range msg.ProviderItems {
				if item.Standard != "anthropic" || len(item.Data) == 0 {
					continue
				}
				if !json.Valid(item.Data) {
					return nil, nil, fmt.Errorf("invalid preserved Anthropic content block")
				}
				var descriptor struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal(item.Data, &descriptor); err != nil {
					return nil, nil, fmt.Errorf("decode preserved Anthropic content block: %w", err)
				}
				switch descriptor.Type {
				case "text", "refusal", "tool_use":
					hasExactReplay = true
				}
				blocks = append(blocks, json.RawMessage(bytes.Clone(item.Data)))
			}
			if hasExactReplay {
				appendMessage("assistant", blocks)
				continue
			}
			contentBlocks, blockErr := anthropicTextAndImageBlocks(msg, false)
			if blockErr != nil {
				return nil, nil, blockErr
			}
			blocks = append(blocks, contentBlocks...)
			for _, call := range msg.ToolCalls {
				input := any(map[string]any{})
				var decoded map[string]any
				if call.Type == "custom" {
					input = map[string]any{"input": call.Function.Arguments}
				} else if err := json.Unmarshal([]byte(call.Function.Arguments), &decoded); err == nil && decoded != nil {
					input = decoded
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    call.ID,
					"name":  wireFunctionName(call.Function.Name),
					"input": input,
				})
			}
			if len(blocks) > 0 {
				applyCacheControlToLastBlock(blocks, msg.CacheControl)
			}
			appendMessage("assistant", blocks)
		default:
			blocks, blockErr := anthropicTextAndImageBlocks(msg, true)
			if blockErr != nil {
				return nil, nil, blockErr
			}
			if len(blocks) > 0 {
				applyCacheControlToLastBlock(blocks, msg.CacheControl)
			}
			appendMessage("user", blocks)
		}
	}
	cache := retainLastAnthropicCacheControl(system)
	if cache != nil {
		// The API searches only a limited number of blocks before each
		// breakpoint. Keep both the newest user group and its predecessor
		// reachable, even when a tool-free turn or a large batch follows.
		// Never add markers to signed assistant blocks. With system and
		// tools this uses at most the four permitted breakpoints.
		remaining := 2
		for _, r := range slices.Backward(result) {
			blocks := r.Content
			for _, raw := range blocks {
				if block, ok := raw.(map[string]any); ok {
					delete(block, "cache_control")
				}
			}
			if remaining > 0 && r.Role == "user" {
				if block, ok := blocks[len(blocks)-1].(map[string]any); ok {
					block["cache_control"] = cache
					remaining--
				}
			}
		}
	} else {
		var messageBlocks []any
		for i := range result {
			messageBlocks = append(messageBlocks, result[i].Content...)
		}
		retainLastAnthropicCacheControl(messageBlocks)
	}
	return system, result, nil
}

func retainLastAnthropicCacheControl(blocks []any) any {
	var last map[string]any
	var value any
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cache, exists := block["cache_control"]; exists {
			last = block
			value = cache
			delete(block, "cache_control")
		}
	}
	if last != nil {
		last["cache_control"] = value
	}
	return value
}

// anthropicTextAndImageBlocks encodes a message's parts. Media (images and
// documents) is allowed only in user content and tool results.
func anthropicTextAndImageBlocks(msg ChatMessage, allowMedia bool) ([]any, error) {
	parts := msg.Content.Parts()
	blocks := make([]any, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case "text":
			if part.Text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": part.Text})
			}
		case "image_url":
			if !allowMedia {
				continue
			}
			if len(part.Data) > 0 {
				// Inline media attachment: encode directly.
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": part.MimeType,
						"data":       base64.StdEncoding.EncodeToString(part.Data),
					},
				})
				continue
			}
			if part.ImageURL == nil || part.ImageURL.URL == "" {
				return nil, fmt.Errorf("anthropic image content is missing a URL")
			}
			source, err := anthropicImageSource(part.ImageURL.URL)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, map[string]any{"type": "image", "source": source})
		case "document":
			if !allowMedia || len(part.Data) == 0 {
				continue
			}
			blocks = append(blocks, map[string]any{
				"type": "document",
				"source": map[string]any{
					"type":       "base64",
					"media_type": part.MimeType,
					"data":       base64.StdEncoding.EncodeToString(part.Data),
				},
			})
		default:
			return nil, fmt.Errorf("anthropic Messages content part %q is unsupported", part.Type)
		}
	}
	return blocks, nil
}

func anthropicImageSource(value string) (map[string]any, error) {
	if !strings.HasPrefix(value, "data:") {
		parsed, err := url.ParseRequestURI(value)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("anthropic image URL must be an absolute HTTP(S) URL")
		}
		return map[string]any{"type": "url", "url": value}, nil
	}
	metadata, data, ok := strings.Cut(strings.TrimPrefix(value, "data:"), ",")
	if !ok {
		return nil, fmt.Errorf("anthropic image data URL is missing a comma")
	}
	mediaType, encoding, hasEncoding := strings.Cut(metadata, ";")
	if mediaType == "" || !hasEncoding || encoding != "base64" {
		return nil, fmt.Errorf("anthropic image data URL must use base64 encoding")
	}
	switch mediaType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return nil, fmt.Errorf("anthropic image MIME type %q is not supported", mediaType)
	}
	if _, err := base64.StdEncoding.DecodeString(data); err != nil {
		if _, rawErr := base64.RawStdEncoding.DecodeString(data); rawErr != nil {
			return nil, fmt.Errorf("anthropic image data is not valid base64: %w", err)
		}
	}
	return map[string]any{
		"type":       "base64",
		"media_type": mediaType,
		"data":       data,
	}, nil
}

func applyAnthropicCacheControl(block map[string]any, cache *CacheControl) {
	if cache == nil || cache.Type == "" {
		return
	}
	block["cache_control"] = map[string]any{"type": cache.Type}
}

func applyCacheControlToLastBlock(blocks []any, cache *CacheControl) {
	if cache == nil || cache.Type == "" || len(blocks) == 0 {
		return
	}
	if block, ok := blocks[len(blocks)-1].(map[string]any); ok {
		applyAnthropicCacheControl(block, cache)
	}
}

func encodeAnthropicTools(tools []ToolDef) []any {
	result := make([]any, 0, len(tools))
	for index, tool := range tools {
		tool = jsonFunctionTool(tool)
		item := map[string]any{
			"name":         wireFunctionName(tool.Function.Name),
			"description":  tool.Function.Description,
			"input_schema": tool.Function.Parameters,
		}
		if index == len(tools)-1 {
			applyAnthropicCacheControl(item, tool.CacheControl)
		}
		result = append(result, item)
	}
	return result
}

func encodeAnthropicToolChoice(choice any) any {
	if value, ok := choice.(string); ok {
		switch value {
		case "required":
			return map[string]any{"type": "any"}
		case "none":
			return map[string]any{"type": "none"}
		default:
			return map[string]any{"type": value}
		}
	}
	raw, err := json.Marshal(choice)
	if err != nil {
		return choice
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return choice
	}
	if fn, ok := obj["function"].(map[string]any); ok {
		if name, _ := fn["name"].(string); name != "" {
			return map[string]any{"type": "tool", "name": name}
		}
	}
	return choice
}

func (s *AnthropicStandard) DecodeResponse(body []byte) (*ChatResponse, error) {
	var response anthropicResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("unmarshal Anthropic response: %w", err)
	}
	return response.toChatResponse()
}

func (s *AnthropicStandard) NewStreamDecoder() StreamDecoder {
	return &streamErrorDecoder{protocol: s.Info().ID, inner: &anthropicStreamDecoder{blocks: make(map[int]*anthropicStreamBlock)}}
}

// ModelsURL implements ModelLister. Anthropic pages models with an opaque
// after_id cursor; a large page size keeps well-known catalogs to one
// round-trip.
func (s *AnthropicStandard) ModelsURL(base *url.URL, cursor string) *url.URL {
	endpoint := joinPath(base, "models")
	query := endpoint.Query()
	query.Set("limit", "1000")
	if cursor != "" {
		query.Set("after_id", cursor)
	}
	endpoint.RawQuery = query.Encode()
	return endpoint
}

// DecodeModelsPage implements ModelLister for the Anthropic {"data":[...]}
// envelope with has_more/last_id pagination.
func (s *AnthropicStandard) DecodeModelsPage(body []byte) (ModelPage, error) {
	var response struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
		HasMore bool   `json:"has_more"`
		LastID  string `json:"last_id"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return ModelPage{}, fmt.Errorf("unmarshal Anthropic models: %w", err)
	}
	if response.HasMore && response.LastID == "" {
		return ModelPage{}, fmt.Errorf("anthropic models response has_more without last_id")
	}
	models := make([]ModelInfo, 0, len(response.Data))
	for _, model := range response.Data {
		name := model.DisplayName
		if name == "" {
			name = model.ID
		}
		models = append(models, ModelInfo{ID: model.ID, Name: name})
	}
	next := ""
	if response.HasMore {
		next = response.LastID
	}
	return ModelPage{Models: models, Next: next}, nil
}

// RequestExtras implements RequestExtras. Anthropic has no store, ZDR, or
// truncation request switches (retention is organization-level). It sends the
// thinking configuration, the service tier, and fast mode as speed "fast".
func (s *AnthropicStandard) RequestExtras(modelID, thinkingEffort string, settings ProtocolSettings) map[string]any {
	extras := anthropicThinking(modelID, thinkingEffort)
	switch settings.ServiceTier {
	case "":
	case "fast":
		extras = withExtra(extras, "speed", "fast")
	default:
		extras = withExtra(extras, "service_tier", settings.ServiceTier)
	}
	return extras
}

func withExtra(extras map[string]any, key string, value any) map[string]any {
	if extras == nil {
		extras = map[string]any{}
	}
	extras[key] = value
	return extras
}

// summarizedAdaptive asks for visible thinking summaries: newer models omit
// the thinking text unless display is "summarized".
func summarizedAdaptive() map[string]any {
	return map[string]any{"type": "adaptive", "display": "summarized"}
}

func anthropicThinking(modelID, thinkingEffort string) map[string]any {
	adaptive := supportsAnthropicAdaptiveThinking(modelID)
	switch thinkingEffort {
	case "":
		// New default-on families omit visible summaries unless requested.
		// Preserve the older opt-in default on 4.6 models.
		normalized := strings.ReplaceAll(strings.ToLower(modelID), ".", "-")
		if adaptive && !strings.Contains(normalized, "-4-6") {
			return map[string]any{"thinking": summarizedAdaptive()}
		}
		return nil
	case "none":
		switch anthropicThinkingOff(modelID) {
		case "between_tools":
			return map[string]any{"thinking": map[string]any{"type": "between_tools"}}
		case "disabled":
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		case "lowest":
			// Thinking cannot be turned off on this model; the lowest
			// effort is the nearest valid request.
			return map[string]any{"thinking": summarizedAdaptive(), "output_config": map[string]any{"effort": "low"}}
		}
		return nil
	}
	if !adaptive {
		// Older Claude models reject adaptive thinking. Their manual thinking
		// budgets depend on max_tokens, which is not available at this layer,
		// so omission is safer than sending an invalid request.
		return nil
	}
	return map[string]any{"thinking": summarizedAdaptive(), "output_config": map[string]any{"effort": thinkingEffort}}
}

// anthropicThinkingOff is how a request turns thinking off for a model:
// Claude Opus 5.5 and later, and Fable and Mythos, always think ("lowest");
// Claude Sonnet 5.5 and later turn off up-front thinking with "between_tools";
// other thinking models accept "disabled". Models without thinking need
// nothing ("").
func anthropicThinkingOff(modelID string) string {
	family, major, minor := anthropicModelVersion(modelID)
	atLeast55 := major > 5 || major == 5 && minor >= 5
	switch {
	case family == "fable" || family == "mythos" || family == "opus" && atLeast55:
		return "lowest"
	case family == "sonnet" && atLeast55:
		return "between_tools"
	case supportsAnthropicThinking(modelID):
		return "disabled"
	}
	return ""
}

// HidesTextBesideTools reports a model whose text between tool calls does not
// reach the user. Claude Opus and Sonnet 5.5, Fable 5, Mythos 5.1 and later
// return such text as a thinking block that holds only a short summary of it.
// No wire tells that block from reasoning, and some gateways drop it.
// See https://platform.claude.com/docs/en/build-with-claude/thinking/progress-updates/reference.
func HidesTextBesideTools(modelID string) bool {
	family, major, minor := anthropicModelVersion(modelID)
	switch family {
	case "opus", "sonnet":
		return major > 5 || major == 5 && minor >= 5 || strings.Contains(strings.ToLower(modelID), family+"-latest")
	case "fable":
		return true
	case "mythos":
		return major > 5 || major == 5 && minor >= 1
	}
	return false
}

// anthropicModelVersion reads the family and version from a Claude model ID
// such as claude-opus-5-5 or claude-haiku-4-5-20251001.
func anthropicModelVersion(modelID string) (family string, major, minor int) {
	modelID = strings.ReplaceAll(strings.ToLower(modelID), ".", "-")
	for _, candidate := range []string{"opus", "sonnet", "haiku", "fable", "mythos"} {
		_, version, found := strings.Cut(modelID, "claude-"+candidate+"-")
		if !found {
			continue
		}
		if candidate == "mythos" && strings.HasPrefix(version, "preview") {
			return candidate, 5, 0
		}
		_, _ = fmt.Sscanf(version, "%d-%d", &major, &minor)
		// A date suffix (claude-haiku-4-20250101) is not a minor version.
		if minor > 99 {
			minor = 0
		}
		return candidate, major, minor
	}
	return "", 0, 0
}

// supportsAnthropicAdaptiveThinking reports Claude 4.6 and later, which take
// adaptive thinking with the effort parameter.
func supportsAnthropicAdaptiveThinking(modelID string) bool {
	family, major, minor := anthropicModelVersion(modelID)
	return family != "" && (major >= 5 || major == 4 && minor >= 6)
}

func supportsAnthropicThinking(modelID string) bool {
	modelID = strings.ToLower(modelID)
	return supportsAnthropicAdaptiveThinking(modelID) || strings.Contains(modelID, "-3-7") ||
		strings.Contains(modelID, "3.7") ||
		strings.Contains(modelID, "-4-") ||
		strings.Contains(modelID, "4.")
}

// ContextWindow implements ProtocolMetadata.
func (s *AnthropicStandard) ContextWindow(modelID string) int {
	return LookupContextWindow(modelID)
}

type anthropicResponse struct {
	ID         string            `json:"id"`
	Type       string            `json:"type"`
	Role       string            `json:"role"`
	Model      string            `json:"model"`
	Content    []json.RawMessage `json:"content"`
	StopReason string            `json:"stop_reason"`
	Usage      anthropicUsage    `json:"usage"`
	Error      *wireError        `json:"error"`
}

type anthropicUsage struct {
	Iterations []struct {
		Type string
		anthropicUsage
	} `json:"iterations"`
	InputTokens              *int `json:"input_tokens"`
	OutputTokens             *int `json:"output_tokens"`
	CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
	// ServiceTier and Speed report how the request was served; fast mode
	// bills above the standard rate.
	ServiceTier string `json:"service_tier"`
	Speed       string `json:"speed"`
}

// servedTier is the processing tier for pricing: fast mode, or the service
// tier the API reports.
func (u anthropicUsage) servedTier() string {
	if u.Speed == "fast" {
		return "fast"
	}
	return u.ServiceTier
}

// A delta reports cumulative usage. Replace only fields present in that frame;
// an explicit zero replaces an earlier count, but an omitted or null field does not.
func (u *anthropicUsage) merge(delta anthropicUsage) {
	if delta.InputTokens != nil {
		u.InputTokens = delta.InputTokens
	}
	if delta.OutputTokens != nil {
		u.OutputTokens = delta.OutputTokens
	}
	if delta.CacheReadInputTokens != nil {
		u.CacheReadInputTokens = delta.CacheReadInputTokens
	}
	if delta.CacheCreationInputTokens != nil {
		u.CacheCreationInputTokens = delta.CacheCreationInputTokens
	}
	if delta.ServiceTier != "" {
		u.ServiceTier = delta.ServiceTier
	}
	if delta.Speed != "" {
		u.Speed = delta.Speed
	}
}

// split counts the message and compaction iterations separately. Outer totals
// never count as another iteration.
func (u anthropicUsage) split() (turn TokenUsage, checkpoint *TokenUsage) {
	if len(u.Iterations) == 0 {
		return u.tokenUsage(), nil
	}
	for _, it := range u.Iterations {
		v := it.tokenUsage()
		v.ServiceTier = u.servedTier()
		switch it.Type {
		case "message":
			turn = turn.Add(v)
		case "compaction":
			if checkpoint == nil {
				checkpoint = new(TokenUsage)
			}
			*checkpoint = checkpoint.Add(v)
		default:
			return u.tokenUsage(), nil
		}
	}
	return turn, checkpoint
}
func (u anthropicUsage) tokenUsage() TokenUsage {
	count := func(n *int) int {
		if n == nil {
			return 0
		}
		return *n
	}
	read, written := count(u.CacheReadInputTokens), count(u.CacheCreationInputTokens)
	return TokenUsage{
		PromptTokens: count(u.InputTokens) + read + written, CompletionTokens: count(u.OutputTokens),
		PromptTokensCached: read, PromptTokensWritten: written,
		CacheReadKnown: u.CacheReadInputTokens != nil, CacheWriteKnown: u.CacheCreationInputTokens != nil,
		ServiceTier: u.servedTier(),
	}
}

type anthropicContentBlock struct {
	Type      string            `json:"type"`
	Text      string            `json:"text"`
	Thinking  string            `json:"thinking"`
	Signature string            `json:"signature"`
	Data      string            `json:"data"`
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Input     json.RawMessage   `json:"input"`
	Citations []json.RawMessage `json:"citations"`
}

func (r *anthropicResponse) toChatResponse() (*ChatResponse, error) {
	if r.Type == "error" || r.Error != nil {
		if r.Error == nil {
			return nil, &APIError{Type: "anthropic_error", Message: "Anthropic request failed"}
		}
		return nil, r.Error.decoded()
	}
	if r.Type != "message" {
		return nil, fmt.Errorf("anthropic response has invalid type %q", r.Type)
	}

	msg := ChatMessage{Role: "assistant", Content: TextContent("")}
	var content strings.Builder
	var trace string
	for index, raw := range r.Content {
		var block anthropicContentBlock
		if err := json.Unmarshal(raw, &block); err != nil {
			return nil, fmt.Errorf("decode Anthropic content block %d: %w", index, err)
		}
		msg.ProviderItems = append(msg.ProviderItems, Item{
			Standard: "anthropic", Type: block.Type, Data: bytes.Clone(raw),
		})
		switch block.Type {
		case "text", "refusal":
			content.WriteString(block.Text)
		case "thinking":
			trace = msg.ReasoningDisplay.Append(trace, reasoning.Delta{Text: block.Thinking, Kind: reasoning.Summary, BlockID: fmt.Sprint(index)})
		case "redacted_thinking":
		case "tool_use":
			args := string(block.Input)
			if args == "" {
				args = "{}"
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{
				Index: index,
				ID:    block.ID,
				Type:  "function",
				Function: FunctionCall{
					Name:      canonicalToolName(block.Name),
					Arguments: args,
				},
			})
		}
	}
	msg.Content = TextContent(content.String())
	msg.ReasoningContent = trace
	msg.Reasoning = trace

	usage, checkpointUsage := r.Usage.split()
	resp := &ChatResponse{
		ID:              r.ID,
		Model:           r.Model,
		CheckpointUsage: checkpointUsage, ServiceTier: usage.ServiceTier,
		Choices: []ChatChoice{{Message: msg, FinishReason: r.StopReason}},
		Usage: &ChatUsage{
			PromptTokens:     usage.PromptTokens,
			CompletionTokens: usage.CompletionTokens,
			TotalTokens:      usage.PromptTokens + usage.CompletionTokens,
		},
	}
	resp.Usage.PromptTokensDetails = &PromptTokenDetails{
		CachedTokens:     usage.PromptTokensCached,
		CacheWriteTokens: usage.PromptTokensWritten,
		CacheReadKnown:   usage.CacheReadKnown, CacheWriteKnown: usage.CacheWriteKnown,
	}
	return resp, nil
}

type anthropicStreamBlock struct {
	Type      string
	Text      strings.Builder
	Thinking  strings.Builder
	Signature string
	ToolID    string
	ToolName  string
	ToolInput strings.Builder
	Citations []json.RawMessage
	Raw       json.RawMessage
}

type anthropicStreamDecoder struct {
	blocks map[int]*anthropicStreamBlock
	usage  anthropicUsage
}

func (d *anthropicStreamDecoder) Decode(event StreamEvent) (StreamUpdate, error) {
	data := bytes.TrimSpace(event.Data)
	if len(data) == 0 {
		return StreamUpdate{}, nil
	}

	var envelope struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message *struct {
			Usage anthropicUsage `json:"usage"`
		} `json:"message"`
		ContentBlock json.RawMessage `json:"content_block"`
		Delta        struct {
			Type        string          `json:"type"`
			Text        string          `json:"text"`
			Content     string          `json:"content"`
			PartialJSON string          `json:"partial_json"`
			Thinking    string          `json:"thinking"`
			Signature   string          `json:"signature"`
			StopReason  string          `json:"stop_reason"`
			Citation    json.RawMessage `json:"citation"`
		} `json:"delta"`
		Usage anthropicUsage `json:"usage"`
		Error *wireError     `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return StreamUpdate{}, fmt.Errorf("decode Anthropic stream event: %w", err)
	}
	typ := envelope.Type
	if typ == "" {
		typ = event.Event
	}

	switch typ {
	case "message_start":
		if envelope.Message != nil {
			d.usage = envelope.Message.Usage
			usage := d.usage.tokenUsage()
			return StreamUpdate{Usage: &usage}, nil
		}
		return StreamUpdate{}, nil
	case "content_block_start":
		return d.startBlock(envelope.Index, envelope.ContentBlock)
	case "content_block_delta":
		if envelope.Delta.Type == "compaction_delta" {
			if b := d.blocks[envelope.Index]; b != nil && b.Type == "compaction" {
				b.Text.WriteString(envelope.Delta.Content)
			}
			return StreamUpdate{}, nil
		}
		return d.deltaBlock(envelope.Index, envelope.Delta.Type, envelope.Delta.Text,
			envelope.Delta.PartialJSON, envelope.Delta.Thinking, envelope.Delta.Signature,
			envelope.Delta.Citation)
	case "content_block_stop":
		return d.stopBlock(envelope.Index)
	case "message_delta":
		d.usage.merge(envelope.Usage)
		d.usage.Iterations = envelope.Usage.Iterations
		usage, checkpointUsage := d.usage.split()
		return StreamUpdate{CheckpointUsage: checkpointUsage,
			FinishReason: envelope.Delta.StopReason,
			Usage:        &usage,
		}, nil
	case "message_stop":
		return StreamUpdate{Done: true}, nil
	case "ping":
		return StreamUpdate{}, nil
	case "error":
		if envelope.Error == nil {
			return StreamUpdate{}, &APIError{Type: "anthropic_stream_error", Message: "Anthropic stream failed"}
		}
		return StreamUpdate{}, envelope.Error.decoded()
	default:
		// Ignore unknown event types so newer optional events remain compatible.
		return StreamUpdate{}, nil
	}
}

func (d *anthropicStreamDecoder) startBlock(index int, raw json.RawMessage) (StreamUpdate, error) {
	var block anthropicContentBlock
	if err := json.Unmarshal(raw, &block); err != nil {
		return StreamUpdate{}, fmt.Errorf("decode Anthropic content block start: %w", err)
	}
	state := &anthropicStreamBlock{
		Type: block.Type, Signature: block.Signature,
		ToolID: block.ID, ToolName: block.Name, Raw: bytes.Clone(raw),
	}
	for _, citation := range block.Citations {
		state.Citations = append(state.Citations, bytes.Clone(citation))
	}
	if block.Text != "" {
		state.Text.WriteString(block.Text)
	}
	if block.Thinking != "" {
		state.Thinking.WriteString(block.Thinking)
	}
	if len(block.Input) > 0 && string(block.Input) != "{}" {
		state.ToolInput.Write(block.Input)
	}
	d.blocks[index] = state

	switch block.Type {
	case "text", "refusal":
		return StreamUpdate{ContentDelta: block.Text}, nil
	case "thinking":
		return StreamUpdate{Reasoning: []reasoning.Delta{{Text: block.Thinking, Kind: reasoning.Summary, BlockID: fmt.Sprint(index)}}}, nil
	case "tool_use":
		args := state.ToolInput.String()
		return StreamUpdate{ToolCalls: []ToolCallDelta{{
			Index:            index,
			ID:               block.ID,
			Type:             "function",
			Name:             canonicalToolName(block.Name),
			Arguments:        args,
			ReplaceArguments: args != "",
		}}}, nil
	default:
		return StreamUpdate{}, nil
	}
}

func (d *anthropicStreamDecoder) deltaBlock(
	index int,
	typ, text, partialJSON, thinking, signature string,
	citation json.RawMessage,
) (StreamUpdate, error) {
	state := d.blocks[index]
	switch typ {
	case "text_delta":
		if state != nil {
			state.Text.WriteString(text)
		}
		return StreamUpdate{ContentDelta: text}, nil
	case "input_json_delta":
		if state != nil {
			state.ToolInput.WriteString(partialJSON)
		}
		return StreamUpdate{ToolCalls: []ToolCallDelta{{
			Index:     index,
			Arguments: partialJSON,
		}}}, nil
	case "thinking_delta":
		if state != nil {
			state.Thinking.WriteString(thinking)
		}
		return StreamUpdate{Reasoning: []reasoning.Delta{{Text: thinking, Kind: reasoning.Summary, BlockID: fmt.Sprint(index)}}}, nil
	case "signature_delta":
		if state != nil {
			state.Signature += signature
		}
		return StreamUpdate{}, nil
	case "citations_delta":
		if state != nil && len(citation) > 0 {
			state.Citations = append(state.Citations, bytes.Clone(citation))
		}
		return StreamUpdate{}, nil
	default:
		return StreamUpdate{}, nil
	}
}

func (d *anthropicStreamDecoder) stopBlock(index int) (StreamUpdate, error) {
	state := d.blocks[index]
	delete(d.blocks, index)
	if state == nil {
		return StreamUpdate{}, nil
	}
	switch state.Type {
	case "compaction":
		raw := state.Raw
		if state.Text.Len() > 0 {
			var b map[string]json.RawMessage
			if err := json.Unmarshal(raw, &b); err != nil {
				return StreamUpdate{}, err
			}
			b["content"], _ = json.Marshal(state.Text.String())
			raw, _ = json.Marshal(b)
		}
		return anthropicProviderItemUpdate(state.Type, raw), nil
	case "text", "refusal":
		block := map[string]any{
			"type": state.Type,
			"text": state.Text.String(),
		}
		if len(state.Citations) > 0 {
			block["citations"] = state.Citations
		}
		raw, err := json.Marshal(block)
		if err != nil {
			return StreamUpdate{}, fmt.Errorf("encode Anthropic text block: %w", err)
		}
		update := anthropicProviderItemUpdate(state.Type, raw)
		update.ContentDone = true
		return update, nil
	case "thinking":
		raw, err := json.Marshal(map[string]any{
			"type":      "thinking",
			"thinking":  state.Thinking.String(),
			"signature": state.Signature,
		})
		if err != nil {
			return StreamUpdate{}, fmt.Errorf("encode Anthropic thinking block: %w", err)
		}
		return anthropicProviderItemUpdate(state.Type, raw), nil
	case "redacted_thinking":
		return anthropicProviderItemUpdate(state.Type, bytes.Clone(state.Raw)), nil
	case "tool_use":
		arguments := state.ToolInput.String()
		if arguments == "" {
			arguments = "{}"
		}
		input := json.RawMessage(arguments)
		if !json.Valid(input) {
			input = json.RawMessage("{}")
		}
		raw, err := json.Marshal(map[string]any{
			"type":  "tool_use",
			"id":    state.ToolID,
			"name":  state.ToolName,
			"input": input,
		})
		if err != nil {
			return StreamUpdate{}, fmt.Errorf("encode Anthropic tool-use block: %w", err)
		}
		update := anthropicProviderItemUpdate(state.Type, raw)
		update.ToolCalls = []ToolCallDelta{{
			Index:            index,
			ID:               state.ToolID,
			Type:             "function",
			Name:             canonicalToolName(state.ToolName),
			Arguments:        arguments,
			ReplaceArguments: true,
		}}
		return update, nil
	default:
		if len(state.Raw) == 0 {
			return StreamUpdate{}, nil
		}
		return anthropicProviderItemUpdate(state.Type, bytes.Clone(state.Raw)), nil
	}
}

func anthropicProviderItemUpdate(typ string, raw json.RawMessage) StreamUpdate {
	return StreamUpdate{ProviderItems: []Item{{
		Standard: "anthropic", Type: typ, Data: raw,
	}}}
}
