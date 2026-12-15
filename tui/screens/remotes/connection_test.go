package remotes

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/core/remoteconn"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func remotesPaint(t *testing.T, s *ConnectionEditor, w, h int) (*ui.Host, string) {
	t.Helper()
	host := ui.NewHost(theme.DefaultDark(), s)
	host.RegisterTree(s)
	host.Resize(w, h)
	host.Layout()
	host.Focus(FormID)
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	return host, remotesText(buf, w, h)
}

func remotesText(buf *surface.CellBuffer, w, h int) string {
	var text strings.Builder
	for y := range h {
		for x := range w {
			if ch := buf.Get(x, y).Char; ch != 0 {
				text.WriteRune(ch)
			}
		}
		text.WriteByte('\n')
	}
	return text.String()
}

const remotesTestPin = "abcdefghijklmnopqrstuvwxyz234567"

func TestRemotesNativeFormPaintAndKeyboardAtBothSizes(t *testing.T) {
	for _, size := range [][2]int{{86, 28}, {50, 15}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Kind: remoteconn.KindSSH}, false)
			host, text := remotesPaint(t, s, size[0], size[1])
			if !strings.Contains(text, "Name") || !strings.Contains(text, "Test & save") {
				t.Fatalf("bad native form paint: %s", text)
			}
			result := host.Handle(tea.PasteMsg{Content: "My connection"})
			if !result.Handled || s.Model.Field("name").Value.String() != "My connection" {
				t.Fatal("real focused Form paste did not edit name")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
			if s.Form.HelpField() == nil || s.Form.HelpField().ID != "kind" {
				t.Fatal("Tab did not traverse native form")
			}
			cancel := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
			if cancel.Cmd == nil {
				t.Fatalf("Esc failed to produce cancel: %+v", cancel)
			}
			msg, ok := cancel.Cmd().(ActionMsg)
			if !ok || msg.Action != "cancel" || msg.Target != s {
				t.Fatal("cancel lost exact editor")
			}
		})
	}
}

func TestRemotesSSHConfigSelectionAndPortValidation(t *testing.T) {
	s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Name: "One", Kind: remoteconn.KindSSH}, false)
	s.SetSSHHosts([]string{"work-alias"})
	s.Model.SetValue("ssh-config", ui.StringValue("work-alias"))
	draft, err := s.Draft()
	if err != nil || draft.Connection.Host != "work-alias" || draft.Connection.Kind != remoteconn.KindSSH || draft.Pin != "" {
		t.Fatalf("alias not applied: %v %v", draft, err)
	}
	s.Model.SetValue("port", ui.StringValue("70000"))
	if _, err = s.Draft(); err == nil {
		t.Fatal("port out of range accepted")
	}
	s.Model.SetValue("port", ui.StringValue("2222"))
	if draft, err = s.Draft(); err != nil || draft.Connection.Port != 2222 {
		t.Fatalf("port lost: %+v %v", draft, err)
	}
}

// TestConnectionWebAddressPinsAndPairs follows a new web connection: the
// address from the host carries the pin, Save pairs, and switching type keeps
// what the person typed for the other type.
func TestConnectionWebAddressPinsAndPairs(t *testing.T) {
	s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Name: "Laptop", Kind: remoteconn.KindSSH, Host: "laptop"}, false)
	s.Model.SetValue("kind", ui.StringValue(remoteconn.KindWeb))
	s.relayout()
	if s.Model.Field("url") == nil || s.Model.Field("host") != nil || s.Model.Field("fallback") == nil {
		t.Fatal("web type shows the wrong fields")
	}
	_, text := remotesPaint(t, s, 86, 28)
	if !strings.Contains(text, "Web address") || !strings.Contains(text, "Pair & save") || strings.Contains(text, "Test & save") {
		t.Fatalf("new web connection does not offer pairing:\n%s", text)
	}
	s.Model.SetValue("url", ui.StringValue("not an address"))
	if _, err := s.Draft(); err == nil {
		t.Fatal("bad address accepted")
	}
	s.Model.SetValue("url", ui.StringValue("https://laptop.example.ts.net/crude/#pair="+strings.ToUpper(remotesTestPin)))
	draft, err := s.Draft()
	if err != nil {
		t.Fatal(err)
	}
	if draft.Connection.URL != "https://laptop.example.ts.net/crude" || draft.Pin != remotesTestPin || draft.Connection.Fingerprint != "" || draft.Connection.Host != "" {
		t.Fatalf("web draft %+v", draft)
	}
	s.Model.SetValue("url", ui.StringValue("https://laptop.example.ts.net/#pair=broken"))
	if _, err := s.Draft(); err == nil {
		t.Fatal("damaged pin accepted")
	}
	s.Model.SetValue("kind", ui.StringValue(remoteconn.KindSSH))
	s.relayout()
	if s.Model.Field("host").Value.String() != "laptop" {
		t.Fatal("switching type lost the SSH host")
	}
	s.Model.SetValue("kind", ui.StringValue(remoteconn.KindWeb))
	s.relayout()
	if s.Model.Field("url").Value.String() != "https://laptop.example.ts.net/#pair=broken" {
		t.Fatal("switching back lost the web address")
	}
}

func TestConnectionPairedWebKeepsItsCoreUntilTheAddressChanges(t *testing.T) {
	saved := remoteconn.Connection{ID: "one", Name: "Laptop", Kind: remoteconn.KindWeb, URL: "https://laptop.example.ts.net", Fingerprint: remotesTestPin}
	s := NewConnection(theme.DefaultDark(), saved, false)
	if got := s.Model.Field("url").Value.String(); got != saved.URL+"#pair="+remotesTestPin {
		t.Fatalf("saved address shows %q", got)
	}
	_, text := remotesPaint(t, s, 86, 28)
	if !strings.Contains(text, "Test & save") || strings.Contains(text, "Pair & save") {
		t.Fatalf("paired connection asks to pair again:\n%s", text)
	}
	s.Model.SetValue("name", ui.StringValue("Renamed"))
	draft, err := s.Draft()
	if err != nil || draft.Connection.Fingerprint != remotesTestPin || draft.Connection.Name != "Renamed" {
		t.Fatalf("rename lost the paired core: %+v %v", draft, err)
	}
	for _, address := range []string{"https://other.example.ts.net", saved.URL + "#pair=" + strings.Repeat("a", 32)} {
		s.Model.SetValue("url", ui.StringValue(address))
		s.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed"})
		draft, err = s.Draft()
		if err != nil || draft.Connection.Fingerprint != "" {
			t.Fatalf("%s kept the old core: %+v %v", address, draft, err)
		}
		if result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "pair"}); result.Cmd == nil || result.Cmd().(ActionMsg).Action != "pair" {
			t.Fatal("a changed address cannot pair")
		}
	}
	unpaired := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "two", Name: "Old", Kind: remoteconn.KindWeb, URL: saved.URL}, false)
	_, text = remotesPaint(t, unpaired, 86, 28)
	if !strings.Contains(strings.Join(strings.Fields(text), " "), "Pair this device again") {
		t.Fatalf("unpaired connection does not say why:\n%s", text)
	}
}

func TestConnectionEmojiQuestion(t *testing.T) {
	for _, size := range [][2]int{{86, 28}, {50, 15}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Name: "Laptop", Kind: remoteconn.KindWeb}, false)
			s.Model.SetValue("url", ui.StringValue("https://laptop.example.ts.net"))
			s.SetBusy(true)
			emoji := []string{"🐶", "🌵", "🚲", "🎈", "🍋", "🔑", "🌙"}
			s.ShowPairing("abcdefghijklmnopqrstuvwxyz234567", emoji, []string{"dog", "cactus", "bicycle", "balloon", "lemon", "key", "moon"})
			if !s.Pairing() {
				t.Fatal("emoji question not on screen")
			}
			host, text := remotesPaint(t, s, size[0], size[1])
			if !strings.Contains(text, "Compare the emoji") || !strings.Contains(text, "They match") || !strings.Contains(text, "Cancel") || strings.Contains(text, "Pair & save") {
				t.Fatalf("emoji question:\n%s", text)
			}
			if !strings.Contains(text, "abcd efgh ijkl mnop qrst uvwx yz23 4567") || !strings.Contains(text, "🐴 🚀 🌳 🦋") || !strings.Contains(text, "Pairing code") || !strings.Contains(text, "🐶") || strings.Contains(text, "Web address") {
				t.Fatalf("emoji missing:\n%s", text)
			}
			_, after, _ := strings.Cut(text, "yz23 4567")
			if first, rest, ok := strings.Cut(after, "\n"); !ok || strings.TrimSpace(first) != "" || !strings.HasPrefix(strings.TrimSpace(rest), "🐴 🚀 🌳 🦋") {
				t.Fatalf("host emoji must follow the grouped identity:\n%s", text)
			}
			for _, f := range s.Model.Fields() {
				if !f.Disabled {
					t.Fatalf("field %s editable during the question", f.ID)
				}
			}
			host.Focus(ActionsID)
			result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if result.Cmd == nil || result.Cmd().(ActionMsg).Action != "cancel" {
				t.Fatal("the emoji question must default to Cancel")
			}
			for _, action := range []string{"match", "mismatch"} {
				result = s.HandleAction(ui.EventContext{}, ui.Action{ID: action})
				if result.Cmd == nil || result.Cmd().(ActionMsg) != (ActionMsg{Target: s, Action: action}) {
					t.Fatalf("%s lost", action)
				}
			}
			s.EndPairing()
			if s.Pairing() || s.Model.Field("url").Disabled {
				t.Fatal("ending the question did not return to the form")
			}
		})
	}
}

func TestConnectionSettingsAnatomyAndContextHelp(t *testing.T) {
	s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Kind: remoteconn.KindSSH}, false)
	host, text := remotesPaint(t, s, 86, 28)
	rows := strings.Split(text, "\n")
	if !strings.HasPrefix(rows[0], "Connection details") || !strings.Contains(rows[1], "Save tests this exact connection") {
		t.Fatalf("missing settings header:\n%s", text)
	}
	if strings.TrimSpace(rows[2]) != "" {
		t.Fatal("header has no breathing row")
	}
	for _, pair := range [][2]string{{"name", "kind"}, {"kind", "host"}, {"host", "port"}, {"port", "user"}, {"user", "identity"}} {
		first, second := s.Form.Field(pair[0]).Bounds(), s.Form.Field(pair[1]).Bounds()
		if second.Y != first.Y+first.H+1 {
			t.Fatalf("%v fields lack exactly one breathing row: %v %v", pair, first, second)
		}
	}
	if !strings.Contains(rows[25], "Choose a name for this connection") || !strings.Contains(rows[26], "─") {
		t.Fatalf("field help must be directly above footer rule:\n%s", text)
	}
	if !strings.Contains(rows[27], "Test & save") || !strings.Contains(rows[27], "Test") || !strings.Contains(rows[27], "Cancel") {
		t.Fatalf("missing pinned decisions:\n%s", text)
	}
	if strings.Index(rows[27], "[") <= 0 || !strings.HasSuffix(strings.TrimSpace(rows[27]), "[ Cancel ]") {
		t.Fatal("floating decisions must align to the right")
	}
	if strings.Count(text, s.Model.Field("name").Description) != 1 || strings.Contains(text, s.Model.Field("identity").Description) {
		t.Fatal("routine descriptions leaked into body rows")
	}
	if !s.Form.FocusField("identity") {
		t.Fatal("identity file is unreachable")
	}
	buf := surface.NewCellBuffer(86, 28)
	host.Paint(buf)
	text = remotesText(buf, 86, 28)
	if !strings.Contains(strings.Split(text, "\n")[25], "Optional private-key path") || strings.Contains(text, "Choose a name for this connection") {
		t.Fatalf("help did not follow focused field:\n%s", text)
	}
}

func TestConnectionConstrainedNavigationRetainsDraftAndConsent(t *testing.T) {
	s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Name: "Work", Kind: remoteconn.KindWeb, URL: "https://work.example.ts.net", Fingerprint: remotesTestPin}, false)
	host, _ := remotesPaint(t, s, 50, 15)
	for range 3 {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	}
	if host.Focused() != FormID || s.Form.HelpField() == nil || s.Form.HelpField().ID != "fallback" {
		t.Fatalf("keyboard cannot reach consent at constrained height: %v", s.Form.HelpField())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeySpace})
	draft, err := s.Draft()
	if err != nil || !draft.AllowFileFallback || draft.Connection.Fingerprint != remotesTestPin {
		t.Fatalf("explicit consent/draft lost: fallback=%v pin=%q %v", draft.AllowFileFallback, draft.Connection.Fingerprint, err)
	}
	s.SetBusy(true)
	s.SetStatus("Connection not saved. Please verify the destination and try again.")
	host.MarkLayout()
	buf := surface.NewCellBuffer(50, 15)
	host.Paint(buf)
	text := remotesText(buf, 50, 15)
	if !strings.Contains(text, "Connection not saved.") {
		t.Fatalf("notice missing:\n%s", text)
	}
	if result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "save"}); result.Handled || result.Cmd != nil {
		t.Fatal("busy editor admitted a duplicate save")
	}
	cancel := s.HandleAction(ui.EventContext{}, ui.Action{ID: "cancel"})
	if cancel.Cmd == nil || cancel.Cmd().(ActionMsg).Target != s {
		t.Fatal("busy operation lost exact-owner cancellation")
	}
	s.SetBusy(false)
	after, err := s.Draft()
	if err != nil || after != draft {
		t.Fatal("notice/busy cycle consumed edited connection")
	}
}

func TestConnectionOpenAndRemoveJourneys(t *testing.T) {
	for _, size := range [][2]int{{86, 28}, {50, 15}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one"}, true)
			s.SetRoot("/srv/project")
			host, text := remotesPaint(t, s, size[0], size[1])
			if !strings.Contains(text, "/srv/project") || !strings.Contains(text, "Open workspace") || strings.Contains(text, "Web address") || strings.Contains(text, "Test & save") {
				t.Fatalf("wrong open-workspace surface:\n%s", text)
			}
			host.Focus(ActionsID)
			s.Actions.FocusFirst()
			result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if result.Cmd == nil || result.Cmd().(ActionMsg) != (ActionMsg{Target: s, Action: "open"}) || s.Root() != "/srv/project" {
				t.Fatal("open decision lost exact destination")
			}

			remove := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Name: "Work", Kind: remoteconn.KindSSH}, false)
			remove.ConfirmRemove()
			host, text = remotesPaint(t, remove, size[0], size[1])
			host.Focus(ActionsID)
			if !strings.Contains(strings.Join(strings.Fields(text), " "), "does not revoke") || !strings.Contains(text, "Remove from this client") || strings.Contains(text, "Host or alias") {
				t.Fatalf("wrong remove confirmation:\n%s", text)
			}
			result = host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if result.Cmd == nil || result.Cmd().(ActionMsg) != (ActionMsg{Target: remove, Action: "cancel"}) {
				t.Fatal("remove must default to Cancel")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
			if host.Focused() != ActionsID {
				t.Fatal("remove navigation entered the hidden editing form")
			}
			remove.Actions.FocusFirst()
			result = host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if result.Cmd == nil || result.Cmd().(ActionMsg) != (ActionMsg{Target: remove, Action: "remove"}) {
				t.Fatal("explicit remove decision was not preserved")
			}
		})
	}
}

func TestConnectionSSHHostsStayBesideDestinationAndPreserveEdits(t *testing.T) {
	s := NewConnection(theme.DefaultDark(), remoteconn.Connection{ID: "one", Kind: remoteconn.KindSSH}, false)
	s.Model.SetValue("name", ui.StringValue("Private draft"))
	s.Model.SetValue("user", ui.StringValue("alice"))
	s.SetSSHHosts([]string{"work"})
	s.SetSSHHosts([]string{"work", "backup"})
	if s.Model.Fields()[2].ID != "ssh-config" || s.Model.Fields()[3].ID != "host" {
		t.Fatal("SSH catalog is not adjacent to destination controls")
	}
	count := 0
	for _, field := range s.Model.Fields() {
		if field.ID == "ssh-config" {
			count++
		}
	}
	if count != 1 || s.Model.Field("name").Value.String() != "Private draft" || s.Model.Field("user").Value.String() != "alice" {
		t.Fatal("SSH discovery duplicated controls or replaced edited draft")
	}
}
