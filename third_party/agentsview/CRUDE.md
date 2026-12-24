# AgentsView session readers

Upstream: https://github.com/kenn-io/agentsview at `v0.51.0` (MIT; see LICENSE).
Go module checksum: `h1:v18A4mjmd2OeLcH9WngPNArON7/jHPTQ0DWlvb26bSk=`.

`internal/parser` moves to `parser` without import rewrites. Only the supporting
runtime packages, project identity types and billing identifiers are retained.
The app, archive database, build tools, upstream tests and pricing catalog
are omitted. The module files are pruned and `parser/crude_test.go` is local.

`scripts/agentsview/opencode.patch` retains the original OpenCode v1 tool
part on `ParsedToolCall.PartJSON`. The normalized call omits its output
and unknown metadata. Treat this field as sensitive transcript content.

Run `python3 scripts/agentsview/extract.py NEW_DIRECTORY` from Crude with
native cgo enabled. Review the diff before replacing this directory. To update,
review the pin, checksum, selected files, patch and tests first.

Use `go.kenn.io/agentsview/parser` with a local module replacement. These
readers normalize transcripts. Their output alone is not a lossless archive.
Use private, consistent snapshots for SQLite sources: read-only connections
can update shared memory. The upstream Cursor size filter and Claude saved
result truncation also make this unsuitable as the sole archival source.
