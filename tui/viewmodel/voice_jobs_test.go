package viewmodel

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/internal/providersim"
	"crude/tui/hostterm"
	"crude/tui/rendering"
	"crude/types/setting"
	"crude/types/voicelink"
	"crude/workspace"
)

// voiceRoom is a device in a room where a person speaks for half a second and
// then is quiet, again and again.
type voiceRoom struct {
	mode  audiodevice.Mode
	open  *atomic.Int32 // open microphones
	total *atomic.Int32 // microphones that ever opened
	quiet bool
	stop  chan struct{}
	once  sync.Once
}

func (r *voiceRoom) CancelsEcho() bool { return true }
func (r *voiceRoom) Start(process func(out, in []int16), _ func(error)) error {
	r.stop = make(chan struct{})
	if r.mode != audiodevice.Playback {
		r.open.Add(1)
		r.total.Add(1)
	}
	// Speakers run twenty times as fast as real time. A microphone runs four
	// times as fast: Crude plays a recording in real time, so a second of
	// recording must not hold twenty seconds of sound.
	tick := time.Millisecond
	if r.mode != audiodevice.Playback {
		tick = 5 * time.Millisecond
	}
	go func() {
		out, loud, silent := make([]int16, audio.FrameSamples), make([]int16, audio.FrameSamples), make([]int16, audio.FrameSamples)
		for i := range loud {
			loud[i] = int16(8000 * (1 - 2*(i/40%2)))
		}
		for n := 0; ; n++ {
			select {
			case <-r.stop:
				return
			case <-time.After(tick):
			}
			in := silent
			if !r.quiet && n%120 > 20 && n%120 < 50 {
				in = loud
			}
			process(out, in)
		}
	}()
	return nil
}

func (r *voiceRoom) Close() error {
	r.once.Do(func() {
		close(r.stop)
		if r.mode != audiodevice.Playback {
			r.open.Add(-1)
		}
	})
	return nil
}

type voiceAgentLab struct {
	t           *testing.T
	shell       remoteJourneyShell
	app         *App
	id, root    string
	open, total atomic.Int32
	quiet       bool
	said        chan string
	results     chan string // what the model got back from each call
}

// newVoiceAgentLab runs a model that makes the given calls in order.
func newVoiceAgentLab(t *testing.T, yolo bool, voice setting.Voice, calls ...string) *voiceAgentLab {
	t.Helper()
	lab := &voiceAgentLab{t: t, root: t.TempDir(), said: make(chan string, 16), results: make(chan string, 16)}
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/speech") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			lab.said <- body["input"].(string)
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(audio.WAV(make([]int16, 2400), audio.LinkRate))
			return
		}
		_, _ = io.WriteString(w, `{"text":"Use the blue one"}`)
	}))
	t.Cleanup(services.Close)
	account := provider.Account{ID: "sound", ProviderID: "custom", Label: "Sound", APIKey: "test", Connection: provider.Template{Name: "Sound", ProviderURL: services.URL + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	voice.Speech = setting.VoiceRoute{AccountID: "sound", Model: "speaker"}
	voice.Transcription = setting.VoiceRoute{AccountID: "sound", Model: "listener"}
	var step atomic.Int32
	endpoint := providersim.New(t)
	endpoint.Respond(func(request providersim.Request) providersim.Turn {
		n := int(step.Add(1))
		if n > 1 {
			for _, message := range slices.Backward(request.Messages) {
				if message.Role == "tool" {
					lab.results <- simulatedText(message.Parts)
					break
				}
			}
		}
		if n > len(calls) {
			return simulatedAnswer("Done.")
		}
		return simulatedCalls(providersim.ToolCall{ID: "voice-" + string(rune('a'+n)), Name: "crude_control", Arguments: calls[n-1]})
	})
	accounts := map[string]provider.Account{account.ID: account}
	runtime := remoteJourneyRuntimeConfig(t, endpoint.BaseURL(providersim.Chat), func(c *session.Config) {
		maps.Copy(c.Accounts, accounts)
		c.Voice = voice
	}, func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.Voice = voice
		app.Accounts = accounts
		ws.SetAppDefaults(app)
	})
	lab.shell = newRemoteJourneyShell(t, runtime, lab.root)
	lab.app = lab.shell.app
	lab.id = remoteJourneyCreate(t, lab.shell)
	lab.app.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(mode audiodevice.Mode) (audiodevice.Backend, error) {
		return &voiceRoom{mode: mode, open: &lab.open, total: &lab.total, quiet: lab.quiet}, nil
	}})
	if yolo {
		lab.app.ws.SetYoloForAgent(lab.id, true)
		remoteJourneyUntil(t, []remoteJourneyShell{lab.shell}, func() bool { return lab.app.ws.YoloForAgent(lab.id) })
	}
	lab.app.ws.(shellport.ShellControl).StartShellControl()
	t.Cleanup(lab.app.stopVoice)
	return lab
}

func (lab *voiceAgentLab) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		switch msg := cmd().(type) {
		case nil:
		case tea.BatchMsg:
			for _, next := range msg {
				lab.run(next)
			}
		default:
			select {
			case lab.shell.fifo <- msg:
			case <-lab.t.Context().Done():
			}
		}
	}()
}

func (lab *voiceAgentLab) until(what string, ok func() bool) {
	lab.t.Helper()
	timeout := time.After(15 * time.Second)
	for !ok() {
		select {
		case msg := <-lab.shell.fifo:
			_, cmd := lab.app.Update(msg)
			lab.run(cmd)
		case <-time.After(2 * time.Millisecond):
		case <-timeout:
			lab.t.Fatalf("timeout: %s\n%s", what, lab.app.View().RenderContent())
		}
	}
}

func (lab *voiceAgentLab) result(what string) string {
	lab.t.Helper()
	var got string
	lab.until(what, func() bool {
		select {
		case got = <-lab.results:
			return true
		default:
			return false
		}
	})
	return got
}

func (lab *voiceAgentLab) submit(text string) {
	lab.t.Helper()
	cmd := lab.app.submitInput(lab.id, text, nil)
	if cmd == nil {
		lab.t.Fatal("the composer did not submit")
	}
	lab.run(cmd)
}

// An agent in a YOLO session talks, asks, records and plays without one more
// question. Each result says what happened, and the microphone closes.
func TestAgentUsesVoiceByItself(t *testing.T) {
	lab := newVoiceAgentLab(t, true, setting.Voice{},
		`{"command":"voice.ask","arguments":{"text":"Which button do you want?","seconds":30}}`,
		`{"command":"voice.record","arguments":{"path":"sounds/line.wav","seconds":1,"transcribe":true}}`,
		`{"command":"voice.record","arguments":{"path":"sounds/line.wav"}}`,
		`{"command":"voice.play","arguments":{"path":"sounds/line.wav"}}`,
		`{"command":"voice.say","arguments":{"text":"The button is blue now."}}`)
	shown := map[string]bool{}
	lab.submit("ask me aloud")
	var answer string
	lab.until("the spoken answer", func() bool {
		screen := lab.app.View().RenderContent()
		for _, words := range []string{"Asking you", "Waits for your answer"} {
			shown[words] = shown[words] || strings.Contains(screen, words) && strings.Contains(screen, "Stop")
		}
		select {
		case answer = <-lab.results:
			return true
		default:
			return false
		}
	})
	if !strings.Contains(answer, `"answer":"Use the blue one"`) || !strings.Contains(answer, `"outcome":"answered"`) {
		t.Errorf("voice.ask returned %s", answer)
	}
	if question := <-lab.said; question != "Which button do you want?" {
		t.Errorf("it asked %q", question)
	}
	if !shown["Asking you"] || !shown["Waits for your answer"] {
		t.Errorf("the person did not see the question and the open microphone: %v", shown)
	}
	recorded := lab.result("the recording")
	if !strings.Contains(recorded, `"outcome":"finished"`) || !strings.Contains(recorded, "Use the blue one") {
		t.Errorf("voice.record returned %s", recorded)
	}
	data, err := os.ReadFile(filepath.Join(lab.root, "sounds", "line.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if clip, err := audio.DecodeWAV(data); err != nil || clip.Duration() < 0.5 {
		t.Errorf("the recording has %.1f s, %v", clip.Duration(), err)
	}
	if again := lab.result("the second recording"); !strings.Contains(again, "exists. Choose a new name") {
		t.Errorf("a recording replaced a file: %s", again)
	}
	if played := lab.result("the playback"); !strings.Contains(played, `"outcome":"finished"`) {
		t.Errorf("voice.play returned %s", played)
	}
	if said := lab.result("the speech"); !strings.Contains(said, `"said":true`) {
		t.Errorf("voice.say returned %s", said)
	}
	lab.until("the devices close", func() bool { return lab.open.Load() == 0 && !lab.app.voice.running() })
}

// The person's stop closes the microphone of an agent at once. The agent gets
// the words and the file so far, and learns why it ended.
func TestPersonStopsAnAgentThatListens(t *testing.T) {
	lab := newVoiceAgentLab(t, true, setting.Voice{},
		`{"command":"voice.listen","arguments":{"seconds":1800,"path":"meeting.wav"}}`)
	lab.submit("listen to the meeting")
	lab.until("words of the room", func() bool { return lab.app.voice.job != nil && len(lab.app.voice.job.heard) > 0 })
	if screen := lab.app.View().RenderContent(); !strings.Contains(screen, "Recording 0:0") {
		t.Errorf("the open microphone does not show:\n%s", screen)
	}
	lab.app.setFocusInput()
	_, cmd := lab.app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	lab.run(cmd)
	lab.until("the microphone closes", func() bool { return lab.open.Load() == 0 })
	result := lab.result("the result")
	for _, want := range []string{`"outcome":"stopped"`, "Use the blue one", "meeting.wav", "The person stopped it"} {
		if !strings.Contains(result, want) {
			t.Errorf("no %q in %s", want, result)
		}
	}
	if _, err := os.Stat(filepath.Join(lab.root, "meeting.wav")); err != nil {
		t.Error(err)
	}
}

// Without an answer the question ends by itself.
func TestAgentQuestionWithoutAnAnswer(t *testing.T) {
	lab := newVoiceAgentLab(t, true, setting.Voice{}, `{"command":"voice.ask","arguments":{"text":"Are you there?","seconds":1}}`)
	lab.quiet = true
	lab.submit("ask me")
	if result := lab.result("the result"); !strings.Contains(result, `"outcome":"no_answer"`) || strings.Contains(result, `"answer"`) {
		t.Errorf("voice.ask returned %s", result)
	}
	if lab.open.Load() != 0 {
		t.Error("the microphone stays open")
	}
}

// The normal permission mode decides. In Manual the person answers before the
// microphone opens, and a setting can refuse it in every mode.
func TestAgentVoiceFollowsPermissionsAndSettings(t *testing.T) {
	const listen = `{"command":"voice.listen","arguments":{"seconds":1}}`
	lab := newVoiceAgentLab(t, false, setting.Voice{}, listen)
	lab.submit("listen")
	lab.until("the approval question", func() bool { return strings.Contains(lab.app.View().RenderContent(), "Deny") })
	if lab.total.Load() != 0 {
		t.Fatal("the microphone opened before the person decided")
	}
	for y := range lab.app.height {
		if before, _, found := strings.Cut(shellBufferRow(lab.app, y), "Deny"); found {
			x := rendering.VisibleWidth(before)
			for _, press := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}} {
				_, cmd := lab.app.Update(press)
				lab.run(cmd)
			}
			break
		}
	}
	lab.until("the turn ends", func() bool { return !lab.app.ws.AgentMgr().Node(lab.id).IsActive() })
	if lab.total.Load() != 0 {
		t.Fatal("the microphone opened after a refusal")
	}
	lab = newVoiceAgentLab(t, true, setting.Voice{Agents: setting.VoiceAgentsSpeak}, listen, `{"command":"voice.say","arguments":{"text":"Hello."}}`)
	lab.submit("listen")
	if result := lab.result("the refusal"); !strings.Contains(result, "lets agents speak but not listen") || lab.total.Load() != 0 {
		t.Errorf("voice.listen returned %s", result)
	}
	if result := lab.result("the speech"); !strings.Contains(result, `"said":true`) {
		t.Errorf("voice.say returned %s", result)
	}
}

// The request of an agent can overtake the news that its turn began. Its
// question must stay until that turn ends, also when both reports come at once.
func TestVoiceJobWaitsForTheNewsOfItsAgent(t *testing.T) {
	for _, atOnce := range []bool{false, true} {
		m := voiceButtonApp(t)
		state := m.ws.AgentMgr().Node("owner").State
		state.Running, state.Streaming, state.Thinking = false, false, false
		state.TurnIdentity.Generation = 3
		job := &voiceJob{agentID: "owner", kind: voiceAsk, text: "Which one?"}
		m.voice.activity = voicelink.ActivitySpeak // this device plays something: the job waits
		m.addVoiceJob(job)
		m.voice.job, m.voice.queue = job, nil
		m.endOrphanedVoiceJob()
		if job.outcome != "" || m.voice.job != job {
			t.Fatalf("the question ended before its turn began: %q", job.outcome)
		}
		state.TurnIdentity.Generation = 4
		if !atOnce {
			state.Running = true
			m.endOrphanedVoiceJob()
			if job.outcome != "" {
				t.Fatalf("the question ended while its agent works: %q", job.outcome)
			}
			state.Running = false
		}
		m.endOrphanedVoiceJob()
		if job.outcome != voiceStopped || m.voice.job != nil {
			t.Fatalf("the question outlives the turn of its agent: %q", job.outcome)
		}
	}
}
