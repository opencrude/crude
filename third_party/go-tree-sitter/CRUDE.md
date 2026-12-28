# Crude native binding ownership

Upstream: `github.com/tree-sitter/go-tree-sitter` v0.25.0. The bundled C
runtime includes the upstream reset fix below; its MIT license is unchanged. This is a pinned Go module
replacement, not a second parser implementation.

Crude changes:

- Allocate in C and count the bytes that a thread holds (`HeldBytes`), so that a
  parse can have a memory limit. Upstream called Go for each allocation of the
  library. Its `SetAllocator` is gone; Crude never set another allocator.
  On macOS, only `allocator.c` requests Darwin extensions so the SDK declares
  the types used by `<malloc/malloc.h>` under the binding's POSIX flags.
- Give scanner states 64 spare bytes and drop a state that is still too large.
  Upstream asserts, which ends the process. The YAML scanner writes 1,026 bytes
  for 254 nested lists, so opening such a file ended the core and all sessions.
- Check the progress callback while `ts_parser__lex` skips unknown characters.
  Bash, Dart and Swift scanners can read to the end of the file for each one, so
  100 KB of NUL, backtick or `#` kept a core busy for minutes past the deadline.
  The loop counts its skipped characters apart from the parser's operations, so
  the parse loop still calls the callback when upstream does.
- Do not repeat an empty search for a pending subtree in `ts_parser__reuse_node`.
  Replacing a Dockerfile full of invalid tokens with line continuations made
  the parser walk the same stack of extras for each old leaf in one step.
- Limit the paths that one walk of the parse stack follows (`stack__iter`).
  Upstream limits only the paths at the same time. 100 KB of `%q(` in C made
  `ts_stack_pop_all` copy paths without an end, inside one step, where neither
  the progress callback nor a memory limit can stop it.
- Release every parser progress callback handle on return, including cancelled
  or invalid input, for UTF-8, UTF-16LE/BE and custom input.
- Retain query options in C memory for the complete cursor iteration. Release
  their Go callback and C storage when the cursor is closed or re-executed.
  Upstream retained Go callback handles indefinitely and kept a pointer to a
  Go-allocated options object past its cgo call.
- Release replaced logger handles and restore Logger from its actual Go handle
  instead of interpreting the opaque C index pointer as a function.
- Release custom-input C buffers, consistent with the UTF-8/UTF-16 paths.
- Treat an absent progress callback as no callback.
- Convert Windows debug-output handles to native handles in C, not through
  `unsafe.Pointer` in Go. Declare the duplicate's actual `int` CRT descriptor
  return type. The parser retains its duplicate and never closes the caller's
  original file. Debug-output tests require actual flushed graph content and
  run under the race detector's pointer checks.
- Make the upstream concurrent-clone test self-contained: its Rust CLI source
  fixture is absent from the published Go module. A 4096-function Rust source
  retains the workload and exact child-count checks, with all clones released.
- Expose `TreeCursor.NodeValue` for allocation-free traversal. It copies the
  current native node by value and borrows the same tree lifetime as `Node`.
  The regression compares both APIs over a real tree and requires zero
  per-visit Go allocations. No parser or C runtime behavior changes.
- Trim three upstream trailing-whitespace lines in `src/lexer.c` and
  `src/unicode/utf16.h`; no C token or license text changes.
- Backport Tree-sitter
  [`9ad096ef2206a132eaac96e10abfb0dabedefba4`](https://github.com/tree-sitter/tree-sitter/commit/9ad096ef2206a132eaac96e10abfb0dabedefba4):
  clear `canceled_balancing` in `ts_parser_reset`. Reset already releases the
  finished tree; keeping that flag makes the next parse abort while trying to
  resume it. `syntax/TestSyntaxResetAfterCancelledBalancing` reaches this state
  deterministically and reparses through Crude's syntax entry point.

`callback_lifetime_test.go` observes actual Go-object reachability after owner
release and forces GC between query exec and iteration. Its ten cases all
failed against the unchanged upstream code. Keep the upstream suite and these
regressions passing when changing or replacing this dependency.

Native parsers/cursors remain single-owner objects. The binding does not
authorize concurrent calls, omit Close, isolate scanner crashes or establish
cross-platform IDE acceptance.
