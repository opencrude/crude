package app

import (
	"os"
	"path/filepath"

	"crude/app/internal/corefiles"
)

// programEnv names the installed program that spawned a detached core. The
// core itself runs from a staged image, so it cannot find that program
// otherwise.
const programEnv = "CRUDE_PROGRAM"

// coreProgram is the installed program this core updates: the program that
// spawned it, or its own file when it was started directly. A staged core
// image is never an installation.
func coreProgram(home string) string {
	program := os.Getenv(programEnv)
	if program == "" {
		program, _ = os.Executable()
	}
	if program == "" || filepath.Dir(program) == corefiles.ImageDir(home) {
		return ""
	}
	return program
}
