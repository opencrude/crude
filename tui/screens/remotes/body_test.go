package remotes

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/activitylist"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const testPin = "abcdefghijklmnopqrstuvwxyz234567"

type remotesPanel struct {
	host   *ui.Host
	screen *activitylist.Screen
	add    *AddConnection
	pair   *PairDevice
	w, h   int
}

func newRemotesPanel(t *testing.T, w, h int, open map[string]bool) *remotesPanel {
	t.Helper()
	th := theme.DefaultDark()
	p := &remotesPanel{screen: activitylist.New(th), w: w, h: h}
	p.add = NewAddConnection(th, activitylist.BodyID("add"))
	p.pair = NewPairDevice(th, activitylist.BodyID("pair"))
	p.screen.SetHeading("Remotes")
	p.publish(open)
	p.host = ui.NewHost(th, p.screen)
	p.host.Resize(w, h)
	p.host.Layout()
	return p
}

func (p *remotesPanel) publish(open map[string]bool) {
	p.screen.SetSections([]activitylist.Section{
		{ID: "connections", Title: "Connections", Expanded: open["connections"], CountRoots: true, Items: []ui.ListItem{
			{ID: "remote:local", Label: "Local", Subtitle: "This computer", Active: true},
		}},
		{ID: "add", Title: "Add a connection", Expanded: open["add"], Body: p.add},
		{ID: "pair", Title: "Pair a device", Expanded: open["pair"], Body: p.pair},
	})
}

func (p *remotesPanel) text() string {
	p.host.MarkLayout()
	p.host.Layout()
	buf := surface.NewCellBuffer(p.w, p.h)
	p.host.Paint(buf)
	var out strings.Builder
	for y := range p.h {
		var line strings.Builder
		for x := range p.w {
			c := buf.Get(x, y)
			if c.Char == 0 {
				continue
			}
			line.WriteRune(c.Char)
		}
		out.WriteString(strings.TrimRight(line.String(), " "))
		out.WriteByte('\n')
	}
	return out.String()
}

func TestClosedHeadersBoundTheOpenBody(t *testing.T) {
	for _, height := range []int{16, 40} {
		p := newRemotesPanel(t, 38, height, map[string]bool{"connections": true})
		for id, positions := range map[string][3]int{
			"connections": {2, height - 2, height - 1},
			"add":         {2, 3, height - 1},
			"pair":        {2, 3, 4},
		} {
			p.publish(map[string]bool{id: true})
			rows := strings.Split(p.text(), "\n")
			for i, label := range []string{"Connections", "Add a connection", "Pair a device"} {
				if !strings.Contains(rows[positions[i]], label) {
					t.Fatalf("%s open: expected %s at row %d:\n%s", id, label, positions[i], p.text())
				}
			}
		}
	}
}

func TestInlineBodiesUseTheTitleColumn(t *testing.T) {
	p := newRemotesPanel(t, 38, 40, map[string]bool{"add": true})
	p.host.Focus(p.add.EnterFocus(false))
	rows := strings.Split(p.text(), "\n")
	if !strings.Contains(rows[3], "Add a connection") || strings.TrimSpace(strings.TrimSuffix(rows[4], "│")) != "" || !strings.HasPrefix(rows[5], " Pairing link") || !strings.HasPrefix(rows[8], " On the other") || strings.Contains(strings.Join(rows, ""), "▎") {
		t.Fatalf("misaligned form:\n%s", p.text())
	}
	if !strings.Contains(rows[p.h-1], "Pair a device") {
		t.Fatalf("collapsed header did not stay at the bottom:\n%s", p.text())
	}
}

func TestPairingGridAndControlsSurviveResize(t *testing.T) {
	p := newRemotesPanel(t, 48, 32, map[string]bool{"connections": true, "pair": true})
	now := time.Now()
	link := "https://192.168.1.20:7340/#pair=" + testPin
	p.pair.SetState(PairState{Local: true, Loaded: true, View: coreprotocol.RemoteAccessView{Config: coreprotocol.RemoteAccessConfig{Enabled: true}, URL: link, Pairing: coreprotocol.RemotePairing{Open: true, ExpiresAt: now.Add(5 * time.Minute)}}}, now)
	for _, size := range [][2]int{{48, 32}, {32, 18}, {50, 40}, {48, 28}, {42, 27}, {48, 32}} {
		p.w, p.h = size[0], size[1]
		p.host.Resize(p.w, p.h)
		text := p.text()
		if !strings.Contains(text, "Copy link") || !strings.Contains(text, "Cancel") || !strings.Contains(text, "5:00") || p.pair.Link() != link {
			t.Fatalf("missing action or timer at %v:\n%s", size, text)
		}
		if p.w >= 42 && p.h >= 27 {
			if !strings.Contains(text, "Dark QR") || !strings.Contains(text, strings.Repeat("█", 41)) || !strings.Contains(text, "▄") || !strings.Contains(text, "▀") {
				t.Fatalf("incomplete code at %v:\n%s", size, text)
			}
		} else if strings.Contains(text, "Dark QR") || strings.Contains(text, "██") {
			t.Fatalf("incomplete link fallback:\n%s", text)
		}
	}
}

func TestPairingScanColorsNeverRestartPairing(t *testing.T) {
	p := newRemotesPanel(t, 48, 40, map[string]bool{"pair": true})
	now := time.Now()
	link := "https://studio.example/#pair=" + testPin
	state := PairState{Local: true, Loaded: true, View: coreprotocol.RemoteAccessView{Config: coreprotocol.RemoteAccessConfig{Enabled: true}, URL: link, Pairing: coreprotocol.RemotePairing{Open: true, ExpiresAt: now.Add(time.Minute)}}}
	p.pair.SetState(state, now)
	grid := p.pair.qr
	if grid == nil || !grid.FieldState().ReadOnly {
		t.Fatal("missing read-only QR code")
	}
	for _, label := range []string{"Dark QR", "Light QR"} {
		rows := strings.Split(p.text(), "\n")
		var clicked bool
		for y, row := range rows {
			if x := strings.Index(row, label); x >= 0 {
				p.host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				p.host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
				clicked = true
				break
			}
		}
		p.pair.SetState(state, now.Add(time.Second))
		if !clicked || strings.Contains(p.text(), label) || p.pair.qr != grid || p.pair.Link() != link || p.pair.seconds != 59 {
			t.Fatalf("switching %s lost scan state:\n%s", label, p.text())
		}
	}
}

func TestBothScreensShowTheSameOrderedCode(t *testing.T) {
	now := time.Now()
	emoji := []string{"🐶", "🐱", "🦁", "🐻"}
	names := []string{"Dog", "Cat", "Lion", "Bear"}
	for _, section := range []string{"add", "pair"} {
		p := newRemotesPanel(t, 32, 24, map[string]bool{section: true})
		p.add.ShowComparison(emoji, names, true)
		p.pair.SetState(PairState{Local: true, Loaded: true, View: coreprotocol.RemoteAccessView{URL: "https://studio", Fingerprint: testPin, Config: coreprotocol.RemoteAccessConfig{Enabled: true}, Pairing: coreprotocol.RemotePairing{Open: true, ExpiresAt: now.Add(time.Minute), Requests: []coreprotocol.RemotePairingRequest{{ID: "first", Name: "Laptop", Emoji: emoji, EmojiNames: names}}}}}, now)
		text := p.text()
		if !strings.Contains(strings.Join(strings.Fields(text), " "), strings.Join(emoji, " ")) || !strings.Contains(text, "Bear") || strings.Contains(text, "Details") || !strings.Contains(text, "They match") || !strings.Contains(text, "They don't match") {
			t.Fatalf("%s obscured a decision or its proof:\n%s", section, text)
		}
	}
}

func TestPairingShowsOnlyTheDeviceItWillDecide(t *testing.T) {
	p := newRemotesPanel(t, 35, 24, map[string]bool{"pair": true})
	now := time.Now()
	requests := []coreprotocol.RemotePairingRequest{
		{ID: "one", Name: "Phone", Emoji: strings.Fields("🐶 🐱 🦁 🐴")},
		{ID: "two", Name: "Laptop", Emoji: strings.Fields("🍎 🍓 🌽 🍕")},
	}
	p.pair.SetState(PairState{Local: true, Loaded: true, View: coreprotocol.RemoteAccessView{Config: coreprotocol.RemoteAccessConfig{Enabled: true}, URL: "https://studio", Pairing: coreprotocol.RemotePairing{Open: true, ExpiresAt: now.Add(time.Minute), Requests: requests}}}, now)
	for i, shown := range requests {
		other := requests[1-i]
		frame := p.text()
		if !strings.Contains(frame, shown.Name) || !strings.Contains(strings.Join(strings.Fields(frame), " "), strings.Join(shown.Emoji, " ")) || strings.Contains(frame, other.Name) || strings.Contains(frame, other.Emoji[0]) || !strings.Contains(frame, "Next device") {
			t.Fatal(frame)
		}
		if _, ok := p.pair.actions.ButtonBounds(ActionHostAccept + shown.ID); !ok {
			t.Fatalf("no decision for %s", shown.Name)
		}
		if _, ok := p.pair.actions.ButtonBounds(ActionHostAccept + other.ID); ok {
			t.Fatal("wrong request still has an action")
		}
		p.pair.HandleAction(ui.EventContext{}, ui.Action{ID: ActionHostNext})
	}
}
