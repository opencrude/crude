# AgentsView session readers

Upstream: https://github.com/kenn-io/agentsview at `v0.51.0` (MIT; see LICENSE).
Go module checksum: `h1:v18A4mjmd2OeLcH9WngPNArON7/jHPTQ0DWlvb26bSk=`.

`internal/parser` moves to `parser` without import rewrites. Only the supporting
runtime packages, project identity types and billing identifiers are retained.
The app, archive database, build tools, upstream tests and pricing catalog
are omitted. The module files are pruned and `parser/crude_test.go` is local.

`scripts/agentsview/opencode.patch` retains the original OpenCode v1 tool
part on `ParsedToolCall.PartJSON`. Treat this field as sensitive transcript
content.

`scripts/agentsview/crude.patch` makes the readers keep what an import needs
whole. Each change is marked `(Crude)`; `parser/crude_evidence.go` holds the
shared helpers.

- No size limits: a record, a Claude saved output and a Cursor transcript
  are read whole (`maxLineSize`, `unlimitedPersistedToolResult`,
  `cursorMaxTranscriptBytes`).
- Source records: each message keeps the records that it was read from in
  `SourceRecords`, and `ParsedSession.SourceRecords` keeps the records that no
  message holds. Crude finds attachments in them and keeps unknown fields.
- Complete outputs: Claude, Gemini CLI, OpenCode, Pi and Kimi Code outputs
  that the agent saved apart are read, also after the agent's folder moved;
  `Shown` keeps what the model was given, and `ParsedSession.Gaps` names an
  output that is gone. Codex outputs come from the CommandExecution item.
- Facts: the model provider (`ModelProvider`), Kimi Code's served model and
  folder, Droid turn usage, Gemini CLI's folder and session context, Cursor's
  model, thinking and usage, OpenCode file changes (`Diffs`) and tool errors.
- No network: the S3 client is removed, so an `s3://` root reads nothing.
  `internal/consolewindow` is copied from go.kenn.io/kit (Apache-2.0, see its
  LICENSE) in place of the kit module.
- Notices go to `SetNoticeOutput`, not to the standard logger, which writes
  to the terminal that Crude draws on.

Run `python3 scripts/agentsview/extract.py NEW_DIRECTORY` from Crude with
native cgo enabled. Review the diff before replacing this directory. To update,
review the pin, checksums, selected files, patches and tests first.

Use `go.kenn.io/agentsview/parser` with a local module replacement. Use
private, consistent snapshots for SQLite sources: read-only connections can
update shared memory.
