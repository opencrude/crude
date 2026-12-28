package commandrun

import (
	"errors"
	"io"
	"os/exec"

	"crude/types/command"
)

// The browser shell starts no processes: commands run in the core.

func setCmdSysProcAttr(*exec.Cmd) {}

func setTreeAttrs(*exec.Cmd) {}

func cancelProcess(*exec.Cmd) error { return nil }

func ownProcessTree(*exec.Cmd) (*ownedCommandTree, error) { return nil, errors.ErrUnsupported }

func yieldCPU(*exec.Cmd) {}

func resumeOwnedProcess(*exec.Cmd) error { return errors.ErrUnsupported }

func startInteractiveProcess(*exec.Cmd, bool, io.Writer) (io.WriteCloser, <-chan struct{}, error) {
	return nil, nil, errors.ErrUnsupported
}

// SystemShell names no program in a browser.
func SystemShell() command.Shell {
	return command.Shell{ID: "sh", Label: "sh", Syntax: command.SyntaxPOSIX}
}
