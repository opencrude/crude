package provider

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/internal/network"
)

const openRouterWebSearchWire = `{"status":"completed","output":[
	{"id":"ws_tmp_abc123","type":"openrouter:web_search","status":"completed","action":{"type":"search","query":"weather in Montréal","sources":[
		{"type":"url","url":"https://docs.example/"},
		{"type":"url","url":"https://DOCS.example/#anchor"},
		{"type":"url","url":"file:///private.txt"},
		{"type":"url","url":"https://reference.example/"},
		{"type":"url","url":"https://extra.example/"}
	]}},
	{"type":"message","role":"assistant","content":[{"type":"output_text","text":"See https://invented.example/",
		"annotations":[{"type":"url_citation","url":"https://docs.example/","title":"Official result","content":"Matched excerpt"},
		{"type":"url_citation","url":"https://invented.example/","title":"Do not surface"}]}]}
]}`

func TestOpenRouterWebSearchProviderRequests(t *testing.T) {
	const base = "https://openrouter.ai/api/v1/"
	const model = "example/search-model"
	const query = "weather in Montréal"
	var calls atomic.Int32
	var wantBody any
	if err := json.Unmarshal([]byte(`{
		"model":"example/search-model","input":"weather in Montréal","store":false,
		"tools":[{"type":"openrouter:web_search","parameters":{"max_results":2,"max_total_results":2,"max_uses":1}}],
		"tool_choice":"required","include":["web_search_call.action.sources"],"max_tool_calls":1,"max_output_tokens":1024,
		"provider":{"only":["upstream/variant"],"data_collection":"deny"}
	}`), &wantBody); err != nil {
		t.Fatal(err)
	}
	openRouterSearchNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/responses" || r.Host != "openrouter.ai" {
			t.Errorf("wrong search destination: %s %s%s", r.Method, r.Host, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-key" || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("X-Goog-Api-Key") != "" {
			t.Error("search did not use the account's normal request headers")
		}
		var got any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, wantBody) {
			t.Errorf("search included the wrong fields: %v, %v", got, err)
		}
		_, _ = io.WriteString(w, openRouterWebSearchWire)
	})
	for _, protocol := range []string{"openai", "openai-responses", "gemini"} {
		t.Run(protocol, func(t *testing.T) {
			initialCalls := calls.Load()
			connection := DefaultTemplates()["openrouter"]
			connection.ProviderURL, connection.APIStandard = base, protocol
			connection.ExtraBody["previous_response_id"] = "private-chat"
			connection.OpenRouter = &OpenRouterRouting{
				Default: OpenRouterRule{Only: []string{"upstream"}, DataCollection: "deny"},
				Models:  map[string]OpenRouterRule{model: {Only: []string{"upstream/variant"}}},
			}
			p := &Provider{ID: "different-label", AccountID: t.Name(), APIKey: "fixture-key", Model: "private-chat-model"}
			if err := connection.Apply(p); err != nil {
				t.Fatal(err)
			}
			got, err := p.SearchWeb(t.Context(), model, query, 2)
			want := []WebSearchSource{
				{URL: "https://docs.example/", Title: "Official result", Snippet: "Matched excerpt"},
				{URL: "https://reference.example/", Title: "reference.example"},
			}
			if err != nil || !reflect.DeepEqual(got, want) || calls.Load() != initialCalls+1 {
				t.Fatalf("sources=%+v, error=%v, POST count=%d", got, err, calls.Load()-initialCalls)
			}
			if obs, ok := p.WebSearchObservation(model); !ok || !obs.Working || obs.Results != len(want) {
				t.Fatalf("working observation not visible: %+v, %t", obs, ok)
			}
			if obs, ok := p.WebSearchObservation("other-model"); ok {
				t.Fatalf("an untested model inherited this result: %+v", obs)
			}
			if p.ProtocolID() != protocol || p.BaseURL != base || p.Model != "private-chat-model" {
				t.Fatal("search changed the ordinary chat connection or model")
			}
		})
	}
}

func TestOpenRouterWebSearchKeepsCustomAccountOrigin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/search-gateway/responses" ||
			r.Header.Get("X-Search-Key") != "fixture-key" || r.Header.Get("Authorization") != "" {
			t.Errorf("request changed the chosen endpoint or auth: %s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, openRouterWebSearchWire)
	}))
	t.Cleanup(server.Close)
	p := &Provider{ID: "openrouter", AccountID: t.Name(), APIKey: "fixture-key"}
	connection := Template{Name: "Test gateway", ProviderURL: server.URL + "/search-gateway", APIStandard: "gemini", AuthType: AuthCustomHeader, AuthHeader: "X-Search-Key"}
	if err := connection.Apply(p); err != nil {
		t.Fatal(err)
	}
	got, err := p.SearchWeb(t.Context(), "owner/search-model", "weather in Montréal", 1)
	if err != nil || len(got) != 1 || got[0].URL != "https://docs.example/" {
		t.Fatalf("the OpenRouter account did not search at its configured origin: %+v, %v", got, err)
	}
}

func TestOpenRouterWebSearchRequiresTypedEvidence(t *testing.T) {
	for _, tt := range []struct {
		name, output string
		want         int
		failed       bool
	}{
		{"native", `{"type":"web_search_call","status":"completed","action":{"type":"search","sources":[{"type":"url","url":"https://example.com/"}]}}`, 1, false},
		{"empty search", `{"type":"openrouter:web_search","status":"completed","action":{"type":"search","sources":[]}}`, 0, false},
		{"no sources field", `{"type":"openrouter:web_search","status":"completed","action":{"type":"search"}}`, 0, true},
		{"citations only", `{"type":"message","content":[{"type":"output_text","annotations":[{"type":"url_citation","url":"https://invented.example/"}]}]}`, 0, true},
		{"failed", `{"type":"openrouter:web_search","status":"failed","error":"private error","action":{"type":"search","sources":[]}}`, 0, true},
		{"unfinished", `{"type":"openrouter:web_search","status":"in_progress","action":{"type":"search","sources":[]}}`, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sources, err := (openRouterSearchCodec{}).DecodeWebSearch([]byte(`{"status":"completed","output":[`+tt.output+`]}`), 2)
			if tt.failed != (err != nil) || len(sources) != tt.want || (err != nil && strings.Contains(err.Error(), "private error")) {
				t.Fatalf("sources=%+v, error=%v", sources, err)
			}
		})
	}
	if _, err := (&OpenAIResponsesStandard{}).DecodeWebSearch([]byte(openRouterWebSearchWire), 2); !errors.Is(err, errWebSearchNoSources) {
		t.Fatalf("the OpenAI adapter accepted OpenRouter's server tool record: %v", err)
	}
}

// Keep the real provider's origin, auth, and network policy intact. The test
// proxy serves the exact CONNECT destination from a local HTTPS fixture only.
func openRouterSearchNetwork(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	preserveNetworkDefaults(t)
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "openrouter.ai:443" {
			t.Errorf("unexpected request through fixture proxy: %s %s", r.Method, r.Host)
			http.Error(w, "unknown test destination", http.StatusBadGateway)
			return
		}
		up, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 2*time.Second)
		if err != nil {
			t.Error(err)
			http.Error(w, "test endpoint unavailable", http.StatusBadGateway)
			return
		}
		defer up.Close()
		down, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer down.Close()
		if _, err := io.WriteString(down, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			t.Error(err)
			return
		}
		go func() {
			_, _ = io.Copy(up, buffered)
			_ = up.Close()
		}()
		_, _ = io.Copy(down, up)
	}))
	t.Cleanup(proxy.Close)
	settings := network.DefaultSettings()
	settings.ProxyMode, settings.ProxyURL = network.ProxyModeCustom, proxy.URL
	settings.TrustedCertificateHost = "openrouter.ai"
	settings.TrustedCertificateSHA256 = fmt.Sprintf("%x", sha256.Sum256(server.Certificate().Raw))
	if err := network.ConfigureDefault(settings); err != nil {
		t.Fatal(err)
	}
}
