package app

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"crude/app/internal/corefiles"
	"crude/internal/elevation"
	"crude/types/usertext"
	"golang.org/x/term"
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
	if !confirmCoreRights(os.Stdin, out) {
		return usertext.InputError("Crude did not start. Open a normal terminal to use standard rights.")
	}
	return nil
}

func confirmCoreRights(input io.Reader, output io.Writer) bool {
	if _, err := fmt.Fprint(output, "Crude will run with administrator or root rights. This is dangerous.\nAll agents and terminals can change system files, even from other connected windows.\nType yes to start anyway. Press Enter to cancel: "); err != nil {
		return false
	}
	answer, err := bufio.NewReader(io.LimitReader(input, 16)).ReadString('\n')
	return err == nil && strings.EqualFold(strings.TrimSpace(answer), "yes")
}
