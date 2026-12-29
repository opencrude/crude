package workspace

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"crude/agent/provider"
	"crude/agent/voice"
	"crude/types/setting"
	"crude/types/voicelink"
)

// OpenRouter allows live audio only for some keys. Every other key got a 403
// for each call, or a call that ignored its settings, and a person could not
// talk at all with this account.
func TestConversationGoesOnWithoutLiveAudio(t *testing.T) {
	for _, opens := range []bool{false, true} {
		t.Run(fmt.Sprintf("opens=%t", opens), func(t *testing.T) { checkRefusedLiveAudio(t, opens) })
	}
}

func checkRefusedLiveAudio(t *testing.T, opens bool) {
	dialed := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/alpha/realtime") {
			dialed++
			if opens {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = conn.CloseNow() }()
				if _, _, err := conn.Read(r.Context()); err == nil {
					_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"error","error":{"code":"unpriced_option","message":"The value is not supported on this endpoint; the event was not applied."}}`))
				}
				_, _, _ = conn.Read(r.Context())
				return
			}
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"No realtime access.","code":403}}`))
	}))
	defer server.Close()
	accounts := map[string]provider.Account{"router": {
		ID: "router", Label: "Router", ProviderID: "openrouter", APIKey: "x",
		Connection: provider.Template{Name: "OpenRouter", ProviderURL: server.URL + "/api/v1", APIStandard: "openai", AuthType: provider.AuthBearer},
	}}
	open := func(settings setting.Voice) (VoiceActivity, error) {
		plans, err := voice.ConversationPlans(settings, accounts, "router", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		plan := VoicePlan{start: voicelink.Start{Activity: voicelink.ActivityConverse}, connector: voiceConnector{accounts: accounts}}
		for _, p := range plans {
			plan.ways = append(plan.ways, conversationWay{Plan: p})
		}
		return plan.Open(t.Context())
	}
	for _, settings := range []setting.Voice{{}, {Conversation: setting.VoiceRoute{AccountID: "router", Model: "openai/gpt-realtime-2.1"}}} {
		dialed = 0
		activity, err := open(settings)
		if err != nil || dialed != 1 {
			t.Fatalf("the call ended after %d tries: %#v", dialed, err)
		}
		if r := activity.Ready; r.Engine != voicelink.EngineRelay || r.Listener != "Router" || !r.Speaks {
			t.Errorf("ready %+v", r)
		}
		ctx, cancel := context.WithCancel(t.Context())
		var notices []string
		_ = activity.Run(ctx, make(chan voicelink.Up), func(m voicelink.Down) error {
			if m.Notice != "" {
				notices = append(notices, m.Notice)
			}
			cancel()
			return nil
		})
		activity.Close()
		if len(notices) != 1 || !strings.HasPrefix(notices[0], "Router refused live audio.") {
			t.Errorf("notices %q", notices)
		}
	}
	// The person chose live audio only, so the error names the way out.
	want := "Separate services"
	if opens {
		want = "Choose another model"
	}
	if _, err := open(setting.Voice{Engine: setting.VoiceEngineRealtime}); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("live audio only: %v", err)
	}
}
