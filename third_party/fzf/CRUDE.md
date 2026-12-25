# Crude's copy of fzf

Version 0.65.2, packages `src/algo` and `src/util` only: the fuzzy matcher
that `text/textsearch` uses.

Changes:

- `src/util/util_unix.go` is not built for `GOOS=js`, and `src/util/util_js.go`
  replaces it. The original starts and signals processes, which the browser
  target does not have. The matcher is unchanged.
- Upstream tests are not included.
