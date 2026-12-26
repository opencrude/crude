package rendering

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestTerminalCopyPassesThroughMultiplexers(t *testing.T) {
	const plain = "\x1b]52;c;dGV4dA==\x07"
	for _, test := range []struct{ name, tmux, sty, term, want string }{
		{"terminal", "", "", "xterm-256color", plain},
		{"tmux", "/tmp/tmux-1/default,1,0", "", "tmux-256color", plain + "\x1bPtmux;\x1b" + plain + "\x1b\\"},
		{"tmux on the other side of SSH", "", "", "tmux-256color", plain + "\x1bPtmux;\x1b" + plain + "\x1b\\"},
		{"screen", "", "1.pts", "screen", "\x1bP" + plain + "\x1b\\"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("TMUX", test.tmux)
			t.Setenv("STY", test.sty)
			t.Setenv("TERM", test.term)
			raw, _ := CopyThroughTerminal("text").(tea.RawMsg)
			if got, _ := raw.Msg.(string); got != test.want {
				t.Fatalf("sent %q, want %q", got, test.want)
			}
		})
	}
	t.Setenv("TMUX", "")
	t.Setenv("STY", "1.pts")
	raw, _ := CopyThroughTerminal(strings.Repeat("long text ", 400)).(tea.RawMsg)
	for part := range strings.SplitSeq(raw.Msg.(string), "\x1b\\") {
		if len(part) > 700 {
			t.Fatalf("GNU Screen drops a string of %d bytes", len(part))
		}
	}
}

func TestSSHClipboardUsesTheClientOnEveryHost(t *testing.T) {
	for _, key := range []string{"SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		t.Setenv(key, "")
	}
	if RemoteTerminalSession() {
		t.Fatal("local desktop misclassified as SSH")
	}
	for _, key := range []string{"SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		t.Setenv(key, "synthetic")
		if !RemoteTerminalSession() {
			t.Errorf("%s: would access host desktop instead of terminal", key)
		}
		t.Setenv(key, "")
	}
}
