package app

import (
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"crude/app/internal/corefiles"
	"crude/internal/elevation"
	"crude/tui/corestop"
	"crude/types/usertext"
)

// A detached core has no console. Its launcher asks before staging it. A
// foreground --core (including --server) must ask at its own terminal.
func detachedCoreImage(home string) bool {
	exe, err := os.Executable()
	return err == nil && os.Getenv(programEnv) != "" && filepath.Dir(exe) == corefiles.ImageDir(home) && !term.IsTerminal(int(os.Stdin.Fd()))
}

// approveCoreStart is replaced only by the isolated test executable, whose
// child cores have no console. Production has no unattended approval option.
var approveCoreStart = checkCoreRights

func checkCoreRights() error {
	if !elevation.Elevated() {
		return nil
	}
	out := shellMessageOutput()
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return usertext.InputError("Crude needs your approval to start with administrator or root rights. Start Crude in a terminal first.")
	}
	if !corestop.Ask(savedTheme(), coreRights, tea.WithInput(os.Stdin), tea.WithOutput(out)) {
		return usertext.InputError("Crude did not start. Open a normal terminal to use standard rights.")
	}
	return nil
}

// coreRights is what a person decides before Crude starts with all rights.
var coreRights = corestop.Question{
	Title: "Crude will run with administrator or root rights",
	Why:   "This is dangerous. All agents and terminals can change system files, even from other connected windows.",
	No:    "Cancel", Yes: "Start anyway",
}
