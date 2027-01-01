//go:build !windows

package fileicons

// TerminalGutter is for Windows Terminal; the cells of other terminals reach
// both sides of their window.
func TerminalGutter() int { return 0 }
