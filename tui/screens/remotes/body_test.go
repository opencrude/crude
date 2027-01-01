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

func newRemotesPanel(t *testing.T, w, h int, page string) *remotesPanel {
	t.Helper()
	th := theme.DefaultDark()
	p := &remotesPanel{screen: activitylist.New(th), w: w, h: h}
	p.add = NewAddConnection(th, activitylist.PageID("add"))
	p.pair = NewPairDevice(th, activitylist.PageID("pair"))
	p.screen.SetHeading("Remotes")
	p.publish(page)
	p.host = ui.NewHost(th, p.screen)
	p.host.Resize(w, h)
	p.host.Layout()
	return p
}

func (p *remotesPanel) publish(page string) {
	p.screen.SetItems([]ui.ListItem{{ID: "remote:local", Label: "Local", Subtitle: "This computer", Active: true}})
	p.screen.SetStarts(activitylist.Start{Icon: ui.AddIcon, Label: "Add a computer"}, activitylist.Start{Icon: ui.PhoneIcon, Label: "Pair a device"})
	switch page {
	case "add":
		p.screen.SetPage(&activitylist.Page{Title: "Add a computer", Body: p.add})
	case "pair":
		p.screen.SetPage(&activitylist.Page{Title: "Pair a device", Body: p.pair})
	default:
		p.screen.SetPage(nil)
	}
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

func TestOpenPageReplacesOnlyTheRemoteList(t *testing.T) {
	for _, height := range []int{16, 40} {
		p := newRemotesPanel(t, 38, height, "")
		for _, page := range []string{"add", "pair"} {
			list := strings.Split(p.text(), "\n")
			if !strings.Contains(list[0], "Search") || !strings.Contains(list[1], "Add a computer") || !strings.Contains(list[2], "Pair a device") || !strings.Contains(list[4], "Local") {
				t.Fatalf("remote list: %q", list)
			}
			p.publish(page)
			text := p.text()
			title, other := "Add a computer", "Pair a device"
			if page == "pair" {
				title, other = other, title
			}
			if !strings.Contains(strings.Split(text, "\n")[0], title) || strings.Contains(strings.Split(text, "\n")[0], other) || strings.Contains(text, "This computer") {
				t.Fatalf("%s page did not replace list:\n%s", page, text)
			}
			if _, ok := p.host.ScreenRect(activitylist.PageID(page)); !ok {
				t.Fatalf("missing %s body", page)
			}
			p.publish("")
			if got := p.text(); got != strings.Join(list, "\n") {
				t.Fatalf("lost remote list on return:\n%s", got)
			}
		}
	}
}

func TestAddPageAlignsLinkAndInstructions(t *testing.T) {
	p := newRemotesPanel(t, 38, 40, "add")
	p.host.Focus(p.add.EnterFocus(false))
	text := p.text()
	if !strings.HasPrefix(text, " ") || !strings.Contains(text, "Add a computer") || !strings.Contains(text, "\n Pairing link") || !strings.Contains(text, "\n On the other") || strings.Contains(text, "▎") {
		t.Fatalf("misaligned form:\n%s", text)
	}
}

func TestPairingGridAndControlsSurviveResize(t *testing.T) {
	p := newRemotesPanel(t, 48, 32, "pair")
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
	p := newRemotesPanel(t, 48, 40, "pair")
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
		p := newRemotesPanel(t, 32, 24, section)
		p.add.ShowComparison(emoji, names, true)
		p.pair.SetState(PairState{Local: true, Loaded: true, View: coreprotocol.RemoteAccessView{URL: "https://studio", Fingerprint: testPin, Config: coreprotocol.RemoteAccessConfig{Enabled: true}, Pairing: coreprotocol.RemotePairing{Open: true, ExpiresAt: now.Add(time.Minute), Requests: []coreprotocol.RemotePairingRequest{{ID: "first", Name: "Laptop", Emoji: emoji, EmojiNames: names}}}}}, now)
		text := p.text()
		if !strings.Contains(strings.Join(strings.Fields(text), " "), strings.Join(emoji, " ")) || !strings.Contains(text, "Bear") || strings.Contains(text, "Details") || !strings.Contains(text, "They match") || !strings.Contains(text, "Do not pair") {
			t.Fatalf("%s obscured a decision or its proof:\n%s", section, text)
		}
	}
}

func TestPairingShowsOnlyTheDeviceItWillDecide(t *testing.T) {
	p := newRemotesPanel(t, 35, 24, "pair")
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

func TestPairingLinkAndErrorStayReachable(t *testing.T) {
	p := newRemotesPanel(t, 38, 40, "add")
	p.host.Focus(p.add.EnterFocus(false))
	for _, size := range [][2]int{{70, 18}, {38, 12}, {31, 10}, {70, 18}} {
		p.w, p.h = size[0], size[1]
		p.host.Resize(p.w, p.h)
		p.add.SetPhase(AddIdle, "", false)
		plain := p.text()
		words := strings.Join(strings.Fields(plain), " ")
		for _, want := range []string{"Pair a device", "Copy link", "Pairing link"} {
			if !strings.Contains(words, want) {
				t.Fatalf("missing %q: %s", want, plain)
			}
		}
		if p.add.formRect.X != p.add.textRect.X || p.add.barRect.X != p.add.formRect.X || p.add.formRect.W != p.add.textRect.W {
			t.Fatal("instructions, field and action are not aligned")
		}
		p.add.SetPhase(AddIdle, strings.Repeat("The other computer is not ready. ", 15), true)
		plain = p.text()
		if p.add.formRect.H < 2 || p.add.barRect.H == 0 || !strings.Contains(plain, "Pairing link") || !strings.Contains(plain, "Pair") || !strings.Contains(plain, "The other") {
			t.Fatalf("error hides retry at %v: %s", size, plain)
		}
	}
}

func TestReopenedPageUsesCurrentRenderer(t *testing.T) {
	p := newRemotesPanel(t, 48, 18, "")
	for _, mode := range []theme.ShapeMode{theme.RasterCurves, theme.SquareShapes} {
		th := theme.DefaultMidnight()
		th.Shapes = mode
		th.Tree.Config.UseNerdFont = new(true)
		p.host.SetTheme(th)
		p.publish("add")
		text := p.text()
		if got := strings.ContainsRune(text, '\ue0b6'); got != (mode == theme.RasterCurves) {
			t.Fatalf("mode %v: wrong button shape: %s", mode, text)
		}
		p.publish("")
	}
}
