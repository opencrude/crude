package viewmodel

import (
	"maps"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/internal/audiodevice"
	"crude/tui/hostterm"
	"crude/tui/voicecall"
	"crude/types/conversation"
	"crude/types/voicelink"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/eventbus"
)

// voiceButtonApp is a desktop window whose one account can talk.
func voiceButtonApp(t *testing.T) *App {
	t.Helper()
	m := newEditorPaintApp(t, t.TempDir())
	m.AddOrchestrator("owner")
	m.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), Sound: func(audiodevice.Mode) (audiodevice.Backend, error) {
		return nil, audiodevice.ErrUnavailable
	}})
	cfg := m.ws.AppDefaults()
	cfg.Accounts = map[string]provider.Account{"yek": {ID: "yek", Label: "Yek", ProviderID: "chatgpt"}}
	m.applyReadingSettings(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return m
}

// The composer has one button. In an empty composer it runs the conversation;
// a draft always makes it Send.
func TestComposerButtonRunsTheConversation(t *testing.T) {
	m := voiceButtonApp(t)
	call, err := voicecall.Start(t.Context(), silentHost{}, voicecall.Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse}})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	ready := voicelink.Ready{Engine: voicelink.EngineRelay, Account: "Yek", Speaks: true}
	talking := func(manual, turn bool, state, said string) voiceFeature {
		return voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner", call: call, manual: manual, replied: said != "", status: voicecall.Status{Ready: ready, State: state, Turn: turn, Said: said, Open: true}}
	}
	for _, c := range []struct {
		name          string
		voice         voiceFeature
		action, label string
		line          string
	}{
		{"idle", voiceFeature{}, voiceTalkAction, "Talk", ""},
		{"opening", voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner"}, voiceFooterAction, "End", "Connecting…"},
		{"hands-free", talking(false, true, voicelink.StateListening, ""), voiceFooterAction, "End", "Speak at any time"},
		{"hands-free reply", talking(false, true, voicelink.StateSpeaking, "All tests pass."), voiceFooterAction, "End", "All tests pass."},
		{"my turn", talking(true, true, voicelink.StateListening, ""), voiceTurnAction, "Send", "Your turn"},
		{"its reply", talking(true, false, voicelink.StateSpeaking, "Three files changed."), voiceTalkAction, "Talk", "Three files changed."},
	} {
		m.voice = c.voice
		m.composer.input.SetInput("")
		m.forceFrame()
		screen := m.View().RenderContent()
		if s := m.compactPrimary(); s.Action != c.action || s.Text != c.label {
			t.Errorf("%s: button %q %q, want %q %q", c.name, s.Text, s.Action, c.label, c.action)
		}
		if !strings.Contains(screen, c.label) || !strings.Contains(screen, c.line) {
			t.Errorf("%s: the composer does not show %q and %q", c.name, c.label, c.line)
		}
		if active := m.voice.activity != ""; active != m.voicePanelControls().End || active && strings.Contains(screen, "Stop voice") {
			t.Errorf("%s: controls %+v, or a second stop control in the footer", c.name, m.voicePanelControls())
		}
		m.composer.input.SetInput("typed")
		if s := m.compactPrimary(); s.Action != "phone.send" {
			t.Errorf("%s: a draft made the button %q", c.name, s.Action)
		}
	}
	m.voice = voiceFeature{}
	m.composer.input.SetInput("")
	m.chat.talkAvailable = false
	if s := m.compactPrimary(); s.Action != "" {
		t.Errorf("without a voice account the button runs %q", s.Action)
	}
}

// Enter is the send key, so it sends a spoken turn too. It must not open or
// close a microphone by accident.
func TestEnterSendsTheSpokenTurn(t *testing.T) {
	m := voiceButtonApp(t)
	call, err := voicecall.Start(t.Context(), silentHost{}, voicecall.Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse}})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	m.setFocusInput()
	enter := func(v voiceFeature) int {
		v.commands = &voiceCommands{wake: make(chan struct{}, 1)}
		m.voice = v
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		return len(v.commands.pending)
	}
	v := voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner", call: call, manual: true, status: voicecall.Status{Turn: true, Open: true}}
	if enter(v) != 1 {
		t.Error("Enter did not send the turn")
	}
	v.manual = false
	if enter(v) != 0 || m.voice.activity == "" {
		t.Error("Enter changed a hands-free conversation")
	}
	if enter(voiceFeature{}); m.voice.activity != "" {
		t.Error("Enter opened the microphone")
	}
}

// A person changes how turns work while they talk. The choice stays for the
// next conversation, and a reply in progress is still spoken.
func TestSwitchingTurnsKeepsTheConversation(t *testing.T) {
	m := voiceButtonApp(t)
	m.eventBus = eventbus.New()
	m.voice = voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner", manual: false, waiting: true, promptID: "p1", turn: 7,
		start: voicelink.Start{Activity: voicelink.ActivityConverse, AgentID: "owner"}, status: voicecall.Status{Ready: voicelink.Ready{Account: "Yek"}}}
	if cmd := m.switchVoiceTurns(); cmd == nil {
		t.Fatal("nothing opened")
	}
	v := m.voice
	if v.seq == 4 || !v.manual || !v.start.PushToTalk || v.agentID != "owner" || !v.waiting || v.promptID != "p1" || v.turn != 7 {
		t.Errorf("after the change: %+v", v)
	}
	m.stopVoice()
}

// Read aloud goes on with the next replies until the person stops it.
func TestReadAloudGoesOnUntilStopped(t *testing.T) {
	m := voiceButtonApp(t)
	m.eventBus = eventbus.New()
	node := m.ws.AgentMgr().Node("owner")
	for _, message := range []conversation.Message{
		{InternalID: "q1", Role: conversation.RoleUser, Content: "First?"},
		{InternalID: "a1", Role: conversation.RoleAssistant, Content: "One."},
		{InternalID: "q2", Role: conversation.RoleUser, Content: "Second?"},
		{InternalID: "a2", Role: conversation.RoleAssistant, Content: "Two."},
	} {
		node.State.Messages.AppendMessageIfAbsent(message)
	}
	m.syncAgentMessages("owner", true)
	m.View()
	ended := func() { // the voice reached the end of the reply
		t.Helper()
		m.applyVoiceStatus(voiceStatusMsg{seq: m.voice.seq, status: voicecall.Status{Activity: voicelink.ActivitySpeak, Ended: true}})
	}
	if m.toggleReadMessage("owner", "a1") == nil || m.voice.reading != "a1" {
		t.Fatalf("reading %q, want the selected reply", m.voice.reading)
	}
	if ended(); m.voice.reading != "a2" || m.voice.activity != voicelink.ActivitySpeak {
		t.Fatalf("after the first reply: reading %q", m.voice.reading)
	}
	// After the last reply it waits. The person sees that, and can stop it.
	ended()
	m.forceFrame()
	if m.voice.reading != "a2" || m.voice.activity != "" || !strings.Contains(m.View().RenderContent(), "Stop") {
		t.Fatalf("after the last reply: reading %q", m.voice.reading)
	}
	if m.followVoiceReply("owner", true); m.voice.activity != "" {
		t.Fatal("it read a reply again")
	}
	node.State.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: "a3", Role: conversation.RoleAssistant, Content: "Half", Incomplete: true})
	node.State.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: "a4", Role: conversation.RoleAssistant, Content: "Four."})
	m.syncAgentMessages("owner", true)
	m.View()
	if m.followVoiceReply("owner", true); m.voice.reading != "a4" || m.voice.activity != voicelink.ActivitySpeak {
		t.Fatalf("a later reply: reading %q, %q", m.voice.reading, m.voice.activity)
	}
	// Leaving the agent ends it for good.
	ended()
	m.AddOrchestrator("other")
	m.activateAgentWindowTab("other")
	if m.activeAgentTabID() == "owner" || m.voice.reading != "" {
		t.Fatalf("in the tab of %q it still reads %q", m.activeAgentTabID(), m.voice.reading)
	}
	m.activateAgentWindowTab("owner")
	if m.followVoiceReply("owner", false); m.voice.running() {
		t.Fatal("it started again without the person")
	}
	m.toggleReadMessage("owner", "a1")
	if m.toggleReadMessage("owner", "a1"); m.voice.activity != "" || m.voice.reading != "" {
		t.Fatal("the second selection did not stop the voice")
	}
}

// The reported defect: Read aloud waited for a second message before it read a
// new one, because the agent still worked. A sent message is read at once; text
// that still arrives is not.
func TestReadAloudReadsAProgressMessageWhileTheAgentWorks(t *testing.T) {
	m := voiceButtonApp(t)
	m.eventBus = eventbus.New()
	state := m.ws.AgentMgr().Node("owner").State
	state.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: "a1", Role: conversation.RoleAssistant, Content: "One."})
	reply := func(event, id, text string, facts map[string]any) {
		t.Helper()
		data := map[string]any{"internal_id": id, "tool_id": id, "name": "reply", "content": text}
		maps.Copy(data, facts)
		state.ApplyEvent(agentstate.Event{Type: event, AgentID: "owner", Data: data})
		m.syncAgentMessages("owner", true)
		m.View()
		m.followVoiceReply("owner", false)
	}
	m.syncAgentMessages("owner", true)
	m.View()
	if m.toggleReadMessage("owner", "a1") == nil {
		t.Fatal("the first message was not read")
	}
	state.Running = true
	ended := func() {
		m.applyVoiceStatus(voiceStatusMsg{seq: m.voice.seq, status: voicecall.Status{Activity: voicelink.ActivitySpeak, Ended: true}})
	}
	reads := func(step, want string) {
		t.Helper()
		if !state.IsActive() || m.voice.reading != want || m.voice.activity != voicelink.ActivitySpeak {
			t.Fatalf("%s: active %v, reading %q, activity %q; want %q", step, state.IsActive(), m.voice.reading, m.voice.activity, want)
		}
	}
	waits := func(step, last string) {
		t.Helper()
		if m.voice.reading != last || m.voice.activity != "" {
			t.Fatalf("%s: reading %q, activity %q; want to wait after %q", step, m.voice.reading, m.voice.activity, last)
		}
	}
	ended()
	reply("tool_call_streaming", "two", "Two is", nil)
	waits("half a message", "a1")
	// Its text closed. The calls after it still arrive, and it did not run.
	reply("tool_call_streaming", "two", "Two is done.", map[string]any{"complete": true})
	reads("a whole message", "reply:two")
	ended()
	// The network drops in the middle of the next message. The one after the
	// reconnection is read; the broken one is not.
	stopped := map[string]any{"error": "true", "interrupted": true, "result": "stopped"}
	reply("tool_call_streaming", "broken", "Three is", nil)
	reply("tool_result", "broken", "", stopped)
	waits("a broken message", "reply:two")
	reply("tool_call_streaming", "four", "Four is done.", map[string]any{"complete": true})
	reply("tool_result", "four", "", stopped)
	reads("a whole message before the network dropped", "reply:four")
	ended()
	// Ordinary text ends when the command after it starts, also when the
	// command is cancelled.
	state.ApplyEvent(agentstate.Event{Type: "stream_token", AgentID: "owner", Data: "Five is done."})
	m.syncAgentMessages("owner", true)
	m.View()
	m.followVoiceReply("owner", false)
	waits("text that arrives", "reply:four")
	state.ApplyEvent(agentstate.Event{Type: "tool_call_streaming", AgentID: "owner", Data: map[string]any{"internal_id": "run", "tool_id": "run", "name": "execute_command", "command": "go test"}})
	state.ApplyEvent(agentstate.Event{Type: "tool_result", AgentID: "owner", Data: map[string]any{"internal_id": "run", "tool_id": "run", "name": "execute_command", "error": "true", "interrupted": true, "result": "stopped"}})
	m.syncAgentMessages("owner", true)
	m.View()
	m.followVoiceReply("owner", false)
	five, _ := m.activeMsgList().LastReply()
	reads("text before a cancelled command", five)
	m.stopVoice()
}

// At every size the person can send the turn, and can end the conversation
// without a turn.
func TestVoiceControlsStayAtEverySize(t *testing.T) {
	m := voiceButtonApp(t)
	call, err := voicecall.Start(t.Context(), silentHost{}, voicecall.Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse}})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	for _, size := range [][2]int{{160, 40}, {120, 26}, {80, 24}, {60, 26}, {48, 26}, {38, 26}, {120, 9}} {
		for _, manual := range []bool{false, true} {
			for _, turn := range []bool{false, true} {
				m.voice = voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner", call: call, manual: manual,
					status: voicecall.Status{Ready: voicelink.Ready{Engine: voicelink.EngineRelay, Account: "Yek", Speaks: true}, State: voicelink.StateListening, Turn: turn || !manual, Open: true}}
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				m.forceFrame()
				m.View()
				m.forceFrame()
				screen := m.View().RenderContent()
				end := strings.Contains(screen, "End") || strings.Contains(screen, "Stop")
				next := !manual || turn && (strings.Contains(screen, "Send") || strings.Contains(screen, "End turn")) || !turn && strings.Contains(screen, "Talk")
				if !end || !next {
					t.Errorf("%dx%d manual %v turn %v: end %v, next %v\n%s", size[0], size[1], manual, turn, end, next, screen)
				}
			}
		}
	}
}

// The change of mode does not lose a prompt on its way to the agent, and does
// not say a sentence twice.
func TestSwitchingTurnsKeepsThePromptAndTheRestOfTheReply(t *testing.T) {
	m := voiceButtonApp(t)
	m.eventBus = eventbus.New()
	relay := voicelink.Ready{Engine: voicelink.EngineRelay, Account: "Yek", Speaks: true}
	m.voice = voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner", waiting: true, pending: true, submission: 3, status: voicecall.Status{Ready: relay}}
	m.switchVoiceTurns()
	m.voiceAdmission(inputAdmissionMsg{agentID: "owner", voiceSubmission: 3, result: session.InputAdmissionResult{Status: workspace.InputAdmissionAccepted, Receipt: session.InputAdmissionReceipt{InputID: "p9", TurnGeneration: 5}}})
	if v := m.voice; v.pending || v.promptID != "p9" || v.turn != 5 || !v.waiting {
		t.Fatalf("the prompt was lost: %+v", v)
	}
	node := m.ws.AgentMgr().Node("owner")
	node.State.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: "u", Role: conversation.RoleUser, Content: "?", TurnGeneration: 5})
	const reply = "One is **done**. Two is next. Three waits."
	node.State.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: "a", Role: conversation.RoleAssistant, Content: reply, TurnGeneration: 5})
	old := voiceFeature{agentID: "owner", turn: 5, sent: len(reply), status: voicecall.Status{Ready: relay, State: voicelink.StateSpeaking, Said: "Two is next."}}
	if all, _ := node.State.Messages.AssistantText(5); all != reply {
		t.Fatalf("the turn's text is %q", all)
	}
	if at := m.voiceHeard(old); strings.TrimSpace(reply[at:]) != "Two is next. Three waits." {
		t.Errorf("the new call says %q", reply[at:])
	}
	m.stopVoice()
}

// On a phone the conversation shows the words, and a keyboard that leaves only
// a few rows leaves them to the composer and not to an old message.
func TestPhoneConversationKeepsWordsAndControls(t *testing.T) {
	m := voiceButtonApp(t)
	useFinger(t, m, true)
	call, err := voicecall.Start(t.Context(), silentHost{}, voicecall.Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse}})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	node := m.ws.AgentMgr().Node("owner")
	node.State.Messages.AppendMessageIfAbsent(conversation.Message{InternalID: "a", Role: conversation.RoleAssistant, Content: "An old reply."})
	m.syncAgentMessages("owner", true)
	screen := func(width, height int, draft string) string {
		m.voice = voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner", call: call, manual: true, replied: true,
			status: voicecall.Status{Ready: voicelink.Ready{Engine: voicelink.EngineRelay, Account: "Yek", Speaks: true}, State: voicelink.StateSpeaking, Said: "Three files changed.", Turn: true, Open: true}}
		m.composer.input.SetInput(draft)
		m.Update(tea.WindowSizeMsg{Width: width, Height: height})
		m.forceFrame()
		m.View()
		return m.View().RenderContent()
	}
	if got := screen(45, 34, ""); !strings.Contains(got, "files changed.") || !strings.Contains(got, "is speaking") {
		t.Errorf("a phone shows no words:\n%s", got)
	} else if !strings.ContainsFunc(got, func(r rune) bool { return r > 0x2800 && r <= 0x28ff }) {
		t.Errorf("a phone does not show the sound:\n%s", got)
	}
	m.Update(tea.WindowSizeMsg{Width: 94, Height: 14}) // on its side
	m.viewer.keyboard.SetShown(true)
	for _, height := range []int{1, 2, 3} {
		if got := screen(94, height, ""); !strings.Contains(got, "End") {
			t.Errorf("%d rows have no End:\n%s", height, got)
		}
		if got := screen(94, height, "my draft"); !strings.Contains(got, "my draft") || !strings.Contains(got, "End") {
			t.Errorf("%d rows hide the draft or End:\n%s", height, got)
		}
	}
	m.voice.status.Open = false
	if line := m.voiceLine("owner"); !strings.Contains(line.State, "microphone") {
		t.Errorf("before the microphone is open the panel says %q", line.State)
	}
}

// "What are you doing?" gets the true answer only when the live model knows
// the state of the work: from the start, and at once when it starts or ends.
func TestLiveVoiceKnowsWhetherWorkRuns(t *testing.T) {
	m := voiceButtonApp(t)
	call, err := voicecall.Start(t.Context(), silentHost{}, voicecall.Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse}})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	commands := &voiceCommands{wake: make(chan struct{}, 1)}
	m.voice = voiceFeature{seq: 4, activity: voicelink.ActivityConverse, agentID: "owner", call: call, commands: commands,
		status: voicecall.Status{Ready: voicelink.Ready{Engine: voicelink.EngineRealtime, Account: "Yek", Speaks: true}, Open: true}}
	state := m.ws.AgentMgr().Node("owner").State
	now := time.Now()
	for i, step := range []struct {
		running bool
		after   time.Duration
		told    int
		want    string
	}{
		{false, 0, 1, "No work runs now."},
		{false, 10 * time.Second, 1, "No work runs now."},
		{true, 2 * time.Second, 2, "Work runs now."},
		{false, 2 * time.Second, 3, "No work runs now."},
	} {
		state.Running = step.running
		now = now.Add(step.after)
		m.tellVoiceWork(now)
		if got := m.voice.work.Since(prompt.VoiceWork{}); len(commands.pending) != step.told || !strings.HasPrefix(got, step.want) {
			t.Fatalf("step %d: told %d times, last %q; want %d and %q", i, len(commands.pending), got, step.told, step.want)
		}
	}
	// A new connection knows nothing, so it gets the state again.
	status := m.voice.status
	for _, state := range []string{voicelink.StateReconnecting, voicelink.StateListening} {
		status.State = state
		m.applyVoiceStatus(voiceStatusMsg{seq: 4, call: call, status: status})
	}
	if m.tellVoiceWork(now); len(commands.pending) != 4 {
		t.Fatalf("told %d times after a reconnect, want 4", len(commands.pending))
	}
}
