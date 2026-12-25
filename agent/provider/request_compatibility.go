package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"crude/agent/prompt"
	"crude/internal/logger"
)

// A model's input capabilities do not imply that a gateway implements all
// optional features of its protocol. Remember only the rejected wire feature,
// never a change to the user's model settings or the canonical conversation.
const (
	noVideo  LearnedLimit = "no_native_video"
	noAudio  LearnedLimit = "no_native_audio"
	noImage  LearnedLimit = "no_native_image"
	noPDF    LearnedLimit = "no_native_pdf"
	noMedia  LearnedLimit = "text_only_input"
	noCustom LearnedLimit = "no_custom_tool"
)

type mediaSource struct {
	messages  []ChatMessage
	preview   func(context.Context, string, []byte) (string, []ContentPart, error)
	projected func(string)
	canRead   func(ContentPart) bool
	codex     *CodexVideo
}

// Keep request-local evidence across successive rejections. Always start
// from the same input, never a preview of a preview. This also keeps an
// expired or concurrently refreshed listing from undoing an earlier repair.
type requestProjection struct {
	messages           []ChatMessage
	tools              []ToolDef
	limits             []LearnedLimit
	excluded           modelCap
	noCustom, noReader bool
	pictures           pictureLimits
	refused            []string // picture IDs
}

// WithMediaSource binds a single turn's immutable history and local preview
// policy. Report the actual projected prefix for replay and stored responses.
func WithMediaSource(messages []ChatMessage, preview func(context.Context, string, []byte) (string, []ContentPart, error), projected func(string)) ClientOption {
	return func(c *Client) { c.media.messages, c.media.preview, c.media.projected = messages, preview, projected }
}

// WithLocalVideoReads binds an interactive agent's decoder. A preview callback
// alone (for example during compaction) cannot execute a follow-up read.
func WithLocalVideoReads(canRead func(ContentPart) bool) ClientOption {
	return func(c *Client) { c.media.canRead = canRead }
}

func (c *Client) overridesInputOrTools() bool {
	for _, field := range []string{"tools", "tool_choice", "input", "messages", "contents", "model", "previous_response_id"} {
		if _, overridden := c.requestExtras[field]; overridden {
			return true
		}
	}
	return false
}

func (c *Client) featureKey(model string) learnedLimitKey {
	if c.connection == nil {
		return learnedLimitKey{}
	}
	return learnedLimitKey{scope: c.connection.requestScope("features-v1", model), account: c.connection.AccountID, model: model}
}

func (c *Client) modelLimitKey(learner ModelLimitLearner, model string) learnedLimitKey {
	// A gateway may have distinct routing rules for two spellings.
	if c.connection != nil && c.connection.openRouter == nil {
		model = learner.LimitModel(model)
	}
	return c.featureKey(model)
}

func (s *ChatStream) adaptRejected(err error, slot *modelSlot) bool {
	if s.yielded {
		return false
	}
	req, body, ok := s.client.adaptRejected(s.ctx, s.request, s.body, err, s.reencodes, slot)
	if ok {
		s.request, s.body = req, body
		s.attempt--
		s.reencodes++
	}
	return ok
}

func (c *Client) adaptRejected(ctx context.Context, req *ChatRequest, body []byte, cause error, count int, slot *modelSlot) (*ChatRequest, []byte, bool) {
	if c.boundary || count >= maxLearnedReencodes || ctx.Err() != nil || RejectedAccount(cause) != nil || AdvisedRetryDelay(cause) > 0 {
		return nil, nil, false
	}
	var kind LearnedLimit
	learner, learns := c.proto.(ModelLimitLearner)
	if learns {
		if status, ok := errors.AsType[*StatusError](cause); ok {
			kind = learner.RejectedLimit(body, status)
		}
	}
	protocolLimit := kind != ""
	index := -1
	if !protocolLimit {
		if c.overridesInputOrTools() {
			return nil, nil, false
		}
		kind, index = rejectedFeature(c.proto.Info().ID, req, cause)
	}
	var key learnedLimitKey
	next, learned := *req, 1
	var replacement []byte
	switch {
	case protocolLimit:
		key = c.modelLimitKey(learner, req.Model)
		next.projection.limits = append(slices.Clone(req.projection.limits), kind)
	case index >= 0:
		// An indexed rejection describes this particular schema, not every
		// future tool with this name. Never relax its validation instead.
		next.Tools = slices.Delete(slices.Clone(req.Tools), index, index+1)
		if next.videoDelivery.LocalReads && req.Tools[index].Function.Name == localVideoName {
			next.videoDelivery.LocalReads = false
			next.videoDelivery.Codex = nil
			next.videoDelivery.PreviewOnly = true
			next.projection.noReader = true
		} else if index < len(next.projection.tools) {
			// Projected tools preserve the source order; the optional
			// recording reader is always appended last.
			next.projection.tools = slices.Delete(slices.Clone(next.projection.tools), index, index+1)
		}
	case kind != "":
		key = c.featureKey(req.Model)
		next = *c.projectFeatures(ctx, req, kind)
	default:
		if next, replacement, kind, learned = c.adaptPictures(ctx, req, body, cause); replacement == nil {
			return nil, nil, false
		}
		key = c.featureKey(req.Model)
	}
	if ctx.Err() != nil {
		return nil, nil, false
	}
	if replacement == nil {
		var err error
		if replacement, err = c.encodeChatRequest(&next); err != nil || bytes.Equal(body, replacement) {
			return nil, nil, false
		}
	}
	if key.scope != "" {
		key.kind = kind
		if _, err := activeLearnedLimits().record(key, learned, StatedLimitLifetime, slot); err != nil {
			logIf(func(l *logger.Logger) { l.Warn("PROVIDER", "feature_limit_not_saved", "error", err.Error()) })
		}
	}
	if c.onRetry != nil {
		c.onRetry(1, 0, cause)
	}
	return &next, replacement, true
}

var (
	rejectedToolParam    = regexp.MustCompile(`^tools\[(\d+)\](?:\.function)?\.(?:parameters|parametersJsonSchema|input_schema)(?:[.\[]|$)`)
	rejectedFunctionName = regexp.MustCompile(`(?i)invalid schema for function ['"]([^'"]+)['"]`)
	unsupportedFeature   = regexp.MustCompile(`(?i)^(?:(?:unsupported|unknown|unrecognized|invalid) (?:tool type|content (?:part )?type|input type)|invalid value)\s*:\s*['"]?([a-z_]+)['"]?(?:[., ]|$)`)
	textOnlyInput        = regexp.MustCompile(`(?i)^(?:(?:this|the selected) model (?:only supports|supports only) (?:plain )?text(?: inputs?)?|only (?:plain )?text (?:messages|inputs?) (?:are|is) (?:allowed|supported)(?: here| by this model)?)[.!]?$`)
	unsupportedInput     = regexp.MustCompile(`(?i)^(?:(?:invalid_request_error|invalid_value|bad request|400):\s*)*(?:(audio|image|video|pdf) inputs? (?:is|are) not supported (?:by|for) (?:this|the selected) model|(?:this|the selected) model (?:does not|doesn't) support (audio|image|video|pdf)(?: inputs?|s)?|unsupported input modality:\s*['"]?(audio|image|video|pdf)['"]?)[.!]?$`)
)

// A model-wide input refusal is distinct from an invalid file, an output
// format, a quota or a list of supported modalities in a validation error.
func refusedInput(message, param, codes string) string {
	if param != "" && param != "input" && param != "messages" && param != "contents" && !mediaParam(param) {
		return ""
	}
	var kind string
	for code := range strings.FieldsSeq(strings.ToLower(codes)) {
		switch code {
		case "unsupported_audio_input", "unsupported_image_input", "unsupported_video_input", "unsupported_pdf_input":
			input := strings.TrimSuffix(strings.TrimPrefix(code, "unsupported_"), "_input")
			if kind != "" && kind != input {
				return ""
			}
			kind = input
		case "400", "422", "invalid_request_error", "invalid_request", "invalid_argument", "invalid_value", "unsupported_value", "unsupported_input_modality", "unsupported_modality", "unsupported_content_type":
		default:
			return ""
		}
	}
	message = strings.TrimSpace(message)
	if kind == "" && !mediaParam(param) && textOnlyInput.MatchString(message) {
		return "media"
	}
	if match := unsupportedInput.FindStringSubmatch(message); match != nil {
		input := strings.ToLower(firstNonEmptyString(match[1], match[2], match[3]))
		if kind != "" && input != kind {
			return ""
		}
		kind = input
	}
	return kind
}

// Only positive validation evidence permits a different encoding. A generic
// 400, invalid bytes, an unrelated parameter or a list of supported types does
// not identify the feature that actually failed.
func rejectedFeature(protocol string, req *ChatRequest, cause error) (LearnedLimit, int) {
	var message, param, codes string
	if status, ok := errors.AsType[*StatusError](cause); ok {
		if status.StatusCode != 400 && status.StatusCode != 422 {
			return "", -1
		}
		message, param, codes = firstNonEmptyString(status.providerMessage, status.Message), status.Param, status.Code
	} else if api, ok := errors.AsType[*APIError](cause); ok {
		message, param, codes = api.Message, api.Param, api.codes()
	} else {
		return "", -1
	}
	// A gateway may identify the whole input, not an indexed content part.
	// Only adapt if the rejected kind was actually present in this attempt.
	if input := refusedInput(message, param, codes); input != "" {
		for _, feature := range nativeInputs {
			if (input == "media" || input == feature.kind) && hasInputPart(req.Messages, feature.part) {
				if input == "media" {
					return noMedia, -1
				}
				return feature.limit, -1
			}
		}
		return "", -1
	}
	for code := range strings.FieldsSeq(strings.ToLower(codes)) {
		switch code {
		case "400", "422", "invalid_request_error", "invalid_request", "invalid_argument", "invalid_value", "invalid_function_parameters", "unsupported_value", "unsupported_tool_type", "unsupported_content_type":
		default:
			return "", -1
		}
	}
	message = strings.TrimSpace(message)
	if match := unsupportedFeature.FindStringSubmatch(message); match != nil {
		switch strings.ToLower(match[1]) {
		case "video_read":
			if protocol == "openai-responses" && (param == "" || strings.HasPrefix(param, "tools[")) && hasVideo(req.Messages) {
				return noVideo, -1
			}
		case "input_video_reference", "video_url", "video":
			if (param == "" || mediaParam(param)) && hasVideo(req.Messages) {
				return noVideo, -1
			}
		case "audio", "input_audio", "audio_url":
			if (param == "" || mediaParam(param)) && hasInputPart(req.Messages, ModalityAudio) {
				return noAudio, -1
			}
		case "image", "input_image", "image_url":
			if (param == "" || mediaParam(param)) && hasInputPart(req.Messages, "image_url") {
				return noImage, -1
			}
		case "file", "input_file", "document":
			// "file" can also be a tool or a parameter value. Require the
			// actual part name on this wire and an input-type diagnostic.
			field := strings.ToLower(match[1])
			filePart := protocol == "openai" && field == "file" ||
				(protocol == "openai-responses" || protocol == "codex") && field == "input_file" ||
				(protocol == "anthropic" || protocol == "gemini-interactions") && field == "document"
			prefix := strings.ToLower(match[0])
			if filePart && (strings.Contains(prefix, "content ") || strings.Contains(prefix, "input type")) &&
				(param == "" || param == "input" || param == "messages" || param == "contents" || mediaParam(param)) && hasInputPart(req.Messages, "document") {
				return noPDF, -1
			}
		case "custom":
			if (protocol == "openai-responses" || protocol == "codex") && (param == "" || strings.HasPrefix(param, "tools[")) &&
				slices.ContainsFunc(req.Tools, func(t ToolDef) bool { return t.Type == "custom" }) {
				return noCustom, -1
			}
		}
	}
	if req.ToolChoice != nil || len(req.Tools) < 2 {
		return "", -1
	}
	name := rejectedFunctionName.FindStringSubmatch(message)
	if name == nil && !strings.Contains(codes, "invalid_function_parameters") {
		return "", -1
	}
	if protocol == "gemini" {
		const prefix = "tools[0].functionDeclarations["
		if !strings.HasPrefix(param, prefix) {
			return "", -1
		}
		param = "tools[" + strings.TrimPrefix(param, prefix)
	}
	m := rejectedToolParam.FindStringSubmatch(param)
	if m == nil {
		return "", -1
	}
	i, err := strconv.Atoi(m[1])
	if err != nil || i >= len(req.Tools) || req.Tools[i].Function.Name == "publish_report" ||
		name != nil && wireFunctionName(req.Tools[i].Function.Name) != name[1] {
		return "", -1
	}
	return "", i
}

func mediaParam(param string) bool {
	return strings.HasPrefix(param, "input[") || strings.HasPrefix(param, "messages[") || strings.HasPrefix(param, "contents[")
}

func (c *Client) compatibleRequest(ctx context.Context, req *ChatRequest) *ChatRequest {
	return c.projectFeatures(ctx, req, "")
}

// OmittedInput reports a new substitution on the accepted request. Replay
// of media already acknowledged on this route does not need another notice.
func (s *ChatStream) OmittedInput(kind string) bool {
	return s.request.omittedInputs&modalityCapBits[kind].cap != 0
}

func (c *Client) projectFeatures(ctx context.Context, req *ChatRequest, rejectedFeature LearnedLimit) *ChatRequest {
	key := c.featureKey(req.Model)
	limited := func(kind LearnedLimit) bool {
		key.kind = kind
		return kind == rejectedFeature || key.scope != "" && activeLearnedLimits().get(key) != 0
	}
	base := req.projection
	if base.messages == nil {
		base.messages, base.tools = req.Messages, req.Tools
		base.excluded = c.excludedInputs(ctx, req)
	}
	onlyText := limited(noMedia)
	for _, input := range nativeInputs {
		if onlyText || limited(input.limit) {
			base.excluded |= modalityCapBits[input.kind].cap
		}
	}
	base.noCustom = base.noCustom || limited(noCustom)
	protocol := c.proto.Info().ID
	// A Responses video reference requires a client tool round. A no-tools
	// extraction can use a preview, but cannot resolve that reference.
	if protocol == "openai-responses" && req.ToolChoice == "none" {
		base.excluded |= CapVideo
	}
	next := *req
	next.projection = base
	next.Messages, next.Tools = base.messages, base.tools
	next.videoDelivery, next.omittedInputs = VideoDelivery{}, 0
	if base.noCustom && len(base.tools) > 0 {
		next.Tools = slices.Clone(base.tools)
		for i, tool := range next.Tools {
			next.Tools[i] = jsonFunctionTool(tool)
		}
	}
	portableCalls := base.excluded&CapVideo != 0 || protocol != "openai-responses"
	allowReads := !base.noReader && base.excluded&CapVision == 0 && c.media.canRead != nil && req.ToolChoice == nil && !c.overridesInputOrTools() &&
		!slices.ContainsFunc(base.tools, func(t ToolDef) bool { return t.Function.Name == localVideoName })
	var messages []ChatMessage
	lastMedia := -1
	for i, m := range base.messages {
		content := c.projectMedia(ctx, &next, m, protocol, allowReads)
		changed := content != m.Content
		if changed {
			lastMedia = i
		}
		m.Content = content
		// Stored native calls and their outputs are a pair. Project them as
		// ordinary function history on wires without the native item kind.
		var calls []ToolCall
		for j, call := range m.ToolCalls {
			convert := portableCalls && call.IsVideoRead() || base.noCustom && call.Type == "custom"
			if !convert {
				continue
			}
			if calls == nil {
				calls = slices.Clone(m.ToolCalls)
			}
			if call.Type == "custom" {
				args, _ := json.Marshal(map[string]string{"input": call.Function.Arguments})
				call.Function.Arguments = string(args)
			}
			call.Type = "function"
			calls[j] = call
			m.ToolCalls = calls
			m.ProviderItems = nil
			changed = true
		}
		if changed {
			if messages == nil {
				messages = slices.Clone(base.messages)
			}
			messages[i] = m
		}
	}
	source := messages
	if source == nil {
		source = base.messages
	}
	if fitted := c.fitPictures(ctx, &next, source); len(fitted) > 0 && &fitted[0] != &source[0] {
		messages = fitted
	}
	if next.videoDelivery.LocalReads {
		next.Tools = append(slices.Clone(next.Tools), localVideoTool(next.videoDelivery.Codex != nil))
	}
	if messages != nil {
		// The first replay pass may have filtered items that match the preview
		// rather than the original. Recheck against the actual outgoing bytes.
		if len(c.media.messages) == len(messages) {
			for i, original := range c.media.messages {
				if original.Role == messages[i].Role && original.InternalID == messages[i].InternalID &&
					original.ToolCallID == messages[i].ToolCallID && original.Content == messages[i].Content && slices.Equal(original.ToolCalls, messages[i].ToolCalls) {
					messages[i] = original
				}
			}
		}
		var hash string
		next.Messages, hash = ProjectReplayMessages(messages, c.connection)
		// A same-route answer with a verified projected prefix already saw
		// these substitutions. Do not warn again on every later text turn.
		if lastMedia >= 0 && c.connection != nil {
			for _, m := range next.Messages[lastMedia+1:] {
				if m.Role == "assistant" && m.ReplayPrefixHash != "" && m.ReplaySourceModel == next.Model && m.ReplayAccount == c.connection.AccountID {
					next.omittedInputs = 0
					break
				}
			}
		}
		if c.media.projected != nil {
			c.media.projected(hash)
		}
	}
	return &next
}

func (c *Client) projectMedia(ctx context.Context, next *ChatRequest, m ChatMessage, protocol string, allowReads bool) MessageContent {
	excluded := next.projection.excluded
	if m.Content.IsText() {
		return m.Content
	}
	const media = CapVision | CapPDF | CapAudio | CapVideo
	textOnly := excluded&media == media
	needsProjection := textOnly || strings.Contains(string(m.Content), `"video"`) || strings.Contains(string(m.Content), `"audio"`) ||
		excluded&CapVision != 0 && strings.Contains(string(m.Content), `"image_url"`) ||
		(excluded&CapPDF != 0 || !ProtocolSupportsModality(protocol, ModalityPDF)) && strings.Contains(string(m.Content), `"document"`)
	if !needsProjection {
		return m.Content
	}
	parts := m.Content.Parts()
	var out []ContentPart
	start := 0
	for i, p := range parts {
		switch p.Type {
		case "image_url":
			if excluded&CapVision == 0 {
				continue
			}
			next.omittedInputs |= CapVision
			out = append(out, parts[start:i]...)
			out = append(out, ContentPart{Type: "text", Text: prompt.UnavailableInput(ModalityImage)})
		case "document":
			if excluded&CapPDF == 0 && ProtocolSupportsModality(protocol, ModalityPDF) {
				continue
			}
			next.omittedInputs |= CapPDF
			out = append(out, parts[start:i]...)
			out = append(out, ContentPart{Type: "text", Text: prompt.UnavailableInput("PDF")})
		case ModalityAudio, ModalityVideo:
			if excluded&modalityCapBits[p.Type].cap == 0 && ProtocolSupportsMedia(protocol, p.Type, p.MimeType) {
				continue
			}
			out = append(out, parts[start:i]...)
			canRead := p.Type == ModalityVideo && allowReads && (m.Role == "user" || m.Role == "tool") && c.media.canRead(p)
			hosted := canRead && excluded&CapAudio == 0 && codexClip(p) && c.media.codex.available(ctx, c, next.Model)
			samples := c.media.fallback(ctx, p, hosted)
			next.omittedInputs |= modalityCapBits[p.Type].cap
			if p.Type == ModalityVideo {
				pictures := excluded&CapVision == 0 && slices.ContainsFunc(samples, func(s ContentPart) bool { return s.Type == "image_url" })
				switch {
				case canRead && (pictures || hosted):
					next.videoDelivery.LocalReads = true
					if hosted {
						next.videoDelivery.Codex = c.media.codex
					}
					samples[0].Text += prompt.VideoOverview(VideoID(p.Data))
				case !pictures:
					next.videoDelivery.Unavailable = true
				default:
					next.videoDelivery.PreviewOnly = true
				}
			}
			for _, sample := range samples {
				if excluded&CapAudio != 0 && sample.Type == ModalityAudio {
					next.omittedInputs |= CapAudio
					out = append(out, c.media.fallback(ctx, sample, false)...)
				} else {
					out = append(out, sample)
				}
			}
		default:
			continue
		}
		start = i + 1
	}
	if textOnly {
		return TextContent(contentPartsText(append(out, parts[start:]...)))
	}
	if start == 0 {
		return m.Content
	}
	// A video sample or audio waveform may itself contain images. Filter
	// once, after all derived parts have been composed in source order.
	if excluded&CapVision != 0 {
		out = slices.DeleteFunc(out, func(sample ContentPart) bool { return sample.Type == "image_url" })
	}
	return PartsContent(append(out, parts[start:]...))
}

func (src mediaSource) fallback(ctx context.Context, part ContentPart, hosted bool) []ContentPart {
	note := ContentPart{Type: "text", Text: prompt.UnavailableInput(part.Type)}
	if hosted {
		note.Text = prompt.HintHostedVideo
	}
	// Remote MCP evidence stays native-only. Never invoke a decoder on its
	// behalf or reopen a path supplied in a model or tool message.
	if src.preview == nil || part.Filename == "mcp-attachment" {
		return []ContentPart{note}
	}
	summary, images, err := src.preview(ctx, part.MimeType, part.Data)
	if err != nil {
		note.Text += " No preview: " + err.Error()
	} else {
		note.Text += " " + summary
	}
	return append([]ContentPart{note}, images...)
}
