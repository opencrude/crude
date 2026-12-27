//go:build !js

package voice

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"crude/internal/audio"
	"crude/internal/network"

	"github.com/coder/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/opus"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// loopbackCandidates checks that one side of a test call opened ports only on
// this computer. Any other port makes the Windows firewall ask the person, and
// Go builds the test program at a new path each time, so it asks every time.
func loopbackCandidates(t *testing.T, side, sdp string) {
	t.Helper()
	found := false
	for line := range strings.SplitSeq(sdp, "\n") {
		if candidate, ok := strings.CutPrefix(strings.TrimSpace(line), "a=candidate:"); ok {
			found = true
			if fields := strings.Fields(candidate); len(fields) < 5 || !net.ParseIP(fields[4]).IsLoopback() {
				t.Errorf("%s opened a port outside this computer: %s", side, candidate)
			}
		}
	}
	if !found {
		t.Errorf("%s has no address for the call", side)
	}
}

// TestChatGPTCallOverWebRTC runs the ChatGPT voice path against an in-process
// peer: the call offer, the Opus media track both ways, and the sideband's
// hand-off events.
func TestChatGPTCallOverWebRTC(t *testing.T) {
	sideband := make(chan map[string]any, 32)
	heardAudio := make(chan int, 64)
	var serverPC *webrtc.PeerConnection
	mux := http.NewServeMux()
	mux.HandleFunc("/backend-api/codex/realtime/calls", func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("intent") != "quicksilver" || q.Get("architecture") != "avas" {
			t.Errorf("call query %v", q)
		}
		var offer struct {
			SDP     string         `json:"sdp"`
			Session map[string]any `json:"session"`
		}
		// The real service refuses a call without this header.
		if got := r.Header.Get("OpenAI-Alpha"); got != "quicksilver=v2" {
			t.Errorf("OpenAI-Alpha = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&offer); err != nil {
			t.Errorf("offer: %v", err)
		}
		session, _ := json.Marshal(offer.Session)
		if want := `{"audio":{"output":{"voice":"juniper"}},"delegation":{"type":"client"},"initial_items":[{"content":[{"text":"Hello.","type":"input_text"}],"role":"user","type":"message"},{"content":[{"text":"Hi.","type":"output_text"}],"role":"assistant","type":"message"}],"instructions":"voice"}`; string(session) != want {
			t.Errorf("session %s\n   want %s", session, want)
		}
		loopbackCandidates(t, "Crude", offer.SDP)
		settings := webrtc.SettingEngine{}
		settings.SetIncludeLoopbackCandidate(true)
		settings.SetIPFilter(net.IP.IsLoopback)
		settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
		engine := &webrtc.MediaEngine{}
		_ = engine.RegisterDefaultCodecs()
		pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(engine), webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		serverPC = pc
		track, _ := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "model")
		_, _ = pc.AddTrack(track)
		pc.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			decoder, _ := opus.NewDecoderWithOutput(48000, 1)
			pcm := make([]int16, 5760)
			for {
				packet, _, err := remote.ReadRTP()
				if err != nil {
					return
				}
				if n, err := decoder.DecodeToInt16(packet.Payload, pcm); err == nil {
					heardAudio <- n
				}
			}
		})
		pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
			if state != webrtc.PeerConnectionStateConnected {
				return
			}
			go func() {
				encoder, _ := opus.NewEncoder(opus.WithSampleRate(48000), opus.WithChannels(1))
				frame := audio.Resample(sine(480), 24000, 48000)[:960]
				out := make([]byte, 1500)
				for range 25 {
					n, err := encoder.Encode(audio.Bytes(frame), out)
					if err != nil {
						return
					}
					_ = track.WriteSample(media.Sample{Data: append([]byte(nil), out[:n]...), Duration: 20 * time.Millisecond})
					time.Sleep(20 * time.Millisecond)
				}
			}()
		})
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer.SDP}); err != nil {
			t.Fatal(err)
		}
		answer, _ := pc.CreateAnswer(nil)
		gathered := webrtc.GatheringCompletePromise(pc)
		_ = pc.SetLocalDescription(answer)
		<-gathered
		loopbackCandidates(t, "the peer", pc.LocalDescription().SDP)
		w.Header().Set("Location", "/v1/realtime/calls/live_test")
		w.Header().Set("Content-Type", "application/sdp")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(pc.LocalDescription().SDP))
	})
	mux.HandleFunc("/v1/live/live_test", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("OpenAI-Alpha") != "quicksilver=v2" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("sideband %s", r.URL)
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		serverSend(ctx, conn, map[string]any{"type": "session.started", "session": map[string]any{"status": "active"}})
		serverSend(ctx, conn, map[string]any{"type": "input_transcript.added", "item": map[string]any{"text": "Deploy it"}})
		serverSend(ctx, conn, map[string]any{"type": "delegation.created", "item": map[string]any{
			"id": "d1", "type": "delegation", "target": "client", "content": []any{map[string]any{"type": "input_text", "text": "Deploy it"}},
		}})
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			sideband <- m
			if m["type"] == "delegation.context.append" {
				serverSend(ctx, conn, map[string]any{"type": "output_transcript.added", "item": map[string]any{"text": "It is live."}})
				serverSend(ctx, conn, map[string]any{"type": "turn.done", "turn": map[string]any{"role": "assistant", "transcript": "It is live."}})
			}
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer func() {
		if serverPC != nil {
			_ = serverPC.Close()
		}
	}()

	c := client(t, "chatgpt", srv.URL+"/backend-api/codex", Realtime)
	c.service.Sideband = strings.Replace(srv.URL, "http", "ws", 1) + "/v1/live"
	c.mediaIP = net.IP.IsLoopback
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conv, err := c.Converse(ctx, ConversationConfig{Instructions: "voice", Voice: "juniper", History: []Line{{Text: "Hello."}, {Assistant: true, Text: "Hi."}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()
	call := nextEvent(t, conv, EventCall)
	if call.CallID != "d1" || call.Name != "ask_agent" || !strings.Contains(call.Arguments, "Deploy it") {
		t.Fatalf("hand-off %+v", call)
	}
	long := strings.Repeat("Deployé. ", 90)
	if err := conv.Answer("d1", long); err != nil {
		t.Fatal(err)
	}
	for got := ""; got != long; {
		m := <-sideband
		text := m["content"].([]any)[0].(map[string]any)["text"].(string)
		if m["type"] != "delegation.context.append" || m["delegation_item_id"] != "d1" || m["channel"] != "speakable" || len(text) > 500 || !utf8.ValidString(text) {
			t.Fatalf("append %v", m)
		}
		if got += text; !strings.HasPrefix(long, got) {
			t.Fatalf("the answer arrived as %q", got)
		}
	}
	if e := nextEvent(t, conv, EventReplyDone); e.Err != nil {
		t.Fatal(e.Err)
	}
	if e := nextEvent(t, conv, EventAudio); len(e.Audio) == 0 {
		t.Fatal("no model audio over the media track")
	}
	for range 10 {
		if err := conv.Append(sine(480)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case n := <-heardAudio:
		if n != 960 {
			t.Fatalf("server decoded %d samples per packet, want 960", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the person's audio did not reach the peer")
	}
}

func TestVoiceCustomGatewayKeepsItsOwnSideband(t *testing.T) {
	c := client(t, "chatgpt", "https://gateway.invalid/backend-api/codex", Realtime)
	u, err := c.sidebandEndpoint()
	if err != nil || u.String() != "wss://gateway.invalid/v1/live" {
		t.Fatalf("custom sideband: %v %v", u, err)
	}
	c.account.BaseURL = "https://chatgpt.com/backend-api/codex"
	u, err = c.sidebandEndpoint()
	if err != nil || u.String() != c.service.Sideband {
		t.Fatalf("official sideband: %v %v", u, err)
	}
}

func TestVoiceMediaRespectsProxyPolicy(t *testing.T) {
	c := client(t, "chatgpt", "https://voice.invalid/v1", Realtime)
	policy := network.DefaultSettings()
	policy.ProxyMode = network.ProxyModeCustom
	policy.ProxyURL = "http://127.0.0.1:1"
	transport, err := network.NewTransport(policy, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = transport
	if _, err := c.dialWebRTC(t.Context(), ConversationConfig{}); err != errMediaProxy {
		t.Fatalf("direct media was not refused before setup: %v", err)
	}
}
