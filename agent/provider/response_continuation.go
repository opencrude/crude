package provider

import (
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// ResponseReference belongs to one completed assistant message. Local history
// remains complete; the reference only permits omitting an exact server prefix.
type ResponseReference struct {
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	InputHash  string `json:"input_hash"`
	OutputHash string `json:"output_hash"`
	// InputTokens is the input that the service reported for this response,
	// and ToolTokens the estimated part of it that describes the tools.
	InputTokens int `json:"input_tokens,omitempty"`
	ToolTokens  int `json:"tool_tokens,omitempty"`
}

type ResponseContinuationPlan struct {
	PreviousResponseID string
	Start              int
	Reason             string
	// Floor is set on the delta that proves whether the service keeps the
	// conversation: a reply that reports less input lost it.
	Floor int
}

func (p *Provider) ResponseContinuationScope(model string) string {
	if p == nil || p.ProtocolID() != "openai-responses" {
		return ""
	}
	if p.protocolSettings != nil && !p.protocolSettings.ResolveStore(true) {
		return ""
	}
	extras, err := p.routeScopeExtras(model, p.requestExtras())
	if err != nil || extras["store"] == false || extras["truncation"] == "auto" {
		return ""
	}
	for _, key := range []string{"input", "instructions", "model", "conversation", "previous_response_id"} {
		if _, ok := extras[key]; ok {
			return ""
		}
	}
	return p.routedScope("response-continuation-v1", model, []any{extras, p.Sampling()})
}

func BindResponseReference(message *ChatMessage, reference *ResponseReference) {
	if reference == nil {
		return
	}
	copy := *reference
	copy.OutputHash = MessagePrefixHash([]ChatMessage{*message})
	message.ResponseReference = &copy
}

// Reported adds what the service read to produce the referenced response.
func (r *ResponseReference) Reported(req *ChatRequest, input int) {
	r.InputTokens, r.ToolTokens = input, toolTokens(req)
}

func PlanResponseContinuation(req *ChatRequest) ResponseContinuationPlan {
	return planResponseContinuation(req, true)
}

func planResponseContinuation(req *ChatRequest, applyLearnedLimitations bool) ResponseContinuationPlan {
	if req.ResponseContinuationScope == "" {
		return ResponseContinuationPlan{Reason: "disabled"}
	}
	// The anchor is the latest completed response with a stored ID. Output
	// without an ID (a response cut by a stream interruption or a stop, or
	// one written on a wire without storage) travels in the delta after it.
	// The ID of a cut response is never stored, so it cannot be the anchor.
	last, unanchored := -1, false
	for i, v := range slices.Backward(req.Messages) {
		if v.Role != "assistant" {
			continue
		}
		if ref := v.ResponseReference; ref != nil && ref.ID != "" {
			last = i
			break
		}
		unanchored = true
	}
	if last < 0 {
		if unanchored {
			return ResponseContinuationPlan{Reason: "response_id_unavailable"}
		}
		return ResponseContinuationPlan{Reason: "no_completed_response"}
	}
	message := req.Messages[last]
	ref := message.ResponseReference
	if ref.Scope != req.ResponseContinuationScope {
		return ResponseContinuationPlan{Reason: "connection_changed"}
	}
	if ref.InputHash != MessagePrefixHash(req.Messages[:last]) {
		return ResponseContinuationPlan{Reason: "input_prefix_changed"}
	}
	if ref.OutputHash != MessagePrefixHash([]ChatMessage{message}) {
		return ResponseContinuationPlan{Reason: "accepted_output_changed"}
	}
	if applyLearnedLimitations &&
		req.MediaReplayRecovery &&
		LearnedResponseMediaReplayLimitation(req.ResponseContinuationScope) &&
		responsePrefixHasInlineImage(req.Messages[:last]) {
		return ResponseContinuationPlan{Reason: "media_replay_limitation_learned"}
	}
	plan := ResponseContinuationPlan{PreviousResponseID: ref.ID, Start: last + 1, Reason: "delta"}
	if !applyLearnedLimitations {
		return plan
	}
	if LearnedResponseMediaReplayLimitation(droppedChain(req.ResponseContinuationScope)) {
		return ResponseContinuationPlan{Reason: "chain_dropped"}
	}
	if !LearnedResponseMediaReplayLimitation(keptChain(req.ResponseContinuationScope)) {
		if plan.Floor = chainFloor(req, last); plan.Floor == 0 {
			return ResponseContinuationPlan{Reason: "chain_unproven"}
		}
	}
	return plan
}

func responsePrefixHasInlineImage(messages []ChatMessage) bool {
	for _, message := range messages {
		for _, part := range message.Content.Parts() {
			if part.Type != "image_url" {
				continue
			}
			if len(part.Data) > 0 {
				return true
			}
			if part.ImageURL != nil {
				value := strings.TrimSpace(part.ImageURL.URL)
				if len(value) >= len("data:") && strings.EqualFold(value[:len("data:")], "data:") {
					return true
				}
			}
		}
	}
	return false
}

func responsePrefixHasValidInlineImage(messages []ChatMessage) bool {
	for _, message := range messages {
		for _, part := range message.Content.Parts() {
			if part.Type != "image_url" {
				continue
			}
			if len(part.Data) > 0 {
				if inlineImageBytesMatchMIME(part.MimeType, part.Data) {
					return true
				}
				continue
			}
			if part.ImageURL == nil {
				continue
			}
			value := strings.TrimSpace(part.ImageURL.URL)
			if len(value) >= len("data:") &&
				strings.EqualFold(value[:len("data:")], "data:") &&
				validInlineImageDataURL(value) {
				return true
			}
		}
	}
	return false
}

func validInlineImageDataURL(value string) bool {
	if validateOpenAIImageURL(value) != nil {
		return false
	}
	metadata, payload, ok := strings.Cut(value[len("data:"):], ",")
	if !ok {
		return false
	}
	mediaType, _, _ := strings.Cut(metadata, ";")
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(payload)
	}
	return err == nil && inlineImageBytesMatchMIME(mediaType, data)
}

func inlineImageBytesMatchMIME(mediaType string, data []byte) bool {
	switch mediaType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return false
	}
	return ValidateImageBytes(mediaType, data) == nil
}

func continuationMediaReplayRejected(req *ChatRequest, plan ResponseContinuationPlan, cause error) bool {
	if req == nil || !req.MediaReplayRecovery {
		return false
	}
	if plan.PreviousResponseID == "" || plan.Start < 1 ||
		!responsePrefixHasValidInlineImage(req.Messages[:plan.Start-1]) {
		return false
	}
	message := ""
	if status, ok := errors.AsType[*StatusError](cause); ok {
		if status.StatusCode != http.StatusBadRequest && status.StatusCode != http.StatusUnprocessableEntity {
			return false
		}
		message = status.Message
	} else {
		var api *APIError
		if !errors.As(cause, &api) ||
			(api.Type != "" && api.Type != "invalid_request_error") {
			return false
		}
		message = api.Message
	}
	message = strings.ToLower(message)
	return strings.Contains(message, "image_url") &&
		strings.Contains(message, "base64") &&
		(strings.Contains(message, "invalid") || strings.Contains(message, "expected"))
}

func responseContinuation(req *ChatRequest) (string, int) {
	plan := PlanResponseContinuation(req)
	return plan.PreviousResponseID, plan.Start
}

func continuationUnavailable(err error) bool {
	if status, ok := errors.AsType[*StatusError](err); ok {
		return (status.StatusCode == http.StatusBadRequest || status.StatusCode == http.StatusNotFound || status.StatusCode == http.StatusUnprocessableEntity) &&
			(status.Param == "previous_response_id" || status.APICode == "previous_response_not_found")
	}
	var api *APIError
	return errors.As(err, &api) && (api.Param == "previous_response_id" || api.Code == "previous_response_not_found")
}
