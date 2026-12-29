package viewmodel

import (
	"os"
	"testing"

	"golang.org/x/term"

	"crude/internal/testhome"
	"crude/internal/testterminal"
	"crude/tui/fileicons"
)

func TestMain(m *testing.M) {
	if code, handled := testterminal.Run(); handled {
		os.Exit(code)
	}
	// Resolve the real terminal once, before the disposable home hides
	// its profile. Ordinary test runs must not depend on installed fonts.
	if os.Getenv("CRUDE_TUISHOT") == "1" && term.IsTerminal(int(os.Stdout.Fd())) {
		fileicons.Warm()
	}
	os.Exit(testhome.Run(m))
}
