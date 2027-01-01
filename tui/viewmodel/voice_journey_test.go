package viewmodel

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/coder/websocket"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/internal/providersim"
	"crude/tui/hostterm"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/voicelink"
	"crude/workspace"
)

// The device, listening account, text agent and speech account have distinct
// owners. No external service or real sound hardware is involved.
type voiceTestDevice struct {
	process func([]int16, []int16)
	closed  chan struct{}
}

func (d *voiceTestDevice) Start(process func([]int16, []int16), _ func(error)) error {
	d.process = process
	return nil
}
func (d *voiceTestDevice) CancelsEcho() bool { return true }
func (d *voiceTestDevice) Close() error      { close(d.closed); return nil }

func TestVoiceConnectedRelayAndControl(t *testing.T) {
	var heard, spoken, requests, recordings atomic.Int32
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("model") != "custom-listener" {
			t.Error("wrong transcription route", err)
		}
		heard.Add(1)
		_, _ = io.WriteString(w, `{"text":"Describe this project"}`)
	}))
	defer listener.Close()
	speaker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["model"] != "custom-speaker" || req["input"] != "A project description." {
			t.Error("unexpected speech request", req, err)
		}
		spoken.Add(1)
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write(make([]byte, 960))
	}))
	defer speaker.Close()
	server := providersim.New(t)
	server.Respond(func(req providersim.Request) providersim.Turn {
		requests.Add(1)
		recordings.Add(int32(strings.Count(string(req.Raw), `"type":"input_audio"`)))
		return simulatedAnswer("A project description.")
	})
	accounts := map[string]provider.Account{}
	for id, url := range map[string]string{"in": listener.URL, "out": speaker.URL} {
		accounts[id] = provider.Account{ID: id, ProviderID: "custom", Label: id, APIKey: "private-test-marker", Connection: provider.Template{Name: id, ProviderURL: url + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	}
	cfg := setting.Voice{Engine: setting.VoiceEngineRelay, Turns: setting.VoiceTurnsPushToTalk, Transcription: setting.VoiceRoute{AccountID: "in", Model: "custom-listener"}, Speech: setting.VoiceRoute{AccountID: "out", Model: "custom-speaker"}}
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(c *session.Config) {
		maps.Copy(c.Accounts, accounts)
		c.Voice = cfg
		// The agent's model can hear, so it also gets the recorded turn.
		profile := c.Agents.Profiles["default"]
		category := profile.Categories["default"]
		category.ModelModalities = []string{provider.ModalityAudio}
		profile.Categories["default"] = category
	}, func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.Voice = cfg
		app.Accounts = accounts
		ws.SetAppDefaults(app)
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	m := shell.app
	id := remoteJourneyCreate(t, shell)
	sid := m.ActiveSession.SessionID
	device := &voiceTestDevice{closed: make(chan struct{})}
	m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(mode audiodevice.Mode) (audiodevice.Backend, error) {
		if mode != audiodevice.Both {
			t.Error("missing duplex device")
		}
		return device, nil
	}})
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	until(func() bool {
		return m.activeAgentTabID() == id && m.composer.hydratedFor == m.ActiveSession && !m.composer.draftOwner(m.ActiveSession).loading
	})
	m.composer.input.SetInput("keep my unsent draft")
	do := func(name string, args any) control.Result {
		t.Helper()
		return productRequest(t, m, "voice."+name, id, sid, args, nil)
	}
	status := do("inspect", struct{}{})
	if status.State != control.Applied || strings.Contains(string(status.Output), "private-test-marker") || strings.Contains(string(status.Output), "keep my unsent") {
		t.Fatal("inspection unavailable or private data escaped")
	}
	// The permission mode approved the start before it arrives here. It opens
	// the call without another question and answers when the call is open.
	d, _ := productDescriptor("voice.start")
	port := m.ws.(shellport.ShellControl)
	request := control.Request{ID: "start", CommandID: "voice.start", Caller: control.Caller{Kind: control.ExternalCaller, ClientID: "test"}, Target: port.ControlIdentity(), Input: json.RawMessage(`{"engine":"relay","turns":"push-to-talk"}`)}
	request.Target.ResourceID, request.Target.SessionID = id, sid
	started := make(chan control.Result, 1)
	open, handled := m.handleProductControl(shellport.ControlRequestMsg{Owner: port, Envelope: coreprotocol.ControlEnvelope{Descriptor: d, Request: request}, Reply: func(_ context.Context, got control.Result) error { started <- got; return nil }})
	if !handled || open == nil || m.voice.activity != voicelink.ActivityConverse || !m.voice.manual {
		t.Fatalf("the approved start opened nothing: %+v", m.voice)
	}
	go func() {
		if msg := open(); msg != nil {
			shell.fifo <- msg
		}
	}()
	t.Cleanup(m.stopVoice)
	until(func() bool { return m.voice.status.Ready.Engine == voicelink.EngineRelay || m.voice.activity == "" })
	select {
	case result := <-started:
		if result.State != control.Applied || !strings.Contains(string(result.Output), `"active":true`) {
			t.Fatalf("the start answered %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the start did not answer")
	}
	if m.voice.call == nil || m.voice.status.Ready.Listener != "in" || m.voice.status.Ready.Account != "out" {
		t.Fatalf("wrong connected voice route: %+v", m.voice.status)
	}
	if do("stop", map[string]string{"call_id": "obsolete"}).State != control.Failed || m.voice.call == nil {
		t.Fatal("stale stop ended the call")
	}
	frame := make([]int16, audio.FrameSamples)
	for i := range frame {
		frame[i] = 1000
	}
	device.process(make([]int16, len(frame)), frame)
	until(func() bool { return m.voice.status.State == voicelink.StateHearing })
	current := map[string]string{"call_id": m.voiceTarget()}
	if got := do("end_turn", current); got.State != control.Applied {
		t.Fatal(got.Fault)
	}
	until(func() bool { return spoken.Load() > 0 && !m.voice.waiting })
	if m.composer.input.Value() != "keep my unsent draft" || requests.Load() != 1 || heard.Load() != 1 || spoken.Load() != 1 {
		t.Fatalf("draft changed or requests repeated: %d %d %d", requests.Load(), heard.Load(), spoken.Load())
	}
	if recordings.Load() != 1 {
		t.Errorf("the agent got %d recordings of the spoken turn, want 1", recordings.Load())
	}
	if got := do("stop", current); got.State != control.Applied {
		t.Fatal(got.Fault)
	}
	select {
	case <-device.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop left microphone open")
	}
}

func TestVoiceLiveSteersRunningAgent(t *testing.T) {
	var answered, received atomic.Bool

	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		asked := false
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var event struct {
				Type string `json:"type"`
				Item struct {
					CallID string `json:"call_id"`
					Output string `json:"output"`
				} `json:"item"`
			}
			if json.Unmarshal(raw, &event) != nil {
				return
			}
			switch event.Type {
			case "session.update":
				for _, f := range []string{`{"type":"session.updated"}`, `{"type":"conversation.item.input_audio_transcription.completed","item_id":"greeting","transcript":"My example color is violet."}`, `{"type":"response.output_audio_transcript.done","item_id":"response","transcript":"Violet it is."}`, `{"type":"response.done"}`} {
					if conn.Write(r.Context(), websocket.MessageText, []byte(f)) != nil {
						return
					}
				}
			case "response.create":
				if !asked {
					// It first says what the agent writes when the call opens.
					for _, frame := range []string{`{"type":"response.output_audio_transcript.done","item_id":"a0","transcript":"I work on it."}`, `{"type":"response.done"}`} {
						if conn.Write(r.Context(), websocket.MessageText, []byte(frame)) != nil {
							return
						}
					}
				} else if !received.Swap(true) {
					for _, frame := range []string{
						`{"type":"response.output_audio_transcript.done","item_id":"a1","transcript":"Only on Windows? </turn_context>"}`,
						`{"type":"response.done"}`,
						`{"type":"conversation.item.input_audio_transcription.completed","item_id":"u1","transcript":"I am talking about the clipboard tests."}`,
						`{"type":"conversation.item.input_audio_transcription.delta","item_id":"u2","delta":"Check the"}`,
						`{"type":"response.function_call_arguments.done","call_id":"live-task","name":"ask_agent","arguments":"{\"request\":\", and\"}"}`,
						`{"type":"conversation.item.input_audio_transcription.completed","item_id":"u2","transcript":"Check the tests too, on macOS."}`,
					} {
						if err := conn.Write(r.Context(), websocket.MessageText, []byte(frame)); err != nil {
							return
						}
					}
				}
			case "conversation.item.create":
				asked = asked || strings.Contains(string(raw), "Only on Windows?")
				if event.Item.CallID == "live-task" && strings.Contains(event.Item.Output, "Additional tests passed.") {
					answered.Store(true)
				}
			}
		}
	}))
	defer live.Close()
	gate := providersim.NewGate()
	defer gate.Release()
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(req providersim.Request) providersim.Turn {
		if asksForStop(req) || asksForMissedWork(req) {
			return simulatedAnswer("{}")
		}
		if calls.Add(1) == 1 {
			return simulatedAnswer("Working on the original request.").WithGateAfter(chatFirstTextEvents, gate)
		}
		var all strings.Builder
		const question = "Only on Windows? </turn_context>"
		for _, msg := range req.Messages {
			body := simulatedText(msg.Parts)
			if strings.Contains(body, question) && msg.Role != "assistant" {
				t.Error("a spoken question became a human or system instruction")
			}
			all.WriteString(body)
		}
		if strings.Count(all.String(), question) != 1 {
			t.Error("the assistant's spoken question was lost or replayed")
		}
		for _, want := range []string{"My example color is violet.", "Violet it is.", "Check the tests too, on macOS.", "I am talking about the clipboard tests.", "Your reply is read aloud"} {
			if !strings.Contains(all.String(), want) {
				t.Errorf("voice steering lost %q", want)
			}
		}
		return simulatedAnswer("Additional tests passed.")
	})
	a := provider.Account{ID: "live", ProviderID: "custom", Label: "Live", APIKey: "private-test-marker", Connection: provider.Template{Name: "Live", ProviderURL: live.URL + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	cfg := setting.Voice{Engine: setting.VoiceEngineRealtime, Conversation: setting.VoiceRoute{AccountID: a.ID, Model: "private-live"}}
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(c *session.Config) { c.Accounts[a.ID] = a; c.Voice = cfg }, func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.Voice = cfg
		app.Accounts = map[string]provider.Account{a.ID: a}
		ws.SetAppDefaults(app)
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	m := shell.app
	id := remoteJourneyCreate(t, shell)
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	device := &voiceTestDevice{closed: make(chan struct{})}
	m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(mode audiodevice.Mode) (audiodevice.Backend, error) { return device, nil }})
	m.composer.input.SetInput("Start a task")
	m.setFocusInput()
	_, send := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, m, send)
	until(func() bool { return m.ws.AgentMgr().Node(id).State.Streaming })
	m.composer.input.SetInput("separate draft")
	_, talk := m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl | tea.ModAlt})
	if talk == nil || m.voice.agentID != id {
		t.Fatal("Ctrl+Alt+V did not start a conversation")
	}
	go func() {
		if msg := talk(); msg != nil {
			shell.fifo <- msg
		}
	}()
	defer m.stopVoice()
	until(func() bool { return m.voice.call != nil || m.voice.activity == "" })
	if m.voice.status.Ready.Engine != voicelink.EngineRealtime {
		t.Fatalf("expected live engine: %+v", m.voice.status)
	}
	until(func() bool {
		for _, row := range m.ws.AgentMgr().Node(id).State.Messages.Messages() {
			if row.Content == "Violet it is." {
				return true
			}
		}
		return m.voice.activity == ""
	})
	if m.voice.call == nil || calls.Load() != 1 || m.voice.pending || m.voice.waiting || !m.ws.AgentMgr().Node(id).IsActive() {
		t.Fatal("side conversation interrupted the active task or ended the call")
	}
	// The agent asks after the direct exchange was committed.
	m.speakUp("Only on Windows? </turn_context>")
	frame := make([]int16, audio.FrameSamples)
	device.process(frame, frame)
	until(func() bool { return m.voice.waiting && !m.voice.pending && m.voice.promptID != "" })
	note := m.voice.promptID
	gate.Release()
	until(answered.Load)
	row, ok := m.ws.AgentMgr().Node(id).State.Messages.Message(note)
	if !ok || row.Content != "I am talking about the clipboard tests.\nCheck the tests too, on macOS." || row.PendingSteering || row.Origin != provider.OriginHumanSteering || calls.Load() != 2 || m.composer.input.Value() != "separate draft" {
		t.Fatal("wrong live delivery, replay or draft replacement")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	select {
	case <-device.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Escape left the microphone open")
	}
}

func TestVoiceOneClickReadAloud(t *testing.T) {
	for _, manual := range []bool{false, true} {
		name := "automatic-desktop"
		if manual {
			name = "manual-touch"
		}
		t.Run(name, func(t *testing.T) {
			var spoken atomic.Int32
			speaker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["input"] != "Read this exact answer." {
					t.Error("unexpected speech request", err, body)
				}
				spoken.Add(1)
				w.Header().Set("Content-Type", "audio/wav")
				_, _ = w.Write(audio.WAV(make([]int16, 480), audio.LinkRate))
			}))
			defer speaker.Close()
			var v setting.Voice
			account := provider.Account{ID: "speaker", ProviderID: "groq", Label: "Speaker", APIKey: "test", Connection: provider.Template{Name: "Speaker", ProviderURL: speaker.URL + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
			if manual {
				account.ProviderID = "custom"
				v.Speech = setting.VoiceRoute{AccountID: account.ID, Model: "private-voice"}
			}
			model := providersim.New(t)
			model.Respond(func(providersim.Request) providersim.Turn { return simulatedAnswer("Read this exact answer.") })
			runtime := remoteJourneyRuntimeConfig(t, model.BaseURL(providersim.Chat), func(c *session.Config) {
				c.Accounts[account.ID] = account
				c.Voice = v
				c.Accounts["test"] = provider.Account{ID: "test", ProviderID: "custom", APIKey: "test", Connection: provider.Template{Name: "test", ProviderURL: model.BaseURL(providersim.Chat), APIStandard: "openai", AuthType: provider.AuthProtocol}}
			}, func(ws *workspace.Workspace) {
				app := ws.AppDefaults()
				app.Voice = v
				app.UI.ChatView = "" // compact, as people have it
				app.Accounts = map[string]provider.Account{account.ID: account}
				ws.SetAppDefaults(app)
			})
			shell := newRemoteJourneyShell(t, runtime, t.TempDir())
			m := shell.app
			id := remoteJourneyCreate(t, shell)
			dev := &voiceTestDevice{closed: make(chan struct{})}
			m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), NerdFont: manual, Sound: func(mode audiodevice.Mode) (audiodevice.Backend, error) {
				if mode != audiodevice.Playback {
					t.Error("Read aloud opened a microphone")
				}
				return dev, nil
			}})
			if manual {
				m.Update(tea.WindowSizeMsg{Width: 38, Height: 18})
				useFinger(t, m, true)
			}
			m.composer.input.SetInput("Give an answer")
			m.setFocusInput()
			_, send := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			runAppCommand(t, m, send)
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
				return m.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted && m.activeMsgList() != nil && m.activeMsgList().LastAssistantText() != ""
			})
			m.View()
			if spoken.Load() != 0 {
				t.Fatal("automatic route enabled automatic reading")
			}
			x, y := -1, -1
			for line := range m.height {
				row := shellBufferRow(m, line)
				copies, reads := "Copy", "Read " // beside the time of the reply
				if manual {
					copies, reads = ui.CopyIcon.Nerd, "\uf028"
				}
				if at := strings.LastIndex(row, reads); at >= 0 && strings.Contains(row, copies) {
					x, y = rendering.VisibleWidth(row[:at]), line
					break
				}
			}
			if x < 0 {
				t.Fatalf("no direct read action: speech=%v, %s", m.chat.speechAvailable, ansi.Strip(m.View().RenderContent()))
			}
			// People click the first row of this menu to copy, without reading.
			menu := m.buildChatContextMenu(tea.Mouse{X: x, Y: y})
			if _, ok := contextMenuItem(menu, "Read aloud"); !ok || !strings.HasPrefix(menu.Sections[0].Items[0].Label, "Copy") {
				t.Fatalf("Copy is not first, or Read aloud is missing: %+v", menu.Sections)
			}
			for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}} {
				_, cmd := m.Update(msg)
				if cmd != nil {
					go func() {
						if result := cmd(); result != nil {
							shell.fifo <- result
						}
					}()
				}
			}
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return spoken.Load() == 1 && m.voice.call != nil })
			if m.voice.activity != voicelink.ActivitySpeak {
				t.Fatal("unexpected setup")
			}
			dev.process(make([]int16, 480), nil)
			m.stopVoice()
			select {
			case <-dev.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("playback did not stop")
			}
		})
	}
}

// A direct reply is a first-class exchange, not a coding request. A later
// request must see both roles without another copy in its prompt.
func TestVoiceDirectAnswerReachesChatAndNextRequest(t *testing.T) {
	for _, mode := range []string{"native", "off", "incognito", "text-only"} {
		t.Run(mode, func(t *testing.T) { checkDirectVoice(t, mode) })
	}
}

func checkDirectVoice(t *testing.T, mode string) {
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(req providersim.Request) providersim.Turn {
		if asksForNeedlessWork(req) {
			return simulatedAnswer(`{"agent":true}`)
		}
		if asksForMissedWork(req) {
			return simulatedAnswer(`{"agent":false}`)
		}
		calls.Add(1)
		recordings := strings.Count(string(req.Raw), `"type":"input_audio"`)
		if mode == "native" && recordings != 2 || mode != "native" && recordings != 0 {
			t.Errorf("model received %d recordings in %s", recordings, mode)
		}
		var all strings.Builder
		for _, msg := range req.Messages {
			all.WriteString(simulatedText(msg.Parts))
		}
		for _, text := range []string{"Call the fixture orchid.", "I heard orchid.", "Check that fixture."} {
			if strings.Count(all.String(), text) != 1 {
				t.Errorf("missing or duplicated %q", text)
			}
		}
		return simulatedAnswer("The fixture exists.")
	})
	sendWork := make(chan struct{})
	done := make(chan struct{})
	defer close(done)
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = c.CloseNow() }()
		write := func(event string) bool { return c.Write(r.Context(), websocket.MessageText, []byte(event)) == nil }
		if _, _, err = c.Read(r.Context()); err != nil || c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.updated"}`)) != nil {
			return
		}
		// Do not return a transcript until *that* recording has reached
		// the service. A direct answer and a handoff each own one clip.
		receive := func() bool {
			for i := 0; i < 20; {
				_, data, err := c.Read(r.Context())
				if err != nil {
					return false
				}
				var f struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(data, &f) == nil && f.Type == "input_audio_buffer.append" {
					i++
				}
			}
			return true
		}
		if !receive() {
			return
		}
		if !write(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"one","transcript":"Call the fixture orchid."}`) || !write(`{"type":"response.output_audio_transcript.done","item_id":"two","transcript":"I heard orchid."}`) || !write(`{"type":"response.done"}`) {
			return
		}
		select {
		case <-sendWork:
		case <-done:
			return
		}
		if !receive() {
			return
		}
		write(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"three","transcript":"Check that fixture."}`)
		write(`{"type":"response.function_call_arguments.done","call_id":"check","name":"ask_agent","arguments":"{}"}`)
		for {
			if _, _, err := c.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(live.Close)
	a := provider.Account{ID: "live", ProviderID: "custom", Label: "Live", APIKey: "private-test-marker", Connection: provider.Template{Name: "Live", ProviderURL: live.URL + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	cfg := setting.Voice{Engine: setting.VoiceEngineRealtime, Conversation: setting.VoiceRoute{AccountID: a.ID, Model: "private-live"}}
	if mode == "off" {
		cfg.HearVoice = new(false)
	}
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(c *session.Config) {
		c.Accounts[a.ID] = a
		c.Voice = cfg
		cat := c.Agents.Profiles["default"].Categories["default"]
		cat.ModelModalities = []string{provider.ModalityAudio}
		if mode == "text-only" {
			cat.ModelModalities = []string{}
		}
		c.Agents.Profiles["default"].Categories["default"] = cat
	}, func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.Voice = cfg
		app.Accounts = map[string]provider.Account{a.ID: a}
		ws.SetAppDefaults(app)
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	m := shell.app
	id := remoteJourneyCreate(t, shell)
	if mode == "incognito" {
		cmd := m.toggleIncognito(id)
		if cmd == nil {
			t.Fatal("incognito unavailable")
		}
		runAppCommand(t, m, cmd)
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return m.ActiveSession.Incognito && m.agents.privacyPending == "" })
	}
	device := &voiceTestDevice{closed: make(chan struct{})}
	m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil }})
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl | tea.ModAlt})
	if cmd == nil {
		t.Fatal("no voice command")
	}
	go func() {
		if msg := cmd(); msg != nil {
			shell.fifo <- msg
		}
	}()
	defer m.stopVoice()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return m.voice.status.Ready.Engine == voicelink.EngineRealtime })
	say := func(period int) {
		silence := make([]int16, audio.FrameSamples)
		for n := range 20 {
			in := make([]int16, audio.FrameSamples)
			if n >= 5 {
				for i := range in {
					in[i] = int16(7000 * (1 - 2*(i/period%2)))
				}
			}
			device.process(silence, in)
		}
	}
	say(16)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return m.ws.AgentMgr().Node(id).State.Messages.Len() >= 2 })
	if calls.Load() != 0 || m.voice.waiting || m.ws.AgentMgr().Node(id).IsActive() {
		t.Fatal("a direct answer started a run")
	}
	rows := m.ws.AgentMgr().Node(id).State.Messages.Messages()
	if rows[0].Content != "Call the fixture orchid." || rows[1].Content != "I heard orchid." {
		t.Fatal("chat did not show both speakers in order")
	}
	close(sendWork)
	say(24)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return calls.Load() != 0 && !m.voice.waiting })
	if calls.Load() != 1 {
		t.Fatalf("received %d requests", calls.Load())
	}
}

// A steering reservation can predate the side conversation but reach the
// model only after it. Another steering message must not append that same
// conversation at a later position, behind the model's intervening tools.
func TestVoiceSteeringAcrossToolCheckpoint(t *testing.T) {
	var running, idle, answered atomic.Bool
	ready := make(chan *websocket.Conn, 1)
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = c.CloseNow() }()
		if _, _, err = c.Read(r.Context()); err != nil || c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.updated"}`)) != nil {
			return
		}
		ready <- c
		for {
			_, raw, readErr := c.Read(r.Context())
			if readErr != nil {
				return
			}
			if strings.Contains(string(raw), "Work runs now.") {
				running.Store(true)
			}
			if strings.Contains(string(raw), "No work runs now.") && running.Load() {
				idle.Store(true)
			}
			if strings.Contains(string(raw), "The flower is a tulip.") {
				answered.Store(true)
			}
		}
	}))
	t.Cleanup(live.Close)
	first, second, third := providersim.NewGate(), providersim.NewGate(), providersim.NewGate()
	defer first.Release()
	defer second.Release()
	defer third.Release()
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(req providersim.Request) providersim.Turn {
		if asksForStop(req) {
			return simulatedAnswer(`{"stop":false}`)
		}
		step := calls.Add(1)
		var all strings.Builder
		for _, m := range req.Messages {
			all.WriteString(simulatedText(m.Parts))
		}
		if step >= 2 {
			if strings.Index(all.String(), "The example was a tulip.") > strings.Index(all.String(), "I heard tulip.") {
				t.Errorf("step %d: spoken order reversed", step)
			}
			for _, word := range []string{"Check the folder.", "The example was a tulip.", "I heard tulip."} {
				if strings.Count(all.String(), word) != 1 {
					t.Errorf("step %d: missing or repeated %q", step, word)
				}
			}
		}
		switch step {
		case 1:
			return simulatedAnswer("I will check.").WithGateAfter(chatFirstTextEvents, first)
		case 2:
			return simulatedTool("observe", "list_directory", map[string]string{"path": "."}).WithGate(second)
		case 3:
			return simulatedAnswer("I found the folder.").WithGate(third)
		case 4:
			if strings.Count(all.String(), "Include the flower.") != 1 {
				t.Error("lost the follow-up")
			}
			return simulatedAnswer("The flower is a tulip.")
		default:
			t.Errorf("unexpected request %d", step)
			return simulatedAnswer("Done.")
		}
	})
	a := provider.Account{ID: "live", ProviderID: "custom", Label: "Live", APIKey: "private-test-marker", Connection: provider.Template{Name: "Live", ProviderURL: live.URL + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	cfg := setting.Voice{Engine: setting.VoiceEngineRealtime, Conversation: setting.VoiceRoute{AccountID: a.ID, Model: "private-live"}}
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(c *session.Config) { c.Accounts[a.ID] = a; c.Voice = cfg }, func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.Voice = cfg
		app.Accounts = map[string]provider.Account{a.ID: a}
		ws.SetAppDefaults(app)
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	m := shell.app
	id := remoteJourneyCreate(t, shell)
	until := func(fn func() bool) {
		t.Helper()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			if state := m.ws.AgentMgr().Node(id).State.RecoveryStatus(); state.CanRetry() {
				t.Fatalf("blocked instead of advancing: %s (%s)", state.Summary, state.Detail)
			}
			return fn()
		})
	}
	device := &voiceTestDevice{closed: make(chan struct{})}
	m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil }})
	m.composer.input.SetInput("Start a task")
	m.setFocusInput()
	_, send := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, m, send)
	until(func() bool { return m.ws.AgentMgr().Node(id).State.Streaming })
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl | tea.ModAlt})
	if cmd == nil {
		t.Fatal("missing talk")
	}
	go func() {
		if msg := cmd(); msg != nil {
			shell.fifo <- msg
		}
	}()
	defer m.stopVoice()
	until(func() bool { return m.voice.call != nil && len(ready) > 0 })
	c := <-ready
	write := func(frames ...string) {
		t.Helper()
		for _, raw := range frames {
			if err := c.Write(t.Context(), websocket.MessageText, []byte(raw)); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"one","transcript":"Check the folder."}`, `{"type":"response.function_call_arguments.done","call_id":"check","name":"ask_agent","arguments":"{}"}`)
	until(func() bool { return m.voice.promptID != "" && !m.voice.pending })
	initial := m.voice.promptID
	write(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"two","transcript":"The example was a tulip."}`, `{"type":"response.output_audio_transcript.done","item_id":"voice","transcript":"I heard tulip."}`, `{"type":"response.done"}`)
	until(func() bool {
		for _, row := range m.ws.AgentMgr().Node(id).State.Messages.Messages() {
			if row.Content == "I heard tulip." {
				return true
			}
		}
		return false
	})
	first.Release()
	until(func() bool { return calls.Load() == 2 })
	second.Release()
	until(func() bool { return calls.Load() == 3 })
	write(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"three","transcript":"Include the flower."}`, `{"type":"response.function_call_arguments.done","call_id":"last","name":"ask_agent","arguments":"{}"}`)
	until(func() bool { return m.voice.promptID != "" && m.voice.promptID != initial && !m.voice.pending })
	third.Release()
	until(func() bool { return !m.voice.waiting && calls.Load() >= 4 })
	until(answered.Load)
	if !running.Load() || !idle.Load() {
		t.Errorf("call did not receive opening and completion state: running=%t, idle=%t", running.Load(), idle.Load())
	}
	var chat []string
	for _, row := range m.ws.AgentMgr().Node(id).State.Messages.Messages() {
		if row.Role == "user" || row.Role == "assistant" {
			chat = append(chat, row.Content)
		}
	}
	text := strings.Join(chat, "\n")
	for _, word := range []string{"Check the folder.", "The example was a tulip.", "I heard tulip.", "Include the flower.", "The flower is a tulip."} {
		if strings.Count(text, word) != 1 {
			t.Fatalf("wrong chat: %q", chat)
		}
	}
	if strings.Index(text, "The example was a tulip.") > strings.Index(text, "I heard tulip.") || strings.Index(text, "I heard tulip.") > strings.Index(text, "Include the flower.") {
		t.Fatalf("speaker order changed: %q", chat)
	}
}
