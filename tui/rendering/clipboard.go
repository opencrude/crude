package rendering

import (
	"os"
	"runtime"

	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// ClipboardWriteMsg asks the shell to publish text through its clipboard owner.
type ClipboardWriteMsg string

// CopyToClipboardCmd emits a copy intent. Controls with a shell copy callback
// use it to admit the intent before Bubble Tea schedules any command.
func CopyToClipboardCmd(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	return func() tea.Msg { return ClipboardWriteMsg(text) }
}

// RemoteTerminalSession reports a Unix session reached over SSH, whose
// system clipboard is not the user's.
func RemoteTerminalSession() bool {
	if runtime.GOOS == "windows" {
		return false
	}
	return os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != ""
}

// CopyThroughTerminal asks the terminal to put text on the clipboard of the
// computer that shows it (OSC 52). A multiplexer in between can drop the plain
// request, so the request is also sent in the form that passes through it.
func CopyThroughTerminal(text string) tea.Msg {
	request := ansi.SetSystemClipboard(text)
	switch {
	case os.Getenv("TMUX") != "" || strings.HasPrefix(os.Getenv("TERM"), "tmux"):
		request += ansi.TmuxPassthrough(request)
	case os.Getenv("STY") != "":
		request = ansi.ScreenPassthrough(request, screenPassthroughLimit)
	}
	return tea.RawMsg{Msg: request}
}

// screenPassthroughLimit is below the longest string that GNU Screen passes.
const screenPassthroughLimit = 512
