package core

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/internal/audio"
	"crude/types/setting"
	"crude/types/voicelink"
	"crude/workspace"

	"github.com/coder/websocket"
)

// voiceServer is an OpenAI-compatible endpoint that speaks a tone and
// transcribes every upload as the same words.
func voiceServer(t *testing.T) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/speech":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["input"] == "" || body["voice"] != "alloy" {
				http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
				return
			}
			pcm := make([]byte, 0, 2*4800)
			for i := range 4800 {
				pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(8000*math.Sin(float64(i)/8))))
			}
			_, _ = w.Write(pcm)
		case "/v1/audio/transcriptions":
			_ = r.ParseMultipartForm(32 << 20)
			_ = json.NewEncoder(w).Encode(map[string]string{"text": "open the readme"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func voiceFactory(t *testing.T, url string) Factory {
	account := provider.Account{ID: "local", ProviderID: "custom", Label: "Local speech", APIKey: "key",
		Connection: provider.Template{Name: "Local speech", ProviderURL: url + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	accounts := map[string]provider.Account{"local": account}
	return func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "live-test", "voice-test", setting.Settings{}, coreTestLogger{})
		ws.SetAppDefaults(setting.App{Accounts: accounts, Voice: setting.Voice{
			Speech:        setting.VoiceRoute{AccountID: "local", Model: "tts-1"},
			Transcription: setting.VoiceRoute{AccountID: "local", Model: "whisper-1"},
		}})
		agents := session.DefaultAgentsConfig()
		profile := agents.Profiles["default"]
		profile.Categories["default"] = session.CategoryConfig{AccountID: "local", Model: "live-test"}
		agents.Profiles["default"] = profile
		ws.SetBackendConfig(&session.Config{Agents: agents, Accounts: accounts}, t.TempDir())
		return ws, nil
	}
}

func voiceRuntimeClient(t *testing.T, url string) (*coreclient.Client, string) {
	t.Helper()
	setCoreTestHome(t, t.TempDir())
	root := t.TempDir()
	r, err := New(voiceFactory(t, url), filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	a, b := net.Pipe()
	go func() { _ = ServeConnection(t.Context(), r, b) }()
	client, err := coreclient.Dial(t.Context(), coreclient.SingleCarrier(a), "voice-client")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	var attached coreprotocol.AttachResult
	if err := client.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	return client, attached.WorkspaceID
}

func TestVoiceStreamSpeaksText(t *testing.T) {
	server := voiceServer(t)
	client, id := voiceRuntimeClient(t, server.URL)
	stream, err := client.OpenVoice(t.Context(), id, voicelink.Start{Activity: voicelink.ActivitySpeak})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	ready, err := stream.Recv()
	if err != nil || ready.Ready == nil || ready.Ready.Account != "Local speech" || ready.Ready.Voice != "alloy" {
		t.Fatalf("first message %+v, %v", ready, err)
	}
	if err := stream.Send(voicelink.Up{Text: "Hello there."}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(voicelink.Up{Flush: true}); err != nil {
		t.Fatal(err)
	}
	samples := 0
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("no Spoken after %d samples", samples)
		default:
		}
		m, err := stream.Recv()
		if err != nil {
			t.Fatalf("recv after %d samples: %v", samples, err)
		}
		samples += len(m.Audio) / 2
		if m.Spoken {
			break
		}
	}
	if samples != 4800 {
		t.Fatalf("played %d samples, want the 4800 the service sent", samples)
	}
}

func TestVoiceStreamTranscribesATurn(t *testing.T) {
	server := voiceServer(t)
	client, id := voiceRuntimeClient(t, server.URL)
	stream, err := client.OpenVoice(t.Context(), id, voicelink.Start{Activity: voicelink.ActivityTranscribe, PushToTalk: true})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if m, err := stream.Recv(); err != nil || m.Ready == nil {
		t.Fatalf("first message %+v, %v", m, err)
	}
	speech := make([]int16, audio.LinkRate)
	for i := range speech {
		speech[i] = int16(6000 * math.Sin(float64(i)/5))
	}
	for i := 0; i < len(speech); i += audio.FrameSamples {
		if err := stream.Send(voicelink.Up{Audio: audio.Bytes(speech[i : i+audio.FrameSamples])}); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.Send(voicelink.Up{Commit: true}); err != nil {
		t.Fatal(err)
	}
	for {
		m, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if m.Heard != nil && m.Heard.Final {
			if strings.TrimSpace(m.Heard.Text) != "open the readme" {
				t.Fatalf("heard %q", m.Heard.Text)
			}
			return
		}
	}
}

func TestVoiceStreamRefusesWithoutAnAccount(t *testing.T) {
	client, id := voiceRuntimeClient(t, "http://127.0.0.1:1")
	stream, err := client.OpenVoice(t.Context(), id, voicelink.Start{Activity: voicelink.ActivityConverse, Route: setting.VoiceRoute{AccountID: "gone"}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	time.Sleep(300 * time.Millisecond) // a busy device still learns the reason
	m, err := stream.Recv()
	if err == nil || m.Fault == "" || errors.Is(err, io.EOF) {
		t.Fatalf("got %+v, %v; want a fault", m, err)
	}
}

func TestVoiceStreamDoesNotExposeProviderDiagnostic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":{"message":"sensitive-provider-diagnostic"}}`)
	}))
	defer server.Close()
	client, id := voiceRuntimeClient(t, server.URL)
	stream, err := client.OpenVoice(t.Context(), id, voicelink.Start{Activity: voicelink.ActivitySpeak})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(voicelink.Up{Text: "Read this.", Flush: true}); err != nil {
		t.Fatal(err)
	}
	msg, err := stream.Recv()
	for err == nil && msg.Notice == "" { // the words that it tries to say come first
		msg, err = stream.Recv()
	}
	if err != nil || !strings.Contains(msg.Notice, "400") || strings.Contains(msg.Notice, "sensitive-provider-diagnostic") {
		t.Fatalf("unexpected public notice: %q, err=%v", msg.Notice, err)
	}
}

// The core ends a listen call itself. Its last words must reach a device that
// reads them late, and the end must be a plain end and not a broken stream.
func TestVoiceStreamDeliversItsLastWords(t *testing.T) {
	server := voiceServer(t)
	client, id := voiceRuntimeClient(t, server.URL)
	stream, err := client.OpenVoice(t.Context(), id, voicelink.Start{Activity: voicelink.ActivityListen, Transcribe: true, PushToTalk: true})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := stream.Send(voicelink.Up{Audio: audio.Bytes(make([]int16, 4800))}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(voicelink.Up{Flush: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // a busy device
	heard := ""
	for {
		m, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("after %q the stream broke: %v", heard, err)
		}
		if m.Heard != nil && m.Heard.Final {
			heard = m.Heard.Text
		}
	}
	if heard != "open the readme" {
		t.Errorf("heard %q", heard)
	}
}

// A shell can hang up and detach while its provider's socket is stalled.
// Local cleanup must still complete and acknowledge the control stream.
func TestVoiceHangupDoesNotBlockSessionClose(t *testing.T) {
	ready, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = c.CloseNow() }()
		if _, _, err = c.Read(r.Context()); err != nil || c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.updated"}`)) != nil {
			return
		}
		close(ready)
		<-release // never read the close frame
	}))
	defer server.Close()
	defer close(release)
	client, id := voiceRuntimeClient(t, server.URL)
	call, err := client.OpenVoice(t.Context(), id, voicelink.Start{
		Activity: voicelink.ActivityConverse,
		Engine:   setting.VoiceEngineRealtime,
		Route:    setting.VoiceRoute{AccountID: "local", Model: "live-test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := call.Recv(); err != nil || m.Ready == nil || m.Ready.Engine != voicelink.EngineRealtime {
		t.Fatalf("no live call: %v, %s", err, m.Fault)
	}
	select {
	case <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("provider did not receive the session")
	}
	if err := call.Close(); err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

// A person has one voice. A conversation in a second window takes it over, and
// the first one ends with a reason. Reading aloud elsewhere does not touch it.
func TestVoiceConversationMovesToTheNewestWindow(t *testing.T) {
	server := voiceServer(t)
	client, id := voiceRuntimeClient(t, server.URL)
	open := func(activity string) *coreclient.VoiceStream {
		t.Helper()
		stream, err := client.OpenVoice(t.Context(), id, voicelink.Start{Activity: activity, Engine: setting.VoiceEngineRelay})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		if m, err := stream.Recv(); err != nil || m.Ready == nil {
			t.Fatalf("first message %+v, %v", m, err)
		}
		return stream
	}
	fault := func(stream *coreclient.VoiceStream) <-chan string {
		ended := make(chan string, 1)
		go func() {
			for {
				m, err := stream.Recv()
				if err != nil || m.Fault != "" {
					ended <- m.Fault
					return
				}
			}
		}()
		return ended
	}
	first := fault(open(voicelink.ActivityConverse))
	open(voicelink.ActivitySpeak)
	select {
	case reason := <-first:
		t.Fatalf("reading aloud ended the conversation: %q", reason)
	case <-time.After(100 * time.Millisecond):
	}
	second := fault(open(voicelink.ActivityConverse))
	select {
	case reason := <-first:
		if !strings.Contains(reason, "another window") {
			t.Fatalf("the first conversation ended with %q", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("two conversations listen to one person")
	}
	select {
	case reason := <-second:
		t.Fatalf("the new conversation ended: %q", reason)
	case <-time.After(100 * time.Millisecond):
	}
}
