package viewmodel

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/coder/websocket"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/internal/providersim"
	"crude/tui/hostterm"
	"crude/tui/screens/confirmation"
	"crude/tui/voicecall"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// voiceService is a live speech service that says all it is told.
type voiceService struct {
	mu     sync.Mutex
	told   []string
	ready  chan *websocket.Conn
	conn   *websocket.Conn
	reads  atomic.Pointer[providersim.Gate] // holds the reading of answered words
	leaves atomic.Pointer[providersim.Gate] // holds the reading of a goodbye
	// microphone takes the sound of the person. A recording that comes back for
	// its text has all of missedWork.
	microphone *voiceTestDevice
	sounds     atomic.Int32 // pieces of sound that arrived
}

// speaks sends the sound of speech for d. The service has it when arrived is true.
func (s *voiceService) speaks(d time.Duration) (arrived func() bool) {
	frame, silence := make([]int16, audio.FrameSamples), make([]int16, audio.FrameSamples)
	for i := range frame {
		frame[i] = int16(7000 * (1 - 2*(i/40%2)))
	}
	hear := func(count int, sound []int16) {
		for range count {
			s.microphone.process(silence, slices.Clone(sound))
			time.Sleep(time.Millisecond) // the device drops sound that comes in one piece
		}
	}
	hear(15, silence)
	hear(audio.SamplesIn(d, audio.LinkRate)/audio.FrameSamples, frame)
	hear(25, silence)
	last, since := s.sounds.Load(), time.Now()
	return func() bool {
		if now := s.sounds.Load(); now != last {
			last, since = now, time.Now()
		}
		return last > 0 && time.Since(since) > 200*time.Millisecond
	}
}

// hears sends the caption of a person who still speaks.
func (s *voiceService) hears(t *testing.T, id, words string) {
	t.Helper()
	frame := fmt.Sprintf(`{"type":"conversation.item.input_audio_transcription.delta","item_id":%q,"delta":%q}`, id, words)
	if err := s.conn.Write(t.Context(), websocket.MessageText, []byte(frame)); err != nil {
		t.Fatal(err)
	}
}

// answers sends words of the person that the speech model answers by itself.
func (s *voiceService) answers(t *testing.T, id, words, reply string) {
	t.Helper()
	s.begins(t, id, words, "")
	s.ends(t, reply)
}

// begins sends words of the person and the first words of the answer.
func (s *voiceService) begins(t *testing.T, id, words, first string) {
	t.Helper()
	s.sends(t, fmt.Sprintf(`{"type":"conversation.item.input_audio_transcription.completed","item_id":%q,"transcript":%q}`, id, words),
		`{"type":"response.created"}`)
	if first != "" {
		s.sends(t, fmt.Sprintf(`{"type":"response.output_audio_transcript.delta","item_id":"","delta":%q}`, first))
	}
}

// ends sends the whole answer and its end.
func (s *voiceService) ends(t *testing.T, reply string) {
	t.Helper()
	s.sends(t, fmt.Sprintf(`{"type":"response.output_audio_transcript.done","item_id":"","transcript":%q}`, reply), `{"type":"response.done"}`)
}

func (s *voiceService) sends(t *testing.T, frames ...string) {
	t.Helper()
	for _, frame := range frames {
		if err := s.conn.Write(t.Context(), websocket.MessageText, []byte(frame)); err != nil {
			t.Fatal(err)
		}
	}
}

func (s *voiceService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_, _ = fmt.Fprintf(w, `{"text":%q}`, missedWork)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	if _, _, err = c.Read(r.Context()); err != nil || c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.updated"}`)) != nil {
		return
	}
	s.ready <- c
	for {
		_, raw, err := c.Read(r.Context())
		if err != nil {
			return
		}
		if text := string(raw); strings.Contains(text, `"conversation.item.create"`) {
			s.mu.Lock()
			s.told = append(s.told, text)
			s.mu.Unlock()
		} else if strings.Contains(text, `"input_audio_buffer.append"`) {
			s.sounds.Add(1)
		} else if strings.Contains(text, `"response.create"`) {
			for _, reply := range []string{`{"type":"response.output_audio_transcript.done","item_id":"","transcript":"I say it."}`, `{"type":"response.done"}`} {
				if c.Write(r.Context(), websocket.MessageText, []byte(reply)) != nil {
					return
				}
			}
		}
	}
}

// with returns the messages that the service got with these words.
func (s *voiceService) with(words string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.told), func(m string) bool { return !strings.Contains(m, words) })
}

// liveCall opens a conversation with a new agent whose model answers with
// respond. say speaks one request that the speech model hands to the agent.
func liveCall(t *testing.T, root string, respond func(providersim.Request) providersim.Turn) (shell remoteJourneyShell, id string, service *voiceService, say func(string)) {
	t.Helper()
	return liveCallAfter(t, root, respond, func(remoteJourneyShell) {})
}

// liveCallAfter does the same, after the work of another agent began.
func liveCallAfter(t *testing.T, root string, respond func(providersim.Request) providersim.Turn, before func(remoteJourneyShell)) (shell remoteJourneyShell, id string, service *voiceService, say func(string)) {
	t.Helper()
	return liveCallOn(t, root, providersim.Chat, "openai", respond, before)
}

func liveCallOn(t *testing.T, root string, wire providersim.Wire, standard string, respond func(providersim.Request) providersim.Turn, before func(remoteJourneyShell)) (shell remoteJourneyShell, id string, service *voiceService, say func(string)) {
	t.Helper()
	service = &voiceService{ready: make(chan *websocket.Conn, 1)}
	live := httptest.NewServer(service)
	t.Cleanup(live.Close)
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		if asksForGoodbye(r) {
			_, said, _ := strings.Cut(allText(r), `"said":`)
			turn := simulatedAnswer(fmt.Sprintf(`{"leave":%t,"agent":%t}`, strings.Contains(said, `goodbye"`) || strings.Contains(said, `goodbye."`), strings.Contains(said, "Commit it")))
			if gate := service.leaves.Load(); gate != nil {
				turn = turn.WithGate(gate)
			}
			return turn
		}
		if asksForNeedlessWork(r) {
			return simulatedAnswer(fmt.Sprintf(`{"agent":%t}`, !strings.Contains(allText(r), `"said":"`+smallTalk)))
		}
		if asksForMissedWork(r) {
			turn := simulatedAnswer(fmt.Sprintf(`{"agent":%t,"reply":"I look into the paste."}`, strings.Contains(allText(r), `"said":"`+missedWork)))
			if gate := service.reads.Load(); gate != nil {
				turn = turn.WithGate(gate)
			}
			return turn
		}
		return respond(r)
	})
	a := provider.Account{ID: "live", ProviderID: "custom", Label: "Live", APIKey: "private-test-marker", Connection: provider.Template{Name: "Live", ProviderURL: live.URL + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer}}
	cfg := setting.Voice{Engine: setting.VoiceEngineRealtime, Conversation: setting.VoiceRoute{AccountID: a.ID, Model: "private-live"}, Transcription: setting.VoiceRoute{AccountID: a.ID, Model: "private-ears"}}
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(wire), func(c *session.Config) {
		agent := c.Accounts["test"]
		agent.Connection.APIStandard = standard
		c.Accounts["test"], c.Accounts[a.ID], c.Voice = agent, a, cfg
	}, func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.Voice = cfg
		app.Accounts = map[string]provider.Account{a.ID: a}
		ws.SetAppDefaults(app)
	})
	shell = newRemoteJourneyShell(t, runtime, root)
	m := shell.app
	before(shell)
	id = remoteJourneyCreate(t, shell)
	device := &voiceTestDevice{closed: make(chan struct{})}
	service.microphone = device
	m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil }})
	m.setFocusInput()
	_, talk := m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl | tea.ModAlt})
	if talk == nil {
		t.Fatal("Ctrl+Alt+V did not start a conversation")
	}
	go func() {
		if msg := talk(); msg != nil {
			shell.fifo <- msg
		}
	}()
	t.Cleanup(m.stopVoice)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return m.voice.call != nil && len(service.ready) > 0 })
	c, turn := <-service.ready, 0
	service.conn = c
	return shell, id, service, func(words string) {
		t.Helper()
		turn++
		for _, frame := range []string{
			fmt.Sprintf(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"said-%d","transcript":%q}`, turn, words),
			fmt.Sprintf(`{"type":"response.function_call_arguments.done","call_id":"call-%d","name":"ask_agent","arguments":"{}"}`, turn),
		} {
			if err := c.Write(t.Context(), websocket.MessageText, []byte(frame)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func typeToAgent(t *testing.T, m *App, words string) {
	t.Helper()
	m.setFocusInput()
	m.composer.input.SetInput(words)
	_, send := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, m, send)
}

// The person asks and the agent works on for a long time. Each whole message
// is spoken at once, and once, also in a turn that starts after the answer.
func TestVoiceSaysWhatTheAgentWritesWhileItWorks(t *testing.T) {
	work := providersim.NewGate()
	defer work.Release()
	var calls atomic.Int32
	shell, id, service, say := liveCall(t, t.TempDir(), func(providersim.Request) providersim.Turn {
		switch calls.Add(1) {
		case 1:
			return simulatedTool("observe", "list_directory", map[string]string{"path": "."}).WithText("Yes, I found the cause.")
		case 2:
			return simulatedAnswer("The fix is ready.").WithGate(work)
		default:
			return simulatedAnswer("All tests pass now.")
		}
	})
	m := shell.app
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	say("Why does it fail? Fix it.")
	until(func() bool { return len(service.with("Yes, I found the cause.")) > 0 })
	if !m.ws.AgentMgr().Node(id).IsActive() || !m.voice.waiting {
		t.Fatal("the work ended before the person heard about it")
	}
	if strings.Contains(service.with("Yes, I found the cause.")[0], "function_call_output") {
		t.Error("a message of running work closed the request")
	}
	work.Release()
	until(func() bool { return len(service.with("The fix is ready.")) > 0 && !m.voice.waiting })
	if last := service.with("The fix is ready.")[0]; !strings.Contains(last, `"call_id":"call-1"`) {
		t.Errorf("the result did not answer the request: %s", last)
	}
	until(func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
	typeToAgent(t, m, "And the tests?")
	until(func() bool { return len(service.with("All tests pass now.")) > 0 })
	for _, words := range []string{"Yes, I found the cause.", "The fix is ready.", "And the tests?", "All tests pass now."} {
		if got := service.with(words); len(got) != 1 {
			t.Errorf("%q was given to the voice %d times", words, len(got))
		}
	}
}

// A model can prepare its next step for a long time after a message. The person
// hears the message at once, also what the model still adds to it.
func TestVoiceDoesNotWaitForTheNextStep(t *testing.T) {
	step, end := providersim.NewGate(), providersim.NewGate()
	defer step.Release()
	defer end.Release()
	var calls atomic.Int32
	shell, id, service, say := liveCallOn(t, t.TempDir(), providersim.Responses, "openai-responses", func(providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			// The text item ends with the eighth event. The tool call follows.
			return simulatedTool("observe", "list_directory", map[string]string{"path": "."}).WithText("Yes, I found the cause.").WithGateAfter(8, step)
		}
		return simulatedAnswer("The fix is ready.").WithGateAfter(8, end)
	}, func(remoteJourneyShell) {})
	m := shell.app
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	say("Why does it fail? Fix it.")
	until(func() bool { return len(service.with("Yes, I found the cause.")) == 1 })
	if calls.Load() != 1 {
		t.Fatal("the person waited for the next step")
	}
	step.Release()
	until(func() bool { return len(service.with("The fix is ready.")) == 1 })
	if !m.ws.AgentMgr().Node(id).IsActive() {
		t.Fatal("the person waited for the end of the work")
	}
	end.Release()
	until(func() bool { return !m.ws.AgentMgr().Node(id).IsActive() && !m.voice.waiting })
	for _, words := range []string{"Yes, I found the cause.", "The fix is ready."} {
		if got := service.with(words); len(got) != 1 {
			t.Errorf("%q was given to the voice %d times", words, len(got))
		}
	}
	if lost := service.with("no reply to read"); len(lost) != 0 {
		t.Errorf("a false problem was spoken: %q", lost)
	}
}

// The person hangs up while the agent works and calls again. They hear the end
// of the work without a new question, and nothing that is in the chat already.
func TestNewCallTellsTheResultOfTheRunningWork(t *testing.T) {
	work := providersim.NewGate()
	defer work.Release()
	var calls atomic.Int32
	shell, id, service, say := liveCall(t, t.TempDir(), func(providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			return simulatedTool("observe", "list_directory", map[string]string{"path": "."}).WithText("Yes, I found the cause.")
		}
		return simulatedAnswer("The fix is ready.").WithGate(work)
	})
	m := shell.app
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	say("Why does it fail? Fix it.")
	until(func() bool { return len(service.with("Yes, I found the cause.")) == 1 && calls.Load() == 2 })
	m.stopVoice()
	until(func() bool { return m.voice.call == nil })
	service.mu.Lock()
	service.told = nil
	service.mu.Unlock()
	device := &voiceTestDevice{closed: make(chan struct{})}
	m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil }})
	m.setFocusInput()
	_, talk := m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl | tea.ModAlt})
	go func() {
		if msg := talk(); msg != nil {
			shell.fifo <- msg
		}
	}()
	until(func() bool { return m.voice.status.Ready.Engine != "" && len(service.ready) > 0 })
	if !m.ws.AgentMgr().Node(id).IsActive() {
		t.Fatal("the end of the call stopped the work")
	}
	work.Release()
	until(func() bool { return len(service.with("Speak this reply now")) > 0 })
	if got := service.with("Speak this reply now"); len(got) != 1 || !strings.Contains(got[0], "The fix is ready.") || strings.Contains(got[0], "I found the cause") {
		t.Errorf("the new call spoke %q", got)
	}
}

// What the agent wrote before it had the person's last words can be out of
// date. The voice must not take those words as an answer to it.
func TestVoiceKnowsWhatWasWrittenBeforeTheLastWords(t *testing.T) {
	step, answer := providersim.NewGate(), providersim.NewGate()
	defer step.Release()
	defer answer.Release()
	var calls atomic.Int32
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		if asksForStop(r) {
			return simulatedAnswer(`{"stop":false}`)
		}
		if calls.Add(1) == 1 {
			return simulatedTool("observe", "list_directory", map[string]string{"path": "."}).WithText("I look at the search first.").WithGateAfter(chatFirstTextEvents, step)
		}
		return simulatedAnswer("I fix the rename now.").WithGate(answer)
	})
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	say("The search is wrong.")
	until(func() bool { return calls.Load() == 1 && !shell.app.voice.pending })
	say("The rename is worse. Take that one first.")
	until(func() bool { return shell.app.voice.submission == 2 && shell.app.voice.older != "" })
	step.Release()
	// A fast answer goes to the voice together with the old words.
	until(func() bool { return len(service.with("I look at the search first.")) == 1 })
	answer.Release()
	until(func() bool {
		return len(service.with("I fix the rename now.")) == 1 && !shell.app.ws.AgentMgr().Node(id).IsActive()
	})
	if got := service.with("I look at the search first.")[0]; !strings.Contains(got, "before you heard") {
		t.Errorf("the voice did not know that these words are old: %s", got)
	}
	if got := service.with("I fix the rename now.")[0]; strings.Contains(got, "before you heard") {
		t.Errorf("the answer counts as old: %s", got)
	}
}

// The live model answers some words by itself. A stop or an approval in them
// still counts. A remark changes nothing, and the voice does not ask again.
func TestWordsThatTheVoiceAnswersStillCount(t *testing.T) {
	for _, c := range []struct {
		name, words string
		approval    bool
		stop        bool
		choice      string
		runs        string
	}{
		{name: "stop", words: "Wait, read nothing else. Only say cobalt.", stop: true},
		{name: "remark", words: "My cat walks over the keyboard."},
		{name: "yes", words: "Sure, that is fine.", approval: true, choice: "allow", runs: "ran"},
		{name: "remark while it asks", words: "My cat walks over the keyboard.", approval: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo ran >> count.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			work := providersim.NewGate()
			defer work.Release()
			var calls, stops, answers atomic.Int32
			shell, id, service, say := liveCall(t, root, func(r providersim.Request) providersim.Turn {
				if asksForStop(r) {
					stops.Add(1)
					return simulatedAnswer(fmt.Sprintf(`{"stop":%v}`, c.stop))
				}
				if turn, ok := readsAnswer(r, c.choice); ok {
					answers.Add(1)
					return turn
				}
				if c.approval && calls.Add(1) == 1 {
					return simulatedCalls(providersim.ToolCall{ID: "check", Name: "execute_command", Arguments: `{"command":"bash check.sh"}`})
				}
				if c.approval {
					return simulatedAnswer("The check ended.")
				}
				calls.Add(1)
				return simulatedAnswer("The fix is ready.").WithGate(work)
			})
			m := shell.app
			node := func() *agentstate.Node { return m.ws.AgentMgr().Node(id) }
			until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
			say("Do the work.")
			until(func() bool { return node().IsActive() && calls.Load() == 1 })
			if c.approval {
				until(func() bool { return len(m.agents.prompts) == 1 && len(service.with("I need your approval.")) == 1 })
			}
			service.answers(t, "aside", c.words, "Cobalt.")
			until(func() bool { return stops.Load() == 1 && (!c.approval || answers.Load() == 1) })
			switch {
			case c.stop:
				until(func() bool { return !node().IsActive() })
				settled := time.Now().Add(500 * time.Millisecond)
				until(func() bool { return time.Now().After(settled) && !m.voice.waiting })
				if wrong := service.with("no reply"); len(wrong) != 0 {
					t.Errorf("the voice misses a reply that the person stopped: %q", wrong)
				}
			case c.choice != "":
				until(func() bool { return len(m.agents.prompts) == 0 && !node().IsActive() })
			case c.approval:
				settled := time.Now().Add(500 * time.Millisecond)
				until(func() bool { return time.Now().After(settled) })
				if len(m.agents.prompts) != 1 || len(service.with("your approval")) != 1 {
					t.Error("a remark answered the request or made the voice ask again")
				}
			default:
				work.Release()
				until(func() bool { return len(service.with("The fix is ready.")) == 1 })
			}
			if want := int32(1); !c.approval && calls.Load() != want {
				t.Errorf("the words started %d turns", calls.Load())
			}
			data, _ := os.ReadFile(filepath.Join(root, "count.txt"))
			if got := strings.TrimSpace(string(data)); got != c.runs {
				t.Errorf("the command result is %q, want %q", got, c.runs)
			}
		})
	}
}

// "No changes" alone can sound like a stop. The next words explain it, so the
// late answer about the first words must not end the work.
func TestLaterWordsExplainTheEarlierOnes(t *testing.T) {
	const first, second = "Check the count.", "No changes."
	late, work := providersim.NewGate(), providersim.NewGate()
	defer late.Release()
	defer work.Release()
	var calls atomic.Int32
	var asked sync.Map
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		if !asksForStop(r) {
			calls.Add(1)
			return simulatedAnswer("Four files.").WithGate(work)
		}
		text := allText(r)
		if strings.Contains(text, "Tell me the number.") {
			asked.Store("later", text)
			return simulatedAnswer(`{"stop":false}`)
		}
		asked.Store("early", text)
		return simulatedAnswer(`{"stop":true}`).WithGate(late)
	})
	m := shell.app
	stored := func(key string) string { text, _ := asked.Load(key); s, _ := text.(string); return s }
	lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
	say(first)
	lab.until("the work", func() bool { return calls.Load() == 1 && m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending })
	service.answers(t, "aside", second, "Right.")
	lab.until("the first question", func() bool { return stored("early") != "" })
	service.answers(t, "aside-2", "Tell me the number.", "Sure.")
	lab.until("the second question", func() bool { return stored("later") != "" && m.voice.check.reading == 0 })
	late.Release()
	settled := time.Now().Add(300 * time.Millisecond)
	lab.until("the late answer", func() bool { return time.Now().After(settled) })
	if !m.ws.AgentMgr().Node(id).IsActive() {
		t.Error("the late answer about the first words ended the work")
	}
	if text := stored("early"); !strings.Contains(text, `"before":"`+first) {
		t.Errorf("the words before were missing: %s", text)
	}
	if text := stored("later"); !strings.Contains(text, `"said":"`+second+`\nTell me the number."`) || !strings.Contains(text, `"before":"`+first+`"`) {
		t.Errorf("the second question was %s", text)
	}
	work.Release()
	lab.until("the answer", func() bool { return len(service.with("Four files.")) == 1 })
}

// A stop can come while the request before it is still checked. That request
// then reaches the agent as stopped work, not as new work.
func TestStopTakesTheRequestBeforeIt(t *testing.T) {
	late, work := providersim.NewGate(), providersim.NewGate()
	defer late.Release()
	defer work.Release()
	var calls, stops atomic.Int32
	var last atomic.Value
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		switch {
		case !asksForStop(r) && calls.Add(1) == 1:
			return simulatedAnswer("Four files.").WithGate(work)
		case !asksForStop(r):
			last.Store(allText(r))
			return simulatedAnswer("Nothing changed.")
		case stops.Add(1) == 1:
			return simulatedAnswer(`{"stop":false}`).WithGate(late)
		}
		return simulatedAnswer(`{"stop":true}`)
	})
	m := shell.app
	lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
	say("Check the count.")
	lab.until("the work", func() bool { return calls.Load() == 1 && m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending })
	say("Also rename the title.")
	lab.until("the first question", func() bool { return stops.Load() == 1 })
	service.answers(t, "aside", "No, stop all of it.", "Okay.")
	lab.until("the stop", func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
	late.Release()
	lab.until("the answer", func() bool { return len(service.with("Nothing changed.")) == 1 })
	if text, _ := last.Load().(string); strings.Count(text, "Also rename the title.") != 1 || !strings.Contains(text, "stopped your work") {
		t.Errorf("the agent got %q", text)
	}
}

// readsAnswer replies to a request that asks what the person's words mean.
func readsAnswer(r providersim.Request, choice string) (providersim.Turn, bool) {
	var all strings.Builder
	for _, message := range r.Messages {
		all.WriteString(simulatedText(message.Parts))
	}
	if !strings.Contains(all.String(), `"choices":[{"id":"allow"`) {
		return providersim.Turn{}, false
	}
	return simulatedAnswer(fmt.Sprintf(`{"choice":%q}`, choice)), true
}

// The voice asks for the approval, and the person's spoken yes or no decides
// it. All their words reach the agent once, also when the call ends first.
func TestVoiceApprovesAndDeniesPermission(t *testing.T) {
	for _, c := range []struct {
		name, choice string
		hangUp       bool
		runs         string
	}{
		{name: "yes", choice: "allow", runs: "ran"},
		{name: "no", choice: "deny"},
		{name: "unclear, then the screen", choice: "", runs: "ran"},
		{name: "unclear, then the call ends", choice: "", hangUp: true, runs: "ran"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo ran >> count.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			ran := func() string {
				data, _ := os.ReadFile(filepath.Join(root, "count.txt"))
				return strings.TrimSpace(string(data))
			}
			const words = "Hmm. Fine, and then look at the heading."
			var calls, heard atomic.Int32
			shell, id, service, say := liveCall(t, root, func(r providersim.Request) providersim.Turn {
				if asksForStop(r) {
					return simulatedAnswer(`{"stop":false}`)
				}
				if turn, ok := readsAnswer(r, c.choice); ok {
					return turn
				}
				if calls.Add(1) == 1 {
					return simulatedCalls(providersim.ToolCall{ID: "check", Name: "execute_command", Arguments: `{"command":"bash check.sh"}`})
				}
				var all strings.Builder
				for _, message := range r.Messages {
					all.WriteString(simulatedText(message.Parts))
				}
				if n := strings.Count(all.String(), words); n > 0 {
					heard.Store(int32(n))
					return simulatedAnswer("I looked at the heading.")
				}
				return simulatedAnswer("The check ended.")
			})
			m := shell.app
			until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
			say("Run the check.")
			until(func() bool { return len(m.agents.prompts) == 1 && len(service.with("I need your approval.")) == 1 })
			if asked := service.with("I need your approval.")[0]; !strings.Contains(asked, "bash check.sh") {
				t.Errorf("the voice did not say what it wants to do: %s", asked)
			}
			say(words)
			if c.choice == "" {
				until(func() bool { return len(service.with("after your answer")) == 1 })
				if len(m.agents.prompts) != 1 || ran() != "" {
					t.Fatal("words that are no answer decided the request")
				}
				if c.hangUp {
					m.stopVoice()
				}
				m.resolvePromptConfirmation(m.agents.prompts[0].confirmation, confirmation.ChoiceAllow)
			}
			until(func() bool {
				return heard.Load() > 0 && len(m.agents.prompts) == 0 && !m.ws.AgentMgr().Node(id).IsActive()
			})
			if heard.Load() != 1 || ran() != c.runs {
				t.Errorf("the agent got the words %d times and the command result is %q", heard.Load(), ran())
			}
			if !c.hangUp {
				until(func() bool { return len(service.with("I looked at the heading.")) == 1 && !m.voice.waiting })
			}
			if lost := service.with("could not"); len(lost) != 0 {
				t.Errorf("a false problem was spoken: %q", lost)
			}
		})
	}
}

// Words that waited for a new connection reach the agent. They answer a request
// for permission only when the person said them after it.
func TestVoiceAnswersOnlyLaterRequests(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(strconv.FormatBool(before), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo ran >> count.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			const words = "Yes, that one is right."
			var calls, read, heard atomic.Int32
			shell, _, service, say := liveCall(t, root, func(r providersim.Request) providersim.Turn {
				if asksForStop(r) {
					return simulatedAnswer(`{"stop":false}`)
				}
				if turn, ok := readsAnswer(r, "allow"); ok {
					read.Add(1)
					return turn
				}
				if calls.Add(1) == 1 {
					return simulatedCalls(providersim.ToolCall{ID: "check", Name: "execute_command", Arguments: `{"command":"bash check.sh"}`})
				}
				for _, message := range r.Messages {
					if strings.Contains(simulatedText(message.Parts), words) {
						heard.Store(1)
					}
				}
				return simulatedAnswer("The check ended.")
			})
			m := shell.app
			until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
			say("Run the check.")
			until(func() bool { return len(m.agents.prompts) == 1 && len(service.with("I need your approval.")) == 1 })
			ago := time.Since(m.voice.askedAt)
			if before {
				ago += time.Minute
			}
			runAppCommand(t, m, m.applyVoiceSpoke(voiceSpokeMsg{seq: m.voice.seq, spoken: voicecall.Spoken{Text: words, Ago: ago}}))
			if before {
				if read.Load() != 0 || len(m.agents.prompts) != 1 {
					t.Fatal("words from before the request answered it")
				}
				m.resolvePromptConfirmation(m.agents.prompts[0].confirmation, confirmation.ChoiceAllow)
			}
			until(func() bool { return len(m.agents.prompts) == 0 && heard.Load() == 1 })
			if want := int32(1); !before && read.Load() != want {
				t.Fatalf("read %d answers", read.Load())
			}
		})
	}
}

// A spoken stop also ends work that waits for an approval, whichever of the two
// readings of the words ends first. The command does not run, and the agent
// gets the words once, in a new turn.
func TestVoiceStopsWorkThatWaitsForApproval(t *testing.T) {
	for _, refusedFirst := range []bool{true, false} {
		t.Run(strconv.FormatBool(refusedFirst), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo ran >> count.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			const words = "Whoa, hands off everything for a moment."
			answer, stop, work := providersim.NewGate(), providersim.NewGate(), providersim.NewGate()
			defer answer.Release()
			defer stop.Release()
			defer work.Release()
			var calls atomic.Int32
			var last atomic.Value
			shell, id, service, say := liveCall(t, root, func(r providersim.Request) providersim.Turn {
				if asksForStop(r) {
					if !strings.Contains(allText(r), "bash check.sh") {
						t.Error("the reading does not know the request that waits")
					}
					return simulatedAnswer(`{"stop":true}`).WithGate(stop)
				}
				if turn, ok := readsAnswer(r, "deny"); ok {
					return turn.WithGate(answer)
				}
				if all := allText(r); strings.Contains(all, words) {
					last.Store(all)
					return simulatedAnswer("I changed nothing.")
				}
				if calls.Add(1) == 1 {
					return simulatedTool("check", "execute_command", map[string]string{"command": "bash check.sh"})
				}
				return simulatedAnswer("I try another way.").WithGate(work)
			})
			m := shell.app
			lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
			say("Run the check.")
			lab.until("the request", func() bool { return len(m.agents.prompts) == 1 && len(service.with("I need your approval.")) == 1 })
			say(words)
			if refusedFirst {
				answer.Release()
				lab.until("the work after the refusal", func() bool { return calls.Load() == 2 })
			}
			stop.Release()
			lab.until("the answer", func() bool {
				return len(service.with("I changed nothing.")) == 1 && len(m.agents.prompts) == 0 && !m.ws.AgentMgr().Node(id).IsActive() && !m.voice.waiting
			})
			answer.Release()
			if _, err := os.Stat(filepath.Join(root, "count.txt")); err == nil {
				t.Error("the command ran after the stop")
			}
			if text, _ := last.Load().(string); strings.Count(text, words) != 1 || !strings.Contains(text, "stopped your work") {
				t.Errorf("the agent got %q", text)
			}
			if wrong := service.with("I try another way."); len(wrong) != 0 {
				t.Errorf("stopped work was spoken: %q", wrong)
			}
		})
	}
}

// The agent asks a question with options and the person answers in their own
// words.
func TestVoiceAnswersTheQuestionOfTheAgent(t *testing.T) {
	var calls atomic.Int32
	var result atomic.Value
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		var all strings.Builder
		for _, message := range r.Messages {
			all.WriteString(simulatedText(message.Parts))
		}
		if asksForStop(r) {
			return simulatedAnswer(`{"stop":false}`)
		}
		if strings.Contains(all.String(), `"items":[{"question":"Which name?"`) {
			return simulatedAnswer(`{"items":["Do not disturb"]}`)
		}
		if calls.Add(1) == 1 {
			return simulatedCalls(providersim.ToolCall{ID: "ask", Name: "question", Arguments: `{"questions":[{"question":"Which name?","header":"Name","options":["Quiet hours","Do not disturb"]}]}`})
		}
		if !strings.Contains(all.String(), "> Which name?") {
			return simulatedAnswer("I go on with the rest.")
		}
		result.Store(all.String())
		return simulatedAnswer("I use that name.")
	})
	m := shell.app
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	say("Add the setting.")
	until(func() bool { return len(m.agents.prompts) == 1 && len(service.with("Which name?")) == 1 })
	if asked := service.with("Which name?")[0]; !strings.Contains(asked, "Quiet hours; Do not disturb") {
		t.Errorf("the voice did not say the options: %s", asked)
	}
	say("Uh, the second one.")
	until(func() bool {
		return len(m.agents.prompts) == 0 && len(service.with("I use that name.")) == 1 && !m.ws.AgentMgr().Node(id).IsActive()
	})
	if text, _ := result.Load().(string); !strings.Contains(text, "Which name?") || !strings.Contains(text, "Do not disturb") {
		t.Errorf("the agent did not get the answer: %q", text)
	}
}

// allText is every text of a request.
func allText(r providersim.Request) string {
	var all strings.Builder
	for _, message := range r.Messages {
		all.WriteString(simulatedText(message.Parts))
	}
	return all.String()
}

// The person says yes and corrects it before the first word is read. Only the
// correction decides, whichever reading ends first, and the agent gets both.
func TestVoiceTakesTheCorrectionOfAnAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo ran >> count.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const yes, no = "Yes, do it.", "Oh wait, leave that one."
	first, second := providersim.NewGate(), providersim.NewGate()
	defer first.Release()
	defer second.Release()
	var calls atomic.Int32
	var last atomic.Value
	shell, id, service, say := liveCall(t, root, func(r providersim.Request) providersim.Turn {
		all := allText(r)
		if asksForStop(r) {
			return simulatedAnswer(`{"stop":false}`)
		}
		if strings.Contains(all, `"choices":[{"id":"allow"`) {
			if !strings.Contains(all, no) {
				return simulatedAnswer(`{"choice":"allow"}`).WithGate(first)
			}
			if !strings.Contains(all, yes) {
				t.Error("the correction was read without the words before it")
			}
			return simulatedAnswer(`{"choice":"deny"}`).WithGate(second)
		}
		if calls.Add(1) == 1 {
			return simulatedTool("check", "execute_command", map[string]string{"command": "bash check.sh"})
		}
		last.Store(all)
		return simulatedAnswer("I left it.")
	})
	m := shell.app
	// Both readings stay open, so the commands must not hold the pump.
	lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
	say("Run the check.")
	lab.until("the request", func() bool { return len(m.agents.prompts) == 1 && len(service.with("I need your approval.")) == 1 })
	say(yes)
	lab.until("the first reading", func() bool { return m.voice.readings == 1 })
	say(no)
	lab.until("the second reading", func() bool { return m.voice.readings == 2 })
	first.Release()
	for settled := time.Now().Add(300 * time.Millisecond); time.Now().Before(settled); {
		lab.until("a quiet moment", func() bool { return len(shell.fifo) == 0 })
		if len(m.agents.prompts) != 1 {
			t.Fatal("the first word decided, and the person had corrected it")
		}
		time.Sleep(time.Millisecond)
	}
	second.Release()
	lab.until("the refusal", func() bool { return len(m.agents.prompts) == 0 && !m.ws.AgentMgr().Node(id).IsActive() })
	if _, err := os.Stat(filepath.Join(root, "count.txt")); err == nil {
		t.Error("the refused command ran")
	}
	text, _ := last.Load().(string)
	if strings.Count(text, yes) != 1 || strings.Count(text, no) != 1 {
		t.Errorf("the agent did not get both sentences once: %q", text)
	}
}

// Another agent works while the person talks with theirs. The one voice on the
// call tells its request with its name, the spoken yes decides it, and what that
// agent wants to say reaches the person through the same voice.
func TestOneVoiceSpeaksForAnotherAgent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const words, answer = "Yes, it can do that.", "Tell it the blue one."
	start := providersim.NewGate()
	defer start.Release()
	var other string
	var steps atomic.Int32
	var toldAgent, result atomic.Value
	shell, id, service, say := liveCallAfter(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		all := allText(r)
		switch {
		case strings.Contains(all, `"choices":[{"id":"allow"`):
			return simulatedAnswer(`{"choice":"allow"}`)
		case strings.Contains(all, "Paint the button."):
			if steps.Add(1) == 1 {
				return simulatedTool("say", "crude_control", map[string]any{"command": "voice.say", "arguments": map[string]string{"text": "Which color do you want?"}}).WithGate(start)
			}
			result.Store(all)
			return simulatedAnswer("I wait for the color.")
		default:
			toldAgent.Store(all)
			return simulatedAnswer("Okay.")
		}
	}, func(shell remoteJourneyShell) {
		other = remoteJourneyCreate(t, shell)
		shell.app.ws.(shellport.ShellControl).StartShellControl()
		typeToAgent(t, shell.app, "Paint the button.")
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.ws.AgentMgr().Node(other).IsActive() })
	})
	m := shell.app
	until := func(fn func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{shell}, fn) }
	name := m.ws.AgentMgr().Node(other).Label
	if name == "" || other == id {
		t.Fatalf("no second agent: %q", name)
	}
	start.Release()
	until(func() bool { return len(service.with(name+" needs your approval.")) == 1 })
	say(words)
	until(func() bool {
		return len(service.with(name+" asks me to tell you: Which color do you want?")) == 1 && result.Load() != nil
	})
	if text := result.Load().(string); !strings.Contains(text, "in_conversation") {
		t.Errorf("the other agent does not know that the voice told it: %q", text)
	}
	until(func() bool { return !m.voice.waiting && !m.ws.AgentMgr().Node(id).IsActive() })
	say(answer)
	until(func() bool { text, _ := toldAgent.Load().(string); return strings.Contains(text, answer) })
	text := toldAgent.Load().(string)
	if strings.Count(text, words) != 1 || strings.Count(text, answer) != 1 || strings.Count(text, "Which color do you want?") != 1 || !strings.Contains(text, other) {
		t.Errorf("the agent on the call cannot send the answer back: %q", text)
	}
	if m.voice.call == nil || m.voice.agentID != id {
		t.Error("the call moved to the other agent")
	}
}

// asksForStop is the question if spoken words stop the running work.
func asksForStop(r providersim.Request) bool { return strings.Contains(allText(r), `"work":`) }

// asksForGoodbye tells the reading that finds the end of a call.
func asksForGoodbye(r providersim.Request) bool {
	return strings.Contains(allText(r), `"leaving":true`)
}

// asksForNeedlessWork is the question if words that the live model handed over
// need the agent.
func asksForNeedlessWork(r providersim.Request) bool {
	return strings.Contains(allText(r), `"handed":true`)
}

// asksForMissedWork is the question if words that the live model answered need
// the agent.
func asksForMissedWork(r providersim.Request) bool {
	return strings.Contains(allText(r), `"missed":true`)
}

// smallTalk are words that the live model must answer itself.
const smallTalk = "What is nine times seventeen?"

// The live model hands a sum or a goodbye to the agent. That starts no work and
// does not disturb work that runs. Words that it insists on reach the agent.
func TestSmallTalkThatTheVoiceHandsOverStartsNoWork(t *testing.T) {
	for _, works := range []bool{false, true} {
		t.Run(fmt.Sprintf("works=%t", works), func(t *testing.T) {
			step := providersim.NewGate()
			defer step.Release()
			var got atomic.Int32
			shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
				if asksForStop(r) {
					return simulatedAnswer(`{"stop":false}`)
				}
				if strings.Contains(allText(r), smallTalk) {
					got.Add(1)
				}
				if strings.Contains(allText(r), "Fix the title.") && got.Load() == 0 {
					return simulatedAnswer("The title is right now.").WithGate(step)
				}
				return simulatedAnswer("It is one hundred fifty-three.")
			})
			m := shell.app
			lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
			if works {
				say("Fix the title.")
				lab.until("the running work", func() bool { return m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending })
			}
			say(smallTalk)
			lab.until("the words back at the voice", func() bool { return len(service.with("These words need no work")) == 1 })
			lab.until("the exchange in the chat", func() bool { return strings.Contains(chatText(m, id), smallTalk) })
			if active := m.ws.AgentMgr().Node(id).IsActive(); active != works || got.Load() != 0 {
				t.Errorf("active=%t, the agent got the words %d times", active, got.Load())
			}
			step.Release()
			if works {
				lab.until("the result of the work", func() bool { return len(service.with("The title is right now.")) == 1 })
			}
			lab.until("the end of the work", func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
			say(smallTalk)
			lab.until("the agent's answer", func() bool { return got.Load() > 0 && len(service.with("one hundred fifty-three")) == 1 })
			if n := len(service.with("These words need no work")); n != 1 {
				t.Errorf("the voice got the words back %d times", n)
			}
		})
	}
}

// missedWork are words that need the agent, whoever answers them.
const missedWork = "I paste two files and one is gone."

// The live model explains a problem from general knowledge instead of asking
// the agent. The agent gets the words, once, and the person hears that it looks
// into them. Small talk starts nothing.
func TestAgentGetsTheWorkThatTheVoiceMissed(t *testing.T) {
	for _, c := range []struct {
		name, words      string
		works, handsOver bool
		speaks, newer    bool
		speaksOn         bool
	}{
		{name: "idle", words: missedWork},
		{name: "during work", words: missedWork, works: true},
		{name: "handed over later", words: missedWork, handsOver: true},
		{name: "while the voice still answers", words: missedWork, speaks: true},
		{name: "after a newer request", words: missedWork, newer: true},
		{name: "while they speak on", words: missedWork, speaksOn: true},
		{name: "in a gap of the network", words: "I paste"}, // the recording has the rest
		{name: "small talk", words: "My cat walks over the keyboard."},
	} {
		t.Run(c.name, func(t *testing.T) {
			step := providersim.NewGate()
			defer step.Release()
			var got atomic.Int32
			var last atomic.Value
			shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
				text := allText(r)
				if asksForStop(r) {
					return simulatedAnswer(`{"stop":false}`)
				}
				if strings.Contains(text, "did not check anything") {
					got.Add(1)
					last.Store(text)
					return simulatedAnswer("The second file replaced the first one. I repaired it.")
				}
				return simulatedTool("observe", "list_directory", map[string]string{"path": "."}).WithGate(step)
			})
			m := shell.app
			lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
			if c.works {
				say("Fix the title.")
				lab.until("the running work", func() bool { return m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending })
			}
			const answer = "One of them replaced the other."
			switch {
			case c.speaks:
				// The work begins at once, not after a long answer.
				service.begins(t, "aside", c.words, "One of them")
				lab.until("the work beside the answer", func() bool { return got.Load() == 1 })
				if strings.Contains(chatText(m, id), answer) {
					t.Error("the work waited for the end of the answer")
				}
				service.ends(t, answer)
			case c.newer:
				reading := providersim.NewGate()
				defer reading.Release()
				service.reads.Store(reading)
				service.answers(t, "aside", c.words, answer)
				lab.until("the check of the words", func() bool { return m.voice.check != nil && m.voice.check.aside })
				say("Make the title bold.")
				lab.until("the newer work", func() bool { return m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending })
				reading.Release()
				lab.until("the note about the words", func() bool { return strings.Contains(chatText(m, id), "The agent looks into this now.") })
			case c.speaksOn:
				reading := providersim.NewGate()
				defer reading.Release()
				service.reads.Store(reading)
				service.answers(t, "aside", c.words, answer)
				lab.until("the answer in the chat", func() bool { return strings.Contains(chatText(m, id), answer) })
				service.hears(t, "more", "No, wait")
				lab.until("the newer words", func() bool { return m.voice.status.Heard == "No, wait" })
				reading.Release()
			default:
				lab.until("the sound", service.speaks(2*time.Second))
				service.answers(t, "aside", c.words, answer)
			}
			if c.name == "small talk" {
				lab.until("the check of the words", func() bool { return m.voice.check != nil && lab.open.Load() == 0 })
				settled := time.Now().Add(300 * time.Millisecond)
				lab.until("the silence", func() bool { return time.Now().After(settled) })
				if m.ws.AgentMgr().Node(id).IsActive() || got.Load() != 0 || len(service.with("I look into")) != 0 {
					t.Error("small talk started work")
				}
				return
			}
			if !c.newer && !c.speaksOn { // else the person heard already that the agent works, or says more
				lab.until("the promise", func() bool { return len(service.with("I look into the paste.")) == 1 })
			}
			if c.handsOver {
				if err := service.conn.Write(t.Context(), websocket.MessageText, []byte(`{"type":"response.function_call_arguments.done","call_id":"call-late","name":"ask_agent","arguments":"{}"}`)); err != nil {
					t.Fatal(err)
				}
			}
			if c.speaksOn {
				lab.until("the work", func() bool { return got.Load() == 1 })
				service.answers(t, "more", "No, wait, it was one file.", "All right.")
			}
			step.Release()
			lab.until("the result", func() bool {
				return len(service.with("I repaired it.")) == 1 && !m.ws.AgentMgr().Node(id).IsActive()
			})
			if got.Load() != 1 {
				t.Errorf("the agent worked on the words %d times", got.Load())
			}
			if c.speaksOn && len(service.with("I look into the paste.")) != 0 {
				t.Error("the voice answers old words after newer ones")
			}
			if text, _ := last.Load().(string); !strings.Contains(text, missedWork) {
				t.Errorf("the agent does not know the words: %q", text)
			}
			rows := 0
			for _, message := range m.ws.AgentMgr().Node(id).State.Messages.Messages() {
				if strings.Contains(message.Content, missedWork) {
					rows++
				}
			}
			if rows != 1 {
				t.Errorf("the chat has the words %d times", rows)
			}
			chat := chatText(m, id)
			said, note := strings.Index(chat, missedWork), strings.Index(chat, "The agent looks into this now.")
			if !strings.Contains(chat, answer) || note >= 0 && note < strings.Index(chat, answer) || said > strings.Index(chat, "I repaired it.") {
				t.Errorf("the chat is not in order:\n%s", chat)
			}
			if c.speaks && note >= 0 {
				t.Errorf("the chat has a note although it has the words as a request:\n%s", chat)
			}
		})
	}
}

// chatText is what the chat of an agent shows, in order.
func chatText(m *App, id string) string {
	var b strings.Builder
	for _, message := range m.ws.AgentMgr().Node(id).State.Messages.Messages() {
		fmt.Fprintln(&b, message.Content)
	}
	return b.String()
}

// The agent is in the middle of a long step. A spoken stop ends that step, so
// its command does not run, and the agent then answers the words. Other words
// reach the running work and do not end it.
func TestVoiceStopsTheWork(t *testing.T) {
	for name, stop := range map[string]bool{"stop": true, "stop while they still speak": true, "stop that the voice answers": true, "stop that the voice confirms": true, "other words": false} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo ran >> count.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			words := "Also look at the title."
			if stop {
				words = "Whoa, hands off for a moment. I must read this."
			}
			step, reading := providersim.NewGate(), providersim.NewGate()
			defer step.Release()
			defer reading.Release()
			if !strings.Contains(name, "confirms") {
				reading.Release()
			}
			var calls atomic.Int32
			var last atomic.Value
			shell, id, service, say := liveCall(t, root, func(r providersim.Request) providersim.Turn {
				all := allText(r)
				switch {
				case asksForStop(r):
					return simulatedAnswer(fmt.Sprintf(`{"stop":%t}`, stop)).WithGate(reading)
				case calls.Add(1) == 1:
					return simulatedTool("check", "execute_command", map[string]string{"command": "bash check.sh"}).WithGate(step)
				}
				last.Store(all)
				return simulatedAnswer("This is my answer.")
			})
			m := shell.app
			m.ws.SetYoloForAgent(id, true)
			lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
			say("Run the check.")
			// The model can get the request before the shell hears of the turn.
			var generation uint64
			lab.until("the long step", func() bool {
				node := m.ws.AgentMgr().Node(id)
				generation = node.State.TurnIdentity.Generation
				return calls.Load() == 1 && node.IsActive() && generation != 0 && !m.voice.pending
			})
			if strings.Contains(name, "answers") {
				// The service keeps the final caption for the next turn, and says
				// "Okay" before the person was silent for long.
				service.hears(t, "said-2", "Whoa, hands off for a moment")
				lab.until("the words", func() bool { return strings.Contains(m.voice.status.Heard, "hands off") })
				service.sends(t, `{"type":"response.created"}`, `{"type":"response.output_audio_transcript.delta","item_id":"","delta":"Okay."}`)
				lab.until("the stop", func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
				service.ends(t, "Okay.")
			}
			if strings.Contains(name, "speak") {
				service.hears(t, "said-2", "Whoa, hands off for a moment. I must")
				lab.until("the stop", func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
				if calls.Load() != 1 {
					t.Fatal("an unfinished sentence started work")
				}
			}
			say(words)
			if strings.Contains(name, "confirms") {
				// It says so beside the hand-off, before Crude knows that it is a stop.
				lab.until("the hand-off", func() bool { return m.voice.check != nil && m.voice.check.input != nil && m.voice.check.said == words })
				service.sends(t, `{"type":"response.created"}`, `{"type":"response.output_audio_transcript.delta","item_id":"","delta":"Pausing now."}`)
				lab.until("the word", func() bool { return strings.Contains(m.voice.status.Said, "Pausing") })
				reading.Release()
				lab.until("the stop", func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
				service.ends(t, "Pausing now.")
			}
			if stop {
				lab.until("the new turn", func() bool { return calls.Load() == 2 })
			} else {
				lab.until("the receipt", func() bool { return !m.voice.pending && m.voice.submission == 2 })
				if now := m.ws.AgentMgr().Node(id).State.TurnIdentity.Generation; calls.Load() != 1 || now != generation {
					t.Fatalf("other words ended the work: %d requests, turn %d was %d", calls.Load(), now, generation)
				}
			}
			step.Release()
			lab.until("the answer", func() bool {
				return len(service.with("This is my answer.")) == 1 && !m.ws.AgentMgr().Node(id).IsActive() && !m.voice.waiting
			})
			_, err := os.Stat(filepath.Join(root, "count.txt"))
			if ran := err == nil; ran == stop {
				t.Errorf("the command of the step ran: %v", ran)
			}
			// The voice said "Okay" already in one of them.
			if told := len(service.with("I stopped.")) == 1; told != (stop && !strings.Contains(name, "answers") && !strings.Contains(name, "confirms")) {
				t.Errorf("the voice said that the work stopped: %v", told)
			}
			text, _ := last.Load().(string)
			if strings.Count(text, words) != 1 || strings.Contains(text, "stopped your work") != stop {
				t.Errorf("the agent got %q", text)
			}
			if wrong := append(service.with("no reply"), service.with("could not")...); len(wrong) != 0 {
				t.Errorf("a false problem was spoken: %q", wrong)
			}
		})
	}
}

// "No, not today, thank you" is for the phone. Only the words before it say so,
// and the service ends a turn at each breath.
func TestAPhoneTalkDoesNotStopTheWork(t *testing.T) {
	step := providersim.NewGate()
	defer step.Release()
	var calls atomic.Int32
	read := make(chan string, 8)
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		if text := allText(r); asksForStop(r) {
			if strings.Contains(text, "not today") {
				read <- text
			}
			return simulatedAnswer(fmt.Sprintf(`{"stop":%t}`, strings.Contains(text, "not today") && !strings.Contains(text, "this is him")))
		}
		if calls.Add(1) == 1 {
			return simulatedAnswer("The fix is ready.").WithGate(step)
		}
		return simulatedAnswer("I work on it.")
	})
	m := shell.app
	lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
	say("Fix the title.")
	lab.until("the long step", func() bool {
		return calls.Load() == 1 && m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending
	})
	for i, words := range []string{"Hello", "Yes, this is him"} {
		service.sends(t, fmt.Sprintf(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"phone-%d","transcript":%q}`, i, words))
		lab.until(words, func() bool { return m.voice.status.Heard == words && m.voice.status.HeardDone })
	}
	service.hears(t, "phone-3", ". No, not today. Thank you.")
	lab.until("the reading", func() bool { return len(read) == 1 && m.voice.check.reading == 0 })
	if question := <-read; !strings.Contains(question, `"before":"Fix the title.\nHello\nYes, this is him"`) {
		t.Errorf("the reader got %s", question)
	}
	if !m.ws.AgentMgr().Node(id).IsActive() {
		t.Error("words for the phone stopped the work")
	}
}

// "Hold on a second", and then silence: the service still waits for more, but
// the work waits at once. The next words decide together with the first ones,
// also when the live model answers them by itself.
func TestPauseStopsTheWorkUntilTheNextWords(t *testing.T) {
	const first = "Hold on a second"
	for name, words := range map[string]string{"go on": first + "  Okay, my phone. Go on.", "go on, handed over": first + "  Okay, my phone. Go on.", "wait": first + "  I must read this.", "no network": first + "  Okay, my phone. Go on.", "no network, handed over": first + "  Okay, my phone. Go on."} {
		t.Run(name, func(t *testing.T) {
			step := providersim.NewGate()
			defer step.Release()
			var calls, whole atomic.Int32
			var last atomic.Value
			// The agent and the chat get the words without the double spaces.
			one := func(text string) string { return strings.Join(strings.Fields(text), " ") }
			shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
				text := one(allText(r))
				if asksForStop(r) {
					all := strings.Contains(text, one(words))
					if all {
						whole.Add(1)
						if strings.Contains(name, "no network") {
							return simulatedAnswer("no JSON at all")
						}
					}
					return simulatedAnswer(fmt.Sprintf(`{"stop":%t}`, !strings.Contains(text, `"open":true`) && strings.Contains(text, first) && (!all || name == "wait")))
				}
				if calls.Add(1) == 1 {
					return simulatedAnswer("The fix is ready.").WithGate(step)
				}
				last.Store(text)
				return simulatedAnswer("I work on it again.")
			})
			m := shell.app
			lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
			say("Fix the title.")
			lab.until("the long step", func() bool {
				return calls.Load() == 1 && m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending
			})
			service.hears(t, "said-2", first)
			lab.until("the first words", func() bool { return m.voice.status.Heard == first })
			if m.checkPause(m.voice.worded.Add(voicePause/2)) != nil {
				t.Error("the words were read before the person was silent")
			}
			runAppCommand(t, m, m.checkPause(m.voice.worded.Add(voicePause)))
			lab.until("the stop", func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
			if strings.Contains(name, "handed over") {
				say(words)
			} else {
				service.answers(t, "said-2", words, "Sure.")
			}
			lab.until("the reading of all words", func() bool { return whole.Load() == 1 && m.voice.check.reading == 0 })
			if name == "wait" {
				settled := time.Now().Add(300 * time.Millisecond)
				lab.until("the silence", func() bool { return time.Now().After(settled) })
				if calls.Load() != 1 {
					t.Error("the work went on without a word for it")
				}
				return
			}
			lab.until("the work", func() bool { return len(service.with("I work on it again.")) == 1 })
			note := "Go on with the work now"
			if strings.Contains(name, "no network") {
				note = "could not check all of them" // the agent decides
			}
			if text, _ := last.Load().(string); !strings.Contains(text, one(words)) || !strings.Contains(text, note) || strings.Contains(text, "stopped your work") {
				t.Errorf("the agent got %q", text)
			}
			rows := 0
			for _, message := range m.ws.AgentMgr().Node(id).State.Messages.Messages() {
				if strings.Contains(message.Content, one(words)) {
					rows++
				}
			}
			if rows != 1 {
				t.Errorf("the chat has the words %d times", rows)
			}
			if told := service.with("I stopped."); len(told) != 0 {
				t.Error("the voice said that the work stopped")
			}
		})
	}
}

// "Bruno, down. Down. Good boy": the last words have no full stop, and the
// service waits for more. The small model reads each part once, not the
// finished sentences and all the words in turn until the person speaks again.
func TestWordsWithoutAnEndAreReadOnce(t *testing.T) {
	step := providersim.NewGate()
	defer step.Release()
	var calls, reads atomic.Int32
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		if asksForStop(r) {
			reads.Add(1)
			return simulatedAnswer(`{"stop":false}`)
		}
		calls.Add(1)
		return simulatedAnswer("The fix is ready.").WithGate(step)
	})
	m := shell.app
	lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
	say("Fix the title.")
	lab.until("the long step", func() bool {
		return calls.Load() == 1 && m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending
	})
	service.hears(t, "said-2", "Bruno, down. Down. Good boy")
	lab.until("the reading of the sentences", func() bool { return reads.Load() == 1 && m.voice.check.reading == 0 })
	for range 4 {
		runAppCommand(t, m, m.checkPause(m.voice.worded.Add(voicePause)))
		settled := time.Now().Add(100 * time.Millisecond)
		lab.until("the reading of all words", func() bool { return m.voice.check.reading == 0 && time.Now().After(settled) })
	}
	if n := reads.Load(); n != 2 {
		t.Errorf("the small model read the words %d times, want the sentences and then all of them", n)
	}
}

// "Okay, stop, stop, my soup is boiling over." The network is away at that
// moment: the small model gives no answer, and the speech service does not end
// the turn. The words are read again until there is an answer.
func TestAStopWithoutAnAnswerIsReadAgain(t *testing.T) {
	step := providersim.NewGate()
	defer step.Release()
	var calls, reads atomic.Int32
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		if asksForStop(r) {
			if reads.Add(1) < 3 {
				return simulatedAnswer("no JSON at all")
			}
			return simulatedAnswer(`{"stop":true}`)
		}
		calls.Add(1)
		return simulatedAnswer("The fix is ready.").WithGate(step)
	})
	m := shell.app
	lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
	say("Fix the title.")
	lab.until("the long step", func() bool {
		return calls.Load() == 1 && m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending
	})
	service.hears(t, "said-2", "Okay, stop, stop, my soup is boiling over")
	lab.until("the words", func() bool { return strings.HasPrefix(m.voice.status.Heard, "Okay") })
	for want := range int32(3) {
		heard := m.voice.worded
		time.Sleep(20 * time.Millisecond) // the clock of Windows moves in steps of 16 ms
		runAppCommand(t, m, m.checkPause(heard.Add(voicePause)))
		lab.until("a reading", func() bool { return reads.Load() == want+1 && m.voice.check.reading == 0 })
		if want < 2 && m.checkPause(heard.Add(voicePause)) != nil {
			t.Error("the words are read again without a pause")
		}
	}
	lab.until("the stop", func() bool { return !m.ws.AgentMgr().Node(id).IsActive() })
}

// The agent waits for a yes and cannot speak. The person asks what it is for
// and hears an answer, not the same question again. The agent does not answer
// it a second time.
func TestVoiceExplainsWhatItAsksFor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo ran >> count.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const question = "What is that one for?"
	var calls atomic.Int32
	var asked, last atomic.Value
	shell, id, service, say := liveCall(t, root, func(r providersim.Request) providersim.Turn {
		text := allText(r)
		switch {
		case asksForStop(r):
			return simulatedAnswer(`{"stop":false}`)
		case strings.Contains(text, `"choices":[{"id":"allow"`):
			if strings.Contains(text, "Sure, do it.") {
				return simulatedAnswer(`{"choice":"allow"}`)
			}
			asked.Store(text)
			return simulatedAnswer(`{"choice":"","reply":"It proves that the title is right."}`)
		case calls.Add(1) == 1:
			return simulatedTool("check", "execute_command", map[string]string{"command": "bash check.sh # " + strings.Repeat("a long command, ", 20) + "title.txt"}).WithText("Now I prove the title with a check.")
		}
		last.Store(text)
		return simulatedAnswer("The check ended.")
	})
	m := shell.app
	lab := &voiceAgentLab{t: t, shell: shell, app: m, id: id}
	say("Fix the title.")
	lab.until("the request", func() bool { return len(m.agents.prompts) == 1 && len(service.with("I need your approval.")) == 1 })
	say(question)
	lab.until("the explanation", func() bool { return len(service.with("It proves that the title is right.")) == 1 })
	if text, _ := asked.Load().(string); !strings.Contains(text, "Now I prove the title with a check.") || !strings.Contains(text, "title.txt") {
		t.Errorf("the small model does not know the work or the whole command: %s", text)
	}
	if len(m.agents.prompts) != 1 || len(service.with("I heard you")) != 0 {
		t.Error("the question answered the request or was put off")
	}
	say("Sure, do it.")
	lab.until("the end", func() bool { return len(service.with("The check ended.")) == 1 && !m.ws.AgentMgr().Node(id).IsActive() })
	if text, _ := last.Load().(string); strings.Count(text, question) != 1 || !strings.Contains(text, "your voice said: It proves that the title is right.") {
		t.Errorf("the agent got %q", text)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "count.txt")); strings.TrimSpace(string(data)) != "ran" {
		t.Errorf("the check ran %q", data)
	}
}
