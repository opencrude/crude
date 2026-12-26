package clipboard

import "context"

// CopyToTmux does nothing: a Windows program does not run in a Unix tmux.
func CopyToTmux(string) (kept, sent bool) { return false, false }

// PasteFromTmux has nothing to read on Windows.
func PasteFromTmux() (string, bool) { return "", false }

// QueryTmuxClipboard has no Unix tmux pane to target on Windows.
func QueryTmuxClipboard(context.Context) bool { return false }
