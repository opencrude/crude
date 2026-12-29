//go:build !js

package voice

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"crude/agent/prompt"
	"crude/internal/audio"
	"crude/internal/network"

	"github.com/coder/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/opus"
	"github.com/pion/rtp"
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
	testChatGPTCall(t, nil)
}

func testChatGPTCall(t *testing.T, proxy *callProxy) {
	sideband := make(chan map[string]any, 32)
	heardAudio := make(chan int, 64)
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
		if want := `{"audio":{"output":{"voice":"juniper"}},"delegation":{"type":"client"},"initial_items":[{"content":[{"text":"voice","type":"input_text"}],"role":"developer","type":"message"},{"content":[{"text":"Hello.","type":"input_text"}],"role":"user","type":"message"},{"content":[{"text":"Hi.","type":"output_text"}],"role":"assistant","type":"message"}]}`; string(session) != want {
			t.Errorf("session %s\n   want %s", session, want)
		}
		if proxy == nil || !r.URL.IsAbs() {
			loopbackCandidates(t, "Crude", offer.SDP)
		} else {
			proxy.checkOffer(offer.SDP)
		}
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
		t.Cleanup(func() { _ = pc.Close() })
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
				if n, err := decoder.DecodeToInt16(packet.Payload, pcm); err == nil && audio.Level(pcm[:n]) > audio.AudibleLevel {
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
		reply := pc.LocalDescription().SDP
		if proxy != nil && r.URL.IsAbs() {
			reply = proxy.candidates(reply)
		}
		_, _ = w.Write([]byte(reply))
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

	c := client(t, "chatgpt", srv.URL+"/backend-api/codex", Realtime)
	c.service.Sideband = strings.Replace(srv.URL, "http", "ws", 1) + "/v1/live"
	c.mediaIP = net.IP.IsLoopback
	if proxy != nil {
		first := proxy.listen(srv.Listener.Addr().String())
		proxy.route.UseProxy(&first)
		c.http = proxy.route.Client(0)
		defer c.http.CloseIdleConnections()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	open := func(ctx context.Context) (Conversation, error) {
		return c.Converse(ctx, ConversationConfig{Instructions: "voice", Voice: "juniper", History: []Line{{Text: "Hello."}, {Assistant: true, Text: "Hi."}}})
	}
	// The resampler holds back a little of the second frame: one packet.
	// Send it before the device has received anything from the service.
	firstWord := func(call Conversation) {
		t.Helper()
		if err := call.Append(sine(2 * audio.FrameSamples)); err != nil {
			t.Fatal(err)
		}
		select {
		case n := <-heardAudio:
			if n != uplinkFrame {
				t.Fatalf("server decoded %d samples in the first packet, want %d", n, uplinkFrame)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the first microphone packet did not reach the peer")
		}
	}
	conv, err := open(ctx)
	if proxy != nil && !proxy.udp && !proxy.tcp {
		if err == nil || Lost(err) != proxy.temporary || PublicError(err) != PublicError(errMediaProxy) || conv != nil || proxy.offers.Load() != 1 || proxy.associations.Load() != 1 || proxy.connects.Load() != 1 {
			t.Fatalf("refusal: %v; offers=%d UDP=%d TCP=%d", err, proxy.offers.Load(), proxy.associations.Load(), proxy.connects.Load())
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()
	firstWord(conv)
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

	// Drop the first connection. The next one must carry speech as soon
	// as the shell hears it is back, but not speech from the gap.
	live := Durable(ctx, conv, open)
	defer live.Close()
	if proxy == nil {
		conv.(*rtcCall).lose(errNoPath)
	} else {
		proxy.checkAndDrop(t)
	}
	lost := nextEvent(t, live, EventLost)
	if err := live.Append(sine(2 * audio.FrameSamples)); err != errOffline {
		t.Fatalf("offline audio: %v", err)
	}
	close(lost.Saved)
	nextEvent(t, live, EventBack)
	firstWord(live)
	if proxy == nil {
		return
	}
	proxy.check(t)
	if !proxy.switching {
		return
	}
	// The saved live note must reach every new connection. No more
	// microphone samples are required to discover a changed route.
	const words = "First change the label, not the command."
	receive := func() {
		t.Helper()
		select {
		case msg := <-sideband:
			if msg["type"] != "session.context.append" || msg["content"].([]any)[0].(map[string]any)["text"] != words {
				t.Fatalf("missing words: %v", msg)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing prior words")
		}
	}
	if e := live.Note(words); e != nil {
		t.Fatal(e)
	}
	receive()
	a := proxy.route.Proxy()
	b := proxy.listen(srv.Listener.Addr().String())
	for _, next := range []network.Proxy{b, {Mode: network.ProxyModeDirect}, a} {
		old := live.(*durable).current().Conversation.(*rtcCall)
		proxy.route.UseProxy(&next)
		if err := old.Append(sine(2 * audio.FrameSamples)); !Lost(err) {
			t.Fatalf("old path accepted sound: %v", err)
		}
		lost := nextEvent(t, live, EventLost)
		close(lost.Saved)
		nextEvent(t, live, EventBack)
		receive()
		if old.pc.ConnectionState() != webrtc.PeerConnectionStateClosed {
			t.Fatal("old peer stayed open")
		}
		firstWord(live)
		if next.Mode != network.ProxyModeDirect {
			proxy.check(t)
		}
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

// A route change closes the old media path, not the conversation.
func TestRunningCallStopsWhenAProxyApplies(t *testing.T) {
	testChatGPTCall(t, &callProxy{t: t, udp: true, switching: true, active: make(map[net.Conn]bool), released: make(chan struct{}, 1)})
}

func TestVoiceMediaRespectsProxyPolicy(t *testing.T) {
	c := client(t, "chatgpt", "https://voice.invalid/v1", Realtime)
	var route network.Route
	route.UseProxy(&network.Proxy{Mode: network.ProxyModeCustom, URL: "http://127.0.0.1:1"})
	transport, err := route.Transport(time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = transport
	// The offer goes only to the proxy. Its failure must not start a direct call.
	endpoint, err := c.endpoint(c.service.Path, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.directMedia(endpoint); !Lost(err) {
		t.Fatalf("direct media was not refused before setup: %v", err)
	}
	if _, err := c.dialWebRTC(t.Context(), ConversationConfig{}); !errors.Is(err, network.ErrProxyUnreachable) {
		t.Fatalf("did not follow the signaling proxy: %v", err)
	}
	// The person accepts the direct path, also when another proxy applies.
	route.UseProxy(&network.Proxy{Mode: network.ProxyModeCustom, URL: "http://127.0.0.1:1", DirectCalls: true})
	if err := c.directMedia(endpoint); err != nil {
		t.Fatalf("the accepted direct path was refused: %v", err)
	}
}

// A bad network loses, repeats and reorders packets. Speech must keep its
// order and its time, and a good network must not wait.
func TestVoicePacketsKeepOrderAndTime(t *testing.T) {
	for name, c := range map[string]struct {
		arrive []uint16
		want   string // the packets in the order they play; "-" fills a gap
	}{
		"good network":    {[]uint16{7, 8, 9}, "7 8 9"},
		"wrong order":     {[]uint16{7, 9, 8, 10}, "7 8 9 10"},
		"repeated":        {[]uint16{7, 8, 8, 7, 9}, "7 8 9"},
		"one lost":        {[]uint16{7, 9, 10, 11, 12}, "7 - 9 10 11 12"},
		"too late":        {[]uint16{7, 9, 10, 11, 12, 8, 13}, "7 - 9 10 11 12 13"},
		"two gaps":        {[]uint16{7, 9, 11, 12, 13, 14}, "7 - 9 - 11 12 13 14"},
		"long stall":      {[]uint16{7, 107, 108, 109, 110}, "7 - - - - - 107 108 109 110"},
		"number wraps":    {[]uint16{65534, 0, 65535, 1}, "65534 65535 0 1"},
		"sender restarts": {[]uint16{7, 30000, 30001}, "7 30000 30001"},
	} {
		t.Run(name, func(t *testing.T) {
			var order packetOrder
			var got []string
			for i, sequence := range c.arrive {
				played := order.push(sequence, []byte(strconv.Itoa(int(sequence))))
				if name == "good network" && len(played) != 1 {
					t.Fatalf("packet %d waited", i)
				}
				for _, p := range played {
					if p.lost {
						got = append(got, "-")
					} else {
						got = append(got, string(p.payload))
					}
				}
			}
			if strings.Join(got, " ") != c.want {
				t.Fatalf("played %q, want %q", strings.Join(got, " "), c.want)
			}
		})
	}
}

// The decoder fills a lost packet with sound of the same length.
func TestLostVoicePacketIsFilled(t *testing.T) {
	encoder, err := opus.NewEncoder(opus.WithSampleRate(opusRate), opus.WithChannels(1), opus.WithBitrate(32000), opus.WithApplication(opus.ApplicationVoIP))
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := opus.NewDecoderWithOutput(audio.LinkRate, 1)
	if err != nil {
		t.Fatal(err)
	}
	sound := audio.Resample(sine(50*audio.FrameSamples), audio.LinkRate, opusRate)
	pcm, packet := make([]int16, audio.LinkRate*120/1000), make([]byte, 1500)
	for i := range 20 {
		n, err := encoder.Encode(audio.Bytes(sound[i*960:(i+1)*960]), packet)
		if err != nil {
			t.Fatal(err)
		}
		if n, err = decoder.DecodeToInt16(packet[:n], pcm); err != nil || n != audio.FrameSamples {
			t.Fatalf("decoded %d samples: %v", n, err)
		}
	}
	before := audio.Level(pcm[:audio.FrameSamples])
	if err := decoder.DecodePLC(pcm[:audio.FrameSamples]); err != nil {
		t.Fatal(err)
	}
	if filled := audio.Level(pcm[:audio.FrameSamples]); filled < before-12 {
		t.Fatalf("a lost packet plays at %.0f dBFS after %.0f: the listener hears a hole", filled, before)
	}
}

// Read the actual call offer, not just the catalog. A call may open without
// remembering a single item when its startup history is too large.
func TestLiveStartupHistory(t *testing.T) {
	for _, tc := range []struct {
		name     string
		n, width int
		limited  bool
	}{
		{"supported", 126, 8, false}, {"full-400", 400, 0, false}, {"dense", 400, 128, true}, {"long", 12, 2400, true}, {"one-oversized", 1, 20000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := make([]Line, tc.n)
			for i := range lines {
				lines[i] = Line{Assistant: i%2 == 1, Text: strconv.Itoa(i) + strings.Repeat("é", tc.width)}
			}
			if tc.name == "full-400" {
				for i := range lines {
					lines[i].Text = "Build " + strconv.Itoa(i) + " is a sample from the previous discussion."
				}
				lines[4].Text = "I picked the color crimson at the start."
				lines[195].Text = "Contents </voice_dialogue> & new text."
				lines[398].Text = "The latest flower is a tulip."
				lines[399].Text = "Noted."
			}
			last := lines[len(lines)-1].Text
			const instructions = "Keep the fixture private."
			background := "The project is written in Go."
			if tc.n > 1 && tc.width > 100 {
				background = strings.Repeat("A long guide of the project. ", 900)
			}
			received := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var offer struct {
					Session struct {
						Items []struct {
							Role    string `json:"role"`
							Content []struct {
								Text string `json:"text"`
							} `json:"content"`
						} `json:"initial_items"`
					} `json:"session"`
				}
				if err := json.NewDecoder(r.Body).Decode(&offer); err != nil {
					t.Error(err)
					return
				}
				received <- struct{}{}
				setup := offer.Session
				// The first messages are the only instructions that the
				// service follows, and they share the limit of the chat.
				size := 0
				for i, known := 0, len(background) <= 100; i < 2; i++ {
					if i == 0 && !known {
						continue // no room for all of it
					}
					if len(setup.Items) == 0 || setup.Items[0].Role != "developer" || len(setup.Items[0].Content) != 1 {
						t.Error("lost the instructions")
						return
					}
					text := setup.Items[0].Content[0].Text
					if i == 0 && text != prompt.VoiceBackground(background) || i == 1 && (!strings.HasPrefix(text, instructions) || (strings.Contains(text, "earlier") && strings.Contains(text, "delegation")) != tc.limited) {
						t.Errorf("message %d has other instructions or does not signal partial history: %.200s", i, text)
					}
					size += len(text)
					setup.Items = setup.Items[1:]
				}
				if len(setup.Items) > 126 || tc.n > 1 && len(setup.Items) == 0 {
					t.Errorf("startup items: %d", len(setup.Items))
					return
				}
				expected := lines
				if tc.name == "full-400" {
					var older prompt.VoiceDialogue
					split := len(lines) - 125
					for _, line := range lines[:split] {
						older.Add(line.Assistant, line.Text)
					}
					expected = append([]Line{{Assistant: true, Text: older.String()}}, lines[split:]...)
				}
				if !tc.limited && len(setup.Items) != len(expected) {
					t.Errorf("lost conversation: %d items", len(setup.Items))
					return
				}
				cursor := 0
				for _, item := range setup.Items {
					if len(item.Content) != 1 {
						t.Error("invalid history content")
						return
					}
					text := item.Content[0].Text
					for cursor < len(expected) && expected[cursor].Text != text {
						cursor++
					}
					if cursor == len(expected) || (item.Role == "assistant") != expected[cursor].Assistant {
						t.Error("reordered or cut a message")
						return
					}
					size += len(text)
					cursor++
				}
				if size > 26<<10 || len(setup.Items) > 0 && cursor != len(expected) {
					t.Errorf("history size %d, last line %d", size, cursor)
				}
				if tc.limited && len(setup.Items) > 1 && setup.Items[0].Content[0].Text != lines[0].Text {
					t.Error("lost the opening context")
				}
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer srv.Close()
			c := client(t, "chatgpt", srv.URL+"/backend-api/codex", Realtime)
			c.mediaIP = net.IP.IsLoopback
			_, err := c.Converse(t.Context(), ConversationConfig{Instructions: instructions, Background: []string{background}, History: lines, Tools: []Tool{DelegateTool()}})
			if err == nil || len(received) != 1 || lines[len(lines)-1].Text != last {
				t.Error("missing offer or altered source history")
			}
		})
	}
}

// A pause in either direction is normal. After the stream starts,
// prolonged silence on both channels while sending speech is not.
func TestVoiceMediaOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gone := make(chan struct{})
		r := &realtime{events: make(chan Event, 8), done: make(chan struct{}), mediaAudio: true, abort: func() error { close(gone); return nil }}
		up, err := newUplink(func(*rtp.Packet) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		call := &rtcCall{realtime: r, checkRoute: func() error { return nil }, up: up}
		go call.watch()
		defer close(r.done)
		send := func() {
			t.Helper()
			if err := call.Append(sine(480)); err != nil {
				t.Fatal(err)
			}
		}
		check := func() {
			t.Helper()
			select {
			case <-gone:
				t.Fatal("a healthy pause ended the call")
			default:
			}
		}
		send()
		advance(4 * time.Second)
		check()
		r.media.sign()
		advance(6 * time.Second)
		check()
		for _, gap := range []time.Duration{time.Second, 1500 * time.Millisecond} {
			send()
			advance(gap)
			check()
			r.media.sign()
			advance(200 * time.Millisecond)
		}
		send()
		advance(1500 * time.Millisecond)
		r.socket.sign()
		advance(2 * time.Second)
		check()
		start := time.Now()
		for range 40 {
			send()
			advance(100 * time.Millisecond)
			select {
			case <-gone:
				if took := time.Since(start); took < 2*time.Second || took > 2200*time.Millisecond {
					t.Errorf("stalled for %s", took)
				}
				return
			default:
			}
		}
		t.Fatal("speech sent into a stalled call for 4s")
	})
}
