//go:build !windows

package clipboard

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"crude/internal/logger"
)

// tmux ignores a program's own clipboard sequence (OSC 52) with its default
// settings: "set-clipboard external" accepts copies from tmux only. A copy
// through the tmux command works with every setting, also over SSH: tmux keeps
// the text in its paste buffer and sends it to the terminal that shows it.

// CopyToTmux gives text to the tmux that this process runs in. kept reports
// that tmux has the text, and sent that it also passed it to a terminal that
// accepts copies.
func CopyToTmux(text string) (kept, sent bool) {
	if os.Getenv("TMUX") == "" || text == "" {
		return false, false
	}
	// -w needs tmux 3.2. An older one still keeps the text for its own paste.
	if _, err := tmux(text, "load-buffer", "-w", "-"); err != nil {
		_, err = tmux(text, "load-buffer", "-")
		return err == nil, false
	}
	client, _ := tmux("", "display-message", "-p", "#{client_tty}")
	terminals, _ := tmux("", "show-messages", "-T")
	return true, terminalTakesCopies(string(terminals), strings.TrimSpace(string(client)))
}

// terminalTakesCopies reads tmux's list of terminals and their capabilities.
// tmux can send a copy only to a terminal that has the Ms capability, from its
// terminfo entry or from tmux's own "clipboard" feature.
func terminalTakesCopies(list, client string) bool {
	found := false
	for line := range strings.Lines(list) {
		if strings.HasPrefix(line, "Terminal ") {
			found = client != "" && strings.Contains(line, " for "+client+",")
		} else if _, value, ok := strings.Cut(line, " Ms: "); ok && found {
			return !strings.HasPrefix(value, "[missing]")
		}
	}
	return false
}

// PasteFromTmux returns the text that was last copied in tmux, in this pane or
// another one.
func PasteFromTmux() (string, bool) {
	if os.Getenv("TMUX") == "" {
		return "", false
	}
	text, err := tmux("", "show-buffer")
	return string(text), err == nil && len(text) > 0
}

func tmux(input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tmux", args...)
	cmd.WaitDelay = 100 * time.Millisecond
	cmd.Stdin = strings.NewReader(input)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if err != nil {
		logIf(func(lg *logger.Logger) {
			lg.Debug("CLIPBOARD", "tmux_failed", "command", args[0], "error", err.Error(), "detail", strings.TrimSpace(stderr.String()))
		})
	}
	return out.Bytes(), err
}
