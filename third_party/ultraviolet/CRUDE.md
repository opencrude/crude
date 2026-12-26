# Ultraviolet fork

Upstream: https://github.com/charmbracelet/ultraviolet, module
`github.com/charmbracelet/ultraviolet`. Base version:
v0.0.0-20260416155717-489999b90468 (the version required in Crude's `go.mod`).
The root `go.mod` replaces the module with this folder.

## Local changes

- Decode tmux OSC 52 clipboard replies with an empty selection and keep
  the two bytes of ST together across reads. `TestClipboardFramesAcrossReads`
  covers both explicit and default clipboard selections.
- Keep an incomplete OSC 72 string terminator across input reads. A drop
  payload can exceed one read; never leak the trailing backslash as a key.
  `TestDropFramesAcrossReads` covers the framing boundary.

- Cell and string measurement use the shared width profile owned by
  `bubbletea` and `xansi` ([terminal width](../../docs/reference/terminal-width.md)).
  `measured_width_test.go` covers it.
- `terminal_reader_windows.go` converts the native VT text stream to UTF-8:
  ordinary releases do not type a second copy, and Alt-code releases can
  carry committed UTF-16 units. Textless Alt-code keypad digits do not
  interrupt a pending pair. `terminal_reader_windows_test.go` exercises
  both Alt-release shapes, ordinary key events and bracketed paste.
- The Windows reader waits on the console handle instead of sleeping between
  peeks. It preserves native `VK_ESCAPE` records and limits the wait for one
  anonymous ESC byte to 8 ms on this console only. Paste and longer sequences
  keep the normal timeout. Windows Terminal can send Esc and Win+Esc as the
  same bytes, so the reader checks the Windows keys only for decoded Escape
  presses and adds Super while held. It never rewrites the byte stream.
  `TestVTInputEscape`, `TestWindowsKeyDoesNotRewritePaste` and
  `BenchmarkConsoleEscape` cover the parser and the native console.
- `NewCancelReader` asks a `CancelReaderSource` for a new cancelable view.
  A program that is not on a terminal, such as the shell a core hosts for a
  browser, gives each Bubble Tea input reader its own view of one input
  stream; the fallback reader would drop the bytes of a read that a cancel
  ends. `cancelreader_test.go` covers it.
- `terminal_renderer.go` can shift a row suffix only when it matches on
  whole-cell boundaries. Otherwise it overwrites the changed span. Its
  regression checks the displayed terminal cells, not just the renderer's
  cache.
- A region scroll ends with `CSI r` (`resetMargins`), not with the frame's
  own height. A terminal that grew while the frame was on its way kept the
  old bottom margin, and the next redraw scrolled the top of the screen.
  `internal/terminalvt/renderer_resize_test.go` checks the terminal's cells.

## Update

Diff the new upstream commit against the base version, apply it, reapply the
local changes, then run `make test` and the Windows input and VT replay tests.
