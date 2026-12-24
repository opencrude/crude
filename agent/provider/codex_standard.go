package provider

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// codexClientVersion is the Codex CLI release this protocol declares itself.
// The backend shows a model only to a client new enough for it: /models filters
// the roster by the client_version query parameter, and inference rejects a
// model the client is too old for. It must therefore track a current release
// (@openai/codex 0.179.0), not a fixed value from an older build: an older one
// hides whole model families from the picker. TestCodexClientReleaseIsCurrent
// compares it with the npm registry. A var so tests can pin a value.
var codexClientVersion = "0.179.0"

// The Codex client uses these models for its own background work on a
// ChatGPT account: CodexAutoReviewModel reviews actions before they run, and
// the Terra-class CodexBackgroundModel does memory work. Crude uses the same
// models for Auto Review, Errand and the Memory Agent on a ChatGPT account
// when the user has not chosen a model for them. TestCodexRoleModelsAreCurrent
// compares them with the Codex sources.
const (
	CodexAutoReviewModel  = "codex-auto-review"
	CodexBackgroundModel  = "gpt-6.1-terra"
	codexBackgroundFamily = "-terra"
)

// PersistentEffort identifies the local Codex Persistent reasoning mode.
const PersistentEffort = "persistent"

// PersistentRoute binds an opt-in to a specific account and model, without
// pinning inherited connection fields or overwriting ordinary effort.
func PersistentRoute(account, model string) string {
	if account == "" || model == "" {
		return ""
	}
	return account + "\x00" + model
}

// IsCodexAccount reports an account that uses the ChatGPT (Codex) backend.
func IsCodexAccount(account Account) bool {
	return account.ProviderID != "" && account.Connection.StandardForModel("", account.ProviderID) == "codex"
}

// CodexModelOffered reports whether the account offers model. An account
// whose model list is not loaded yet is assumed to offer it.
func CodexModelOffered(account Account, model string) bool {
	roster := CachedTierRoster(account)
	if roster == nil {
		return true
	}
	_, ok := roster[model]
	return ok
}

// CodexStandard is the OpenAI Responses wire protocol spoken by the ChatGPT
// subscription backend at https://chatgpt.com/backend-api/codex. Chat, request
// encoding, streaming, and auth are identical to the Responses API; only the
// model-listing shape differs (the Codex /models endpoint returns
// {"models":[{"slug","display_name","context_window",...}]} instead of the
// standard OpenAI {"data":[...]} envelope). The OAuth bearer token and the
// required chatgpt-account-id / originator / session-id headers are supplied by
// Provider.Headers() from the stored OAuth credentials, so this standard stays
// unaware of authentication.
type CodexStandard struct {
	OpenAIResponsesStandard
}

func (s *CodexStandard) NewStreamDecoder() StreamDecoder {
	return &streamErrorDecoder{protocol: s.Info().ID, inner: &openAIResponsesStreamDecoder{seenProviderItems: make(map[string]struct{})}}
}

// codexServiceTiers are the request values the Codex client sends
// (openai/codex codex-rs/protocol/src/config_types.rs): Fast is "priority",
// Flex is "flex", Ultrafast is "ultrafast", and an explicit Standard is
// "default" (SERVICE_TIER_DEFAULT_REQUEST_VALUE). Standard must be sent: a
// model whose catalog entry names a default_service_tier (Fast on some
// models) would otherwise serve that tier. Which tiers a model actually
// offers to the signed-in plan comes from the /models listing
// (ModelInfo.ServiceTiers); this list is only what the wire can express.
var codexServiceTiers = []string{"default", "priority", "flex", "ultrafast"}

func (s *CodexStandard) RequestExtras(modelID, thinkingEffort string, settings ProtocolSettings) map[string]any {
	// Codex calls the local Persistent choice "disabled" on Responses.
	// See openai/codex, protocol/src/openai_models/reasoning_effort.rs.
	if thinkingEffort == PersistentEffort {
		thinkingEffort = "disabled"
	}
	if settings.ServiceTier == "standard" {
		settings.ServiceTier = "default"
	}
	extras := s.OpenAIResponsesStandard.RequestExtras(modelID, thinkingEffort, settings)
	extras["store"] = false
	return extras
}

func (s *CodexStandard) Info() ProtocolInfo {
	info := s.OpenAIResponsesStandard.Info()
	info.ID = "codex"
	info.Name = "ChatGPT Codex"
	info.Description = "ChatGPT-subscription Responses backend (Sign in with ChatGPT)."
	info.Root = "" // the base URL already is the backend prefix
	info.ChatPath = "responses"
	info.ModelsPath = "models"
	info.DecisionPath = "" // the subscription backend has no decision endpoint
	info.WebSearch = WebSearchNone
	// The codex backend forces store:false itself; the summary knob and the
	// plan speeds are user-selectable.
	info.Options = ProtocolOptions{ReasoningSummaries: true, NativeCompaction: "responses/compact", ServiceTiers: slices.Clone(codexServiceTiers)}
	return info
}

// compactBody adapts the standalone compact request to the backend's
// required top-level instructions, as its create request does. A synthetic
// check without a system message carries its directive there instead.
func (s *CodexStandard) compactBody(req *ChatRequest, directive string, extras map[string]any) (map[string]any, error) {
	body, err := s.OpenAIResponsesStandard.compactBody(req, directive, extras)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	wire, err := decodeJSONObject(raw)
	if err != nil {
		return nil, err
	}
	instructions, input := codexExtractInstructions(wire["input"])
	if instructions == "" {
		instructions = directive
	}
	wire["instructions"], wire["input"] = instructions, codexTypedInput(input)
	return wire, nil
}

// EncodeRequest is the Responses envelope adapted to the stricter ChatGPT codex
// backend contract, verified against the live endpoint:
//   - store must be false (else 400 "Store must be set to false")
//   - stream must be true (else 400 "Stream must be set to true")
//   - max_output_tokens / max_completion_tokens are unsupported (400) and are
//     stripped; the backend caps output server-side
//   - a top-level instructions string is required (else 400 "Instructions are
//     required"); the system/developer message is lifted out of input to it
func (s *CodexStandard) EncodeRequest(req *ChatRequest) ([]byte, error) {
	if req != nil && req.ResponseContinuationScope != "" {
		copy := *req
		copy.ResponseContinuationScope = ""
		req = &copy
	}
	body, err := s.OpenAIResponsesStandard.EncodeRequest(req)
	if err != nil {
		return nil, err
	}
	var wire map[string]any
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, err
	}
	wire["store"] = false
	wire["stream"] = true
	// Stateless Codex requests need the encrypted replay item to retain the
	// provider's reasoning continuity across tool turns.
	wire["include"] = []string{"reasoning.encrypted_content"}
	delete(wire, "max_output_tokens")
	delete(wire, "max_completion_tokens")
	delete(wire, "max_tokens")
	if _, ok := wire["instructions"]; !ok {
		wire["instructions"], wire["input"] = codexExtractInstructions(wire["input"])
	}
	wire["input"] = codexTypedInput(wire["input"])
	return json.Marshal(wire)
}

// codexTypedInput gives every message the typed form that the Codex client
// sends (openai/codex codex-rs/protocol/src/models.rs, ResponseItem::Message):
// type "message" and a list of content parts. Public Responses also accepts
// the role/content shorthand, but this backend's own client never sends it.
func codexTypedInput(input any) any {
	items, ok := input.([]any)
	if !ok {
		return input
	}
	for _, item := range items {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role, ok := msg["role"].(string)
		if !ok {
			continue
		}
		if _, typed := msg["type"]; !typed {
			msg["type"] = "message"
		}
		if text, ok := msg["content"].(string); ok {
			part := "input_text"
			if role == "assistant" {
				part = "output_text"
			}
			msg["content"] = []any{map[string]any{"type": part, "text": text}}
		}
	}
	return items
}

// codexExtractInstructions pulls the system/developer text out of the Responses
// input array into a top-level instructions string and returns the remaining
// input. The codex backend requires the instructions field and rejects a
// system role inside the input array.
func codexExtractInstructions(input any) (string, any) {
	items, ok := input.([]any)
	if !ok {
		return "", input
	}
	var instructions strings.Builder
	out := make([]any, 0, len(items))
	for _, item := range items {
		msg, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		role, _ := msg["role"].(string)
		if role != "system" && role != "developer" {
			out = append(out, item)
			continue
		}
		if content, ok := msg["content"].([]any); ok {
			for _, part := range content {
				p, ok := part.(map[string]any)
				if !ok || p["type"] != "input_text" {
					continue
				}
				if text, ok := p["text"].(string); ok && text != "" {
					if instructions.Len() > 0 {
						instructions.WriteString("\n")
					}
					instructions.WriteString(text)
				}
			}
		}
	}
	return instructions.String(), out
}

// ModelsURL implements ModelLister, adding the client_version query
// parameter the ChatGPT backend requires (HTTP 400 without it).
func (s *CodexStandard) ModelsURL(base *url.URL, cursor string) *url.URL {
	endpoint := joinPath(base, "models")
	query := endpoint.Query()
	query.Set("client_version", codexClientVersion)
	endpoint.RawQuery = query.Encode()
	return endpoint
}

// DecodeModelsPage implements ModelLister for the codex
// {"models":[{"slug","display_name","context_window",...}]} shape, falling
// back to the standard OpenAI envelope in case the endpoint replies with it.
func (s *CodexStandard) DecodeModelsPage(body []byte) (ModelPage, error) {
	var result struct {
		Models []struct {
			Slug   string `json:"slug"`
			Levels []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
			DisplayName      string   `json:"display_name"`
			ContextWindow    int      `json:"context_window"`
			MaxContextWindow int      `json:"max_context_window"`
			ID               string   `json:"id"`
			Name             string   `json:"name"`
			Inputs           []string `json:"input_modalities"`
			ParallelTools    bool     `json:"supports_parallel_tool_calls"`
			// ServiceTiers are the tiers this model offers the signed-in
			// plan (openai/codex ModelInfo.service_tiers); absent means the
			// listing does not say.
			ServiceTiers *[]struct {
				ID string `json:"id"`
			} `json:"service_tiers"`
			DefaultServiceTier *string `json:"default_service_tier"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &result); err != nil || len(result.Models) == 0 {
		// Fall back to the OpenAI shape in case the endpoint replies with it.
		return s.OpenAIResponsesStandard.DecodeModelsPage(body)
	}
	models := make([]ModelInfo, 0, len(result.Models))
	for _, m := range result.Models {
		id := m.Slug
		if id == "" {
			id = m.ID
		}
		if id == "" {
			id = m.Name
		}
		if id == "" {
			continue
		}
		name := m.DisplayName
		if name == "" {
			name = id
		}
		info := ModelInfo{ID: id, Name: name, ContextWindow: m.ContextWindow, MaxContextWindow: m.MaxContextWindow}
		for _, level := range m.Levels {
			if level.Effort == PersistentEffort {
				info.Persistent = true
			}
		}
		// Lack of parallel calls says nothing about sequential calls.
		if m.ParallelTools {
			info.ToolSupport = new(true)
		}
		// Codex declares text, image and audio here. File input and the
		// separate Video Understanding app do not use this enumeration.
		if m.Inputs != nil {
			info.InputSupport = map[string]bool{
				ModalityAudio: slices.Contains(m.Inputs, ModalityAudio),
				ModalityImage: slices.Contains(m.Inputs, ModalityImage),
			}
		}
		if info.ContextWindow <= 0 {
			info.ContextWindow = max(0, info.MaxContextWindow)
		}
		if m.ServiceTiers != nil {
			info.TiersListed, info.ServiceTiers = true, []string{}
			for _, tier := range *m.ServiceTiers {
				if id := strings.TrimSpace(tier.ID); id != "" {
					info.ServiceTiers = append(info.ServiceTiers, id)
				}
			}
		}
		if m.DefaultServiceTier != nil {
			info.DefaultServiceTier = strings.TrimSpace(*m.DefaultServiceTier)
		}
		models = append(models, info)
	}
	return ModelPage{Models: models}, nil
}

// SessionHeaders implements SessionScope: the ChatGPT subscription backend
// requires originator, beta, account, and stable session/thread identifiers
// on every request.
func (s *CodexStandard) SessionHeaders(auth AuthContext, sessionID string) http.Header {
	headers := http.Header{}
	headers.Set("originator", openAIOAuthOrigin)
	headers.Set("openai-beta", "responses=experimental")
	headers.Set("session-id", sessionID)
	headers.Set("thread-id", sessionID)
	// The backend gates model availability on this header for inference, as
	// client_version does for the roster. Both must carry the same release.
	headers.Set("version", codexClientVersion)
	headers.Set("User-Agent", "crude/"+codexClientVersion)
	if auth.OAuth != nil && auth.OAuth.AccountID != "" {
		headers.Set("chatgpt-account-id", auth.OAuth.AccountID)
	}
	return headers
}

// SessionRequestExtras routes requests for one thread to the same prompt cache.
func (s *CodexStandard) SessionRequestExtras(sessionID string) map[string]any {
	return map[string]any{"prompt_cache_key": sessionID}
}
