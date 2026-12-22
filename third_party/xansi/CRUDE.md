# charmbracelet/x/ansi fork

Upstream: https://github.com/charmbracelet/x, module
`github.com/charmbracelet/x/ansi` (the folder name joins the repository and the
module names). Base version: v0.11.7 (the version required in Crude's
`go.mod`). The root `go.mod` replaces the module with this folder.

## Local changes

- `terminal_width.go` and `parser_decode.go`: string and byte-slice measurement
  follow the shared width profile probed by `bubbletea`
  ([terminal width](../../docs/reference/terminal-width.md)). Keep the Unicode
  table width of bare pictographs. Emoji sequences can be wide even when their
  first symbol is narrow. Exact terminal measurements take precedence.

- `Wrap` and `AppendWrapLineRanges` use the same grapheme and breakpoint
  logic. Punctuation, pending blanks and styled words must fit the line before
  they are emitted. Never drop punctuation to satisfy the width.

## Update

Diff the new upstream release against v0.11.7, apply it, reapply the
width-profile change, then run `make test`.
