# Bubble Tea fork

Upstream: https://github.com/charmbracelet/bubbletea, module `charm.land/bubbletea/v2`.
Base version: v2.0.6 (the version required in Crude's `go.mod`). The root
`go.mod` replaces the module with this folder.

## Local changes

- `Program.SendContext` lets a retiring producer stop a synchronous handoff
  without stopping the whole program or spawning a helper goroutine.

- `View.FileDrops` registers OSC 72 URI-list drops with the renderer lifecycle.
  Local terminals also register as drag sources. On SSH, `RemoteFileDrops`
  disables source offers and requests bytes without exposing a machine ID.
  Disable registration on terminal release and restore it on resume.

- `WithRawOutput` in `options.go` and `tea.go`: the hosted browser shell
  uses a stream without a PTY. Its renderer must not assume a line feed also
  returns the cursor to column one. Keep the console defaults unchanged.

- `tty.go`, `tea.go`: wheel steps that arrive while the event loop is busy go
  to it as one run. It applies every step and draws once, after the last one,
  so a fast flick never waits for pictures that nobody sees.
- `host_turn_js.go`, `tea.go`: in a browser the event loop gives the page a turn
  every few milliseconds. Go returns its only thread when no goroutine can run,
  and an animation whose frame takes longer than its tick always has one that
  can: keys and network data then never arrived.
- `tea.go`, `cursed_renderer.go`: `View.Written` runs on the writer after the
  output of its view. Data that belongs to a frame, such as the content around
  the view of a touch screen, then never overtakes that frame.
- `width_probe.go`: probes the terminal's grapheme width behavior and shares
  one width profile with `xansi` and `ultraviolet`, so every layer measures
  text the same way ([terminal width](../../docs/reference/terminal-width.md)).
- `host_bidi.go`: negotiates the host terminal's BiDi mode
  ([bidi](../../docs/reference/bidi.md)).
- `WithPanicHandler` in `options.go` and `tea.go`: an observation hook in both
  recovery paths. Crude writes the panic and stack before terminal cleanup;
  the framework keeps its normal restoration and error result
  ([crash reports](../../docs/reference/crash-reports.md)).
- `cursed_renderer.go`: a three-slot, latest-frame mailbox gives the event loop
  and terminal writer exclusive cell snapshots. Conversion, resize, layout and
  comparison run outside the mailbox lock. Per-row generations preserve deltas
  across skipped presentations without per-frame allocation. Image resources
  travel with their exact frame; an older consumer cannot replace a newer raster
  request. The existing single writer still owns terminal output and teardown.
- `terminal_images.go`, `sixel_images.go`, `tea.go`: `NewSixelTile` accepts
  native-size document pixels on the drawing worker. `View.SixelCopy` opts
  into tracked, overlap-safe DECCRA on confirmed Windows Terminal connections.
  `WithSixelBackgrounds` prepares small transparent drawings for exact surface
  colors. Extract markers in one grid pass using all four bytes of the ID.
  Keep the pixel replay, damage and failure checks in the Sixel tests.

## Update

Diff the new upstream release against v2.0.6, apply it, reapply the changes
above, then run `make test` and the width and BiDi tests in this folder.
