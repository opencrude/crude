//go:build !windows

package clipboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyToTmuxKeepsAndForwardsTheText(t *testing.T) {
	const old = `if [ "$2" = "-w" ]; then echo "unknown flag -w" >&2; exit 1; fi; `
	const load = `if [ "$1" = load-buffer ]; then IFS= read -r line; printf '%s' "$line" > "$COPY"; exit 0; fi; `
	// Output of tmux 3.4 with two clients. The other client does not count.
	const terminals = `if [ "$1" = display-message ]; then echo /dev/pts/1; exit; fi
echo "Terminal 0: linux for /dev/pts/17, flags=0x20:"
echo " 193: Ms: [missing]"
echo "Terminal 1: alacritty for /dev/pts/1, flags=0x20:"
echo ' 193: Ms: (string) ]52;%p1%s;%p2%s'`
	for _, test := range []struct {
		name, script string
		kept, sent   bool
	}{
		{"terminal takes copies", load + terminals, true, true},
		{"terminal does not", load + `if [ "$1" = display-message ]; then echo /dev/pts/17; exit; fi; ` + terminals, true, false},
		{"tmux before 3.2", old + load, true, false},
		{"no server", `echo "no server running" >&2; exit 1`, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			fakeTools(t, map[string]string{"tmux": test.script})
			copied := filepath.Join(t.TempDir(), "copied")
			t.Setenv("COPY", copied)
			t.Setenv("TMUX", "/tmp/tmux-1000/default,1,0")
			if kept, sent := CopyToTmux("one 'line'"); kept != test.kept || sent != test.sent {
				t.Fatalf("kept=%t sent=%t, want %t and %t", kept, sent, test.kept, test.sent)
			}
			if got, _ := os.ReadFile(copied); test.kept && string(got) != "one 'line'" {
				t.Fatalf("tmux got %q", got)
			}
		})
	}
}

func TestTmuxIsNotAskedOutsideTmux(t *testing.T) {
	calls := fakeTools(t, map[string]string{"tmux": `echo text`})
	t.Setenv("TMUX", "")
	if kept, sent := CopyToTmux("text"); kept || sent {
		t.Fatal("a copy outside tmux was reported as kept")
	}
	if text, ok := PasteFromTmux(); ok {
		t.Fatalf("pasted %q outside tmux", text)
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("ran %s", strings.Join(got, " "))
	}
}

func TestTmuxClipboardQueryRequiresAnUnambiguousActivePane(t *testing.T) {
	stdin, err := os.Stat("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	const active = "%2 /dev/null /dev/pts/11 1 0\n"
	for _, tt := range []struct{ name, clients, want string }{
		{"active", "%3 /dev/null /dev/pts/9 1 0\n" + active, "/dev/pts/11"},
		{"inactive", "%1 /dev/null /dev/pts/11 1 0", ""},
		{"nested terminal", "%2 /dev/zero /dev/pts/11 1 0", ""},
		{"shared", "%2 /dev/null /dev/pts/11 2 0", ""},
		{"ambiguous", active + active, ""},
		{"linked", "%2 /dev/null /dev/pts/11 1 1", ""},
		{"missing client", "%2 /dev/null 1 0", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tmuxClient(tt.clients, "%2", stdin); got != tt.want {
				t.Fatalf("client %q, want %q", got, tt.want)
			}
		})
	}
}
