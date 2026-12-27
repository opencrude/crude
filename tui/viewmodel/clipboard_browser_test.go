package viewmodel

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/clipboard"
	"crude/tui/hostterm"
	"crude/workspace"
)

// A paired browser shell runs on the computer. Its copy must reach the
// person's device through the terminal, never this computer's clipboard, and
// its paste must never bring the computer's text to the device.
func TestBrowserShellKeepsOffTheComputerClipboard(t *testing.T) {
	app := setupChatInputApp(t, 100, 30, false)
	wsOf(app).Logger = stubLogger{}
	activatePasteSession(app, workspace.NewSession("browser", t.TempDir(), nil, stubLogger{}))
	app.viewer.hosted = &hostterm.Terminal{}
	t.Cleanup(app.StopAsyncIO)
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		read: func(clipboard.Format) []byte {
			t.Error("the browser shell read the computer's clipboard")
			return []byte("computer secret")
		},
		writeText: func(string) error {
			t.Error("the browser shell wrote the computer's clipboard")
			return errors.New("unused")
		},
	}))

	paste := func() string {
		t.Helper()
		app.composer.input.SetInput("")
		_, cmd := app.dispatchChatKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}, nil)
		runAppCommand(t, app, cmd)
		return app.composer.input.Value()
	}
	if got := paste(); got != "" {
		t.Fatalf("an empty browser shell pasted %q", got)
	}

	var sent bool
	runAppCommand(t, app, app.writeClipboardCommand("from the composer"), func(msg tea.Msg) {
		if write, ok := msg.(clipboardTerminalWrite); ok {
			raw, ok := app.FilterTerminalClipboard(app, write).(tea.RawMsg)
			sent = ok && raw.Msg == "\x1b]52;c;ZnJvbSB0aGUgY29tcG9zZXI=\x07"
		}
	})
	if !sent {
		t.Fatal("the copy did not go to the browser")
	}
	if got := paste(); got != "from the composer" {
		t.Fatalf("pasted %q; want the shell's own copy", got)
	}
}
