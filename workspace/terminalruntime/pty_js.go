package terminalruntime

import "errors"

// The browser shell opens no terminals of its own: they run in the core.

func startTerminalIO(string, []string, []string, string, int, int) (terminalIO, error) {
	return nil, errors.ErrUnsupported
}

func terminalProgram(terminalIO) (string, bool, error) { return "", false, errors.ErrUnsupported }

func processExitState(terminalIO, int, error) ProcessState { return ProcessUnknown }
