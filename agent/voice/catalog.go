package voice

import (
	"cmp"
	"embed"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"crude/agent/provider"
)

// Kind is what a voice service does.
type Kind string

// The kinds of voice service.
const (
	// Speech turns text into spoken audio.
	Speech Kind = "speech"
	// Transcription turns spoken audio into text.
	Transcription Kind = "transcription"
	// Realtime holds a live spoken conversation with a speech model.
	Realtime Kind = "realtime"
)

// Kinds lists every kind in display order.
var Kinds = []Kind{Realtime, Speech, Transcription}

// The wire families. Each is one Go implementation that many services share.
const (
	WireREST       = "rest"            // JSON request, audio response (raw, base64 or hex), optional SSE
	WireMultipart  = "multipart"       // multipart audio upload, JSON text response, optional SSE
	WireChatAudio  = "chat-audio"      // chat completions with audio input or output
	WireGemini     = "gemini"          // Gemini generateContent speech and transcription
	WireRealtime   = "openai-realtime" // OpenAI Realtime WebSocket protocol and its dialects
	WireGeminiLive = "gemini-live"     // Gemini Live bidirectional WebSocket
	WireWebRTC     = "openai-webrtc"   // OpenAI Realtime over WebRTC (ChatGPT sign-in)
)

// Service is one voice service of one account, as the catalog describes it.
type Service struct {
	Kind Kind   `json:"-"`
	Wire string `json:"wire"`
	// Path is the endpoint, resolved against the account's API base with
	// RFC 3986 rules ("../v1/x" leaves the protocol's own root). An absolute
	// URL (https:, wss:) is used as written.
	Path string `json:"path"`
	// Dialect selects a variant inside a wire family (realtime: "ga",
	// "grok", "beta", "live", "duplex").
	Dialect string `json:"dialect,omitempty"`
	// Body and Fields are request templates. A string value that is exactly
	// "{name}" takes the request's typed value and is dropped when empty;
	// other strings interpolate. Names: model, text, voice, style, speed,
	// format, language, prompt, rate.
	Body    map[string]any    `json:"body,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// FileField names the multipart audio part (default "file").
	FileField string `json:"file_field,omitempty"`
	// Response decodes a REST answer: "binary" (the body is audio),
	// "base64:<path>" or "hex:<path>" (a JSON field holds audio), "auto"
	// (by content type), or "text:<path>" for transcription.
	Response string `json:"response,omitempty"`
	// Stream turns on incremental answers.
	Stream *StreamShape `json:"stream,omitempty"`
	// PCM is the raw audio the service streams for playback.
	PCM *PCMShape `json:"pcm,omitempty"`
	// Files lists the encoded formats it can save ("mp3", "wav", ...).
	Files []string `json:"files,omitempty"`
	// Upload is the rate of uploaded audio (WAVE, mono 16-bit).
	Upload int `json:"upload,omitempty"`
	// MaxText bounds one speech request in characters; longer text is
	// split at sentence ends. MaxSeconds bounds one transcription upload;
	// longer audio is split at pauses.
	MaxText    int `json:"max_text,omitempty"`
	MaxSeconds int `json:"max_seconds,omitempty"`
	// Style says how speaking-style text reaches the service: "instructions"
	// (a request field), "prompt" (spoken text is prefixed with a direction),
	// "choice" (one of Styles), or empty when it has none.
	Style  string   `json:"style,omitempty"`
	Styles []string `json:"styles,omitempty"`
	// Speed is the allowed speaking-rate range, when the service has one.
	Speed []float64 `json:"speed,omitempty"`
	// Voices is the service's voice list. A person can also name a voice
	// they made with the provider by its ID.
	Voices []Voice `json:"voices,omitempty"`
	Models []Model `json:"models"`
	// DefaultModel and DefaultVoice are what Automatic uses. A service with
	// no default model needs the person to choose one.
	DefaultModel string `json:"default_model,omitempty"`
	DefaultVoice string `json:"default_voice,omitempty"`
	// Transcriber is the model that transcribes the person's speech inside a
	// realtime conversation.
	Transcriber string `json:"transcriber,omitempty"`
	// Sideband is the realtime event WebSocket of a WebRTC call.
	Sideband string `json:"sideband,omitempty"`
	// SidebandOrigin identifies the account origin for a separate, official
	// event host. A custom gateway keeps its own credentials on its own host.
	SidebandOrigin string `json:"sideband_origin,omitempty"`
	// TextRole is the chat role that carries text to speak (chat-audio).
	TextRole string `json:"text_role,omitempty"`
	// HistoryItems and HistoryBytes bound startup chat independently of
	// instructions and the ongoing audio context. Zero means no known cap.
	// QuotesHistory puts the startup chat into the instructions. OpenRouter
	// refuses an earlier answer as a message, and Gemini then takes the
	// earlier question for a new one.
	QuotesHistory bool `json:"quotes_history,omitempty"`
	HistoryItems  int  `json:"history_items,omitempty"`
	HistoryBytes  int  `json:"history_bytes,omitempty"`
	// OwnTurns marks a live model that decides by itself when the person
	// finished. It answers at a pause, so it cannot wait for push to talk.
	OwnTurns bool `json:"own_turns,omitempty"`
	// List says how to ask the account for its models of this job.
	List *ModelList `json:"list,omitempty"`
	// Probe marks a service that the connection's API format suggests but
	// the catalog cannot confirm. Automatic never picks it; a person may.
	Probe bool `json:"probe,omitempty"`
}

// StreamShape describes incremental answers. SSE answers name the event
// type and the field that carries each piece.
type StreamShape struct {
	Body       map[string]any    `json:"body,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	DeltaEvent string            `json:"delta_event,omitempty"`
	Delta      string            `json:"delta"`
	DoneEvent  string            `json:"done_event,omitempty"`
	Done       string            `json:"done,omitempty"`
}

// PCMShape is raw streamed audio: the format name to request and what it is.
type PCMShape struct {
	Format   string `json:"format"`
	Rate     int    `json:"rate"`
	Encoding string `json:"encoding,omitempty"` // "s16le" (default), "f32le"
}

// Model is one model of a service.
type Model struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Dialect overrides the realtime protocol when a gateway serves models
	// with different turn and event contracts.
	Dialect string `json:"dialect,omitempty"`
	// Voices narrows the service's voices for this model.
	Voices []string `json:"voices,omitempty"`
	// Style and Speed override the service's controls for this model.
	Style *string   `json:"style,omitempty"`
	Speed []float64 `json:"speed,omitempty"`
	// Retires is the day the provider stops serving the model
	// (YYYY-MM-DD). Automatic does not pick a retired model.
	Retires string `json:"retires,omitempty"`
}

// Voice is one voice a speech or realtime service offers.
type Voice struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	// Sounds is "female" or "male" when listeners hear it so. The catalog
	// says it once for each ID, and VoicesFor adds it for the other services.
	Sounds string `json:"sounds,omitempty"`
}

// Label is the voice's display name.
func (v Voice) Label() string {
	if v.Name != "" {
		return v.Name
	}
	return v.ID
}

// Offer is the voice services one provider gives its accounts.
type Offer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Checked is the day (YYYY-MM-DD) when somebody last compared the offer
	// with the provider's documentation. docs/reference/voice.md says how.
	Checked   string   `json:"checked"`
	Templates []string `json:"templates,omitempty"`
	Hosts     []string `json:"hosts,omitempty"`
	// Protocols matches custom accounts by their API format (Probe offers).
	Protocols     []string `json:"protocols,omitempty"`
	Speech        *Service `json:"speech,omitempty"`
	Transcription *Service `json:"transcription,omitempty"`
	Realtime      *Service `json:"realtime,omitempty"`
}

// Service returns the offer's service of kind k, or nil.
func (o Offer) Service(k Kind) *Service {
	var s *Service
	switch k {
	case Speech:
		s = o.Speech
	case Transcription:
		s = o.Transcription
	case Realtime:
		s = o.Realtime
	}
	if s == nil {
		return nil
	}
	copy := *s
	copy.Kind = k
	return &copy
}

//go:embed services.json
var catalogFS embed.FS

var catalog = loadCatalog()

// voiceSounds is Voice.Sounds of each voice ID. Gateways offer the voices of
// their providers.
var voiceSounds = func() map[string]string {
	sounds := make(map[string]string)
	for _, offer := range catalog {
		for _, kind := range Kinds {
			if s := offer.Service(kind); s != nil {
				for _, v := range s.Voices {
					if v.Sounds != "" {
						sounds[v.ID] = v.Sounds
					}
				}
			}
		}
	}
	return sounds
}()

func loadCatalog() []Offer {
	data, err := catalogFS.ReadFile("services.json")
	if err != nil {
		panic(fmt.Errorf("voice: read embedded catalog: %w", err))
	}
	var offers []Offer
	if err := json.Unmarshal(data, &offers); err != nil {
		panic(fmt.Errorf("voice: decode embedded catalog: %w", err))
	}
	if err := validateCatalog(offers); err != nil {
		panic(err)
	}
	return offers
}

var wires = map[Kind][]string{
	Speech:        {WireREST, WireChatAudio, WireGemini, WireRealtime, WireWebRTC},
	Transcription: {WireMultipart, WireChatAudio, WireGemini, WireRealtime},
	Realtime:      {WireRealtime, WireGeminiLive, WireWebRTC},
}

func validateCatalog(offers []Offer) error {
	seen := map[string]bool{}
	for _, offer := range offers {
		if offer.ID == "" || seen[offer.ID] {
			return fmt.Errorf("voice: catalog offer %q is missing or repeated", offer.ID)
		}
		seen[offer.ID] = true
		if _, err := time.Parse(time.DateOnly, offer.Checked); err != nil {
			return fmt.Errorf("voice: %s has no day of its last check: %w", offer.ID, err)
		}
		for _, kind := range Kinds {
			s := offer.Service(kind)
			if s == nil {
				continue
			}
			if s.HistoryItems < 0 || s.HistoryBytes < 0 || kind != Realtime && (s.HistoryItems > 0 || s.HistoryBytes > 0) {
				return fmt.Errorf("voice: %s %s has invalid startup history limits", offer.ID, kind)
			}
			if !slices.Contains(wires[kind], s.Wire) {
				return fmt.Errorf("voice: %s %s uses wire %q", offer.ID, kind, s.Wire)
			}
			if s.DefaultModel != "" && !slices.ContainsFunc(s.Models, func(m Model) bool { return m.ID == s.DefaultModel }) {
				return fmt.Errorf("voice: %s %s default model %q is not listed", offer.ID, kind, s.DefaultModel)
			}
			if s.DefaultVoice != "" && len(s.Voices) > 0 && !slices.ContainsFunc(s.Voices, func(v Voice) bool { return v.ID == s.DefaultVoice }) {
				return fmt.Errorf("voice: %s %s default voice %q is not listed", offer.ID, kind, s.DefaultVoice)
			}
			for _, m := range s.Models {
				if m.Retires != "" {
					if _, err := time.Parse(time.DateOnly, m.Retires); err != nil {
						return fmt.Errorf("voice: %s model %s retirement %q: %w", offer.ID, m.ID, m.Retires, err)
					}
				}
			}
		}
	}
	return nil
}

// Catalog returns a copy of every provider offer, for documentation and
// Settings.
func Catalog() []Offer {
	return slices.Clone(catalog)
}

// For returns the offer that matches an account: its template, then the host
// of its address, then (as a probe) its API format. Accounts that run another
// agent program have no voice services of their own.
func For(account provider.Account) (Offer, bool) {
	for _, offer := range catalog {
		if slices.Contains(offer.Templates, account.ProviderID) {
			return offer, true
		}
	}
	host := accountHost(account.Connection.ProviderURL)
	if host != "" {
		for _, offer := range catalog {
			if slices.Contains(offer.Hosts, host) {
				return offer, true
			}
		}
	}
	protocol := strings.TrimSpace(account.Connection.APIStandard)
	for _, offer := range catalog {
		if protocol != "" && slices.Contains(offer.Protocols, protocol) {
			return offer, true
		}
	}
	return Offer{}, false
}

func accountHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Retired reports whether the model's provider has stopped serving it.
func (m Model) Retired(now time.Time) bool {
	if m.Retires == "" {
		return false
	}
	day, err := time.Parse(time.DateOnly, m.Retires)
	return err == nil && !now.Before(day)
}

// Model returns the service's model by ID. An unknown ID is still usable:
// accounts can serve models the catalog does not list.
func (s Service) Model(id string) Model {
	for _, m := range s.Models {
		if m.ID == id {
			return m
		}
	}
	return Model{ID: id}
}

// AutomaticModel is the model Automatic uses: the default, or the first
// listed model that is not retired.
func (s Service) AutomaticModel(now time.Time) string {
	if s.DefaultModel != "" && !s.Model(s.DefaultModel).Retired(now) {
		return s.DefaultModel
	}
	for _, m := range s.Models {
		if !m.Retired(now) && s.DefaultModel != "" {
			return m.ID
		}
	}
	return ""
}

// ModelName is how a person reads a model.
func (s Service) ModelName(id string) string { return cmp.Or(s.Model(id).Name, id) }

func (s Service) dialectFor(model string) string {
	return cmp.Or(s.Model(model).Dialect, s.Dialect)
}

// VoicesFor lists the voices a model can use.
func (s Service) VoicesFor(model string) []Voice {
	out := slices.Clone(s.Voices)
	if ids := s.Model(model).Voices; len(ids) > 0 {
		out = make([]Voice, 0, len(ids))
		for _, id := range ids {
			v := Voice{ID: id}
			if i := slices.IndexFunc(s.Voices, func(v Voice) bool { return v.ID == id }); i >= 0 {
				v = s.Voices[i]
			}
			out = append(out, v)
		}
	}
	for i := range out {
		out[i].Sounds = voiceSounds[out[i].ID]
	}
	return out
}

// VoiceFor is the voice Automatic uses with a model for a speaker who sounds
// "female" or "male". Each voice fits a speaker whose name does not tell.
func (s Service) VoiceFor(model, sounds string) string {
	standard, voices := s.DefaultVoiceFor(model), s.VoicesFor(model)
	if sounds == "" || voiceSounds[standard] == sounds {
		return standard
	}
	if i := slices.IndexFunc(voices, func(v Voice) bool { return v.Sounds == sounds }); i >= 0 {
		return voices[i].ID
	}
	return standard
}

// DefaultVoiceFor is the voice Automatic uses with a model. It is empty for a
// model that the catalog does not know, when each model of the service has its
// own voices: the provider then uses its standard voice.
func (s Service) DefaultVoiceFor(model string) string {
	if model != "" && !slices.ContainsFunc(s.Models, func(m Model) bool { return m.ID == model }) && slices.ContainsFunc(s.Models, func(m Model) bool { return len(m.Voices) > 0 }) {
		return ""
	}
	voices := s.VoicesFor(model)
	if slices.ContainsFunc(voices, func(v Voice) bool { return v.ID == s.DefaultVoice }) {
		return s.DefaultVoice
	}
	if len(voices) > 0 {
		return voices[0].ID
	}
	return s.DefaultVoice
}

// StyleFor is how a model takes a speaking style.
func (s Service) StyleFor(model string) string {
	if m := s.Model(model); m.Style != nil {
		return *m.Style
	}
	return s.Style
}

// SpeedFor is the speaking-rate range of a model, or nil.
func (s Service) SpeedFor(model string) []float64 {
	if m := s.Model(model); len(m.Speed) == 2 {
		return m.Speed
	}
	if len(s.Speed) == 2 {
		return s.Speed
	}
	return nil
}
