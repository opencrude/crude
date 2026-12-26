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
// that tmux has the text. sent means that tmux advertised an OSC 52 route,
// not that the outer terminal or desktop acknowledged the request.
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

// QueryTmuxClipboard requests a terminal reply to this pane, without adding
// desktop text to the shared tmux paste buffers. A bare -l would do the latter.
// Return false only if no request could have reached the terminal.
func QueryTmuxClipboard(ctx context.Context) bool {
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || len(pane) < 2 || pane[0] != '%' || strings.Trim(pane[1:], "0123456789") != "" {
		return false
	}
	// TMUX_PANE may be inherited across a nested multiplexer. Never ask
	// another pane or choose between clients attached to a shared session.
	stdin, err := os.Stdin.Stat()
	if err != nil || stdin.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	clients, err := runTmux(ctx, "", "list-clients", "-F", "#{pane_id} #{pane_tty} #{client_tty} #{session_attached} #{window_linked}")
	if err != nil {
		return false
	}
	client := tmuxClient(string(clients), pane, stdin)
	if client == "" || ctx.Err() != nil {
		return false
	}
	// Use a single argument for the optional pane ID. A lost command reply
	// does not prove that the terminal was not asked: drain any delayed reply.
	_, _ = runTmux(ctx, "", "refresh-client", "-t", client, "-l"+pane)
	return true
}

func tmuxClient(clients, pane string, stdin os.FileInfo) string {
	var client string
	for line := range strings.Lines(clients) {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != pane {
			continue
		}
		if client != "" || len(f) != 5 || f[3] != "1" || f[4] != "0" || !strings.HasPrefix(f[2], "/dev/") {
			return ""
		}
		tty, err := os.Stat(f[1])
		if err != nil || !os.SameFile(tty, stdin) {
			return ""
		}
		client = f[2]
	}
	return client
}

func tmux(input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return runTmux(ctx, input, args...)
}

func runTmux(ctx context.Context, input string, args ...string) ([]byte, error) {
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
