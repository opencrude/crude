package hostshell

import "crude/types/setting"

// A browser has no shells. The core reports those of its computer.
func detect(SearchEnvironment) []setting.TerminalShell { return nil }

func (SearchEnvironment) executable(string) string { return "" }
