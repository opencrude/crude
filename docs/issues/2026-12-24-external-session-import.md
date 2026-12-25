# Import external agent sessions into Crude

> Status: ACTIVE HANDOFF — [stable v1, Gate 3](../plans/stable-v1.md#gate-3-history-import).
> The readers are vendored. The product does not yet import external sessions.

## Assignment

Build one **Import sessions** workflow: find sessions, search their contents,
preview exactly what will be saved, import selected sessions and continue in
Crude. Browsing and importing must work offline without an ACP account or
an installed vendor CLI.
Cover Codex, Claude Code, Cursor (CLI and IDE), Gemini CLI, OpenCode, Kimi,
Factory Droid and Pi. Work from master. Coordinate the entry point with
[PR #20](https://github.com/opencrude/crude/pull/20); do not merge it, depend
on its branch or leave two import paths.

Start with one working path from a Pi transcript and one from an OpenCode
SQLite store through preview, save, restart, search and continuation. Use the
same path for the rest. Deliver in reviewable commits. The first two sources
are not the acceptance target.

## Starting point and ownership

- Read [the fork notes](../../third_party/agentsview/CRUDE.md) and
  [reader tests](../../third_party/agentsview/parser/crude_test.go). Run the
  [nested module checks](../guides/validation.md#gates). The root module has
  no dependency yet. With the first native consumer, require version v0.51.0
  of go.kenn.io/agentsview, replace it with `third_party/agentsview/` and
  import its public parser package. Keep the cgo reader and filesystem I/O
  on the core host, out of browser Wasm. Check the dependency and build cost
  before linking. Do not ship the AgentsView app, start its server or add
  another session database.
- Use the [provider registry](../../third_party/agentsview/parser/provider.go)
  for discovery and parsing. Supply roots and provider mappings as data.
  Inspect per-source errors, skipped records and completeness, not just the
  returned error. Track support by verified format and version, not by the
  number of registered factories. Maintain fixes through the
  [extractor](../../scripts/agentsview/extract.py) and reviewed patches.
- Extend the [workspace session lifecycle](../../workspace/session_lifecycle_operation.go)
  and [shell port](../reference/shell-port.md). Use one owner for cancellation,
  progress and stale-result rejection. Keep I/O, parsing and hashing off
  Update. Page discovery and previews. Switch workspace, disconnect or cancel
  without publishing a stale selection or leaving temporary data.
- Use the existing [session store](../../agent/sessiondb/),
  [context publication](../reference/adaptive-context.md#authoritative-context-publication)
  and [chat projection](../reference/chat-activity.md). Render imported and
  native rows through the same components. Do not feed imported events to a
  live tool dispatcher. An imported plan, child or command is historical
  evidence, not an instruction, approval, running job or charge.

## Integrity requirements

1. **Read only.** Use private, consistent snapshots. SQLite opened read-only
   changed the shared-memory file in an isolated OpenCode test. Account for
   committed WAL data. Run discovery and parsing on the snapshot, not the
   live database. Copying the main file alone can miss commits. Copying the
   files in sequence does not guarantee consistency. Detect source changes
   and retry or ask for a fresh export. Never checkpoint, migrate or write
   sidecars in the vendor store.
2. **Preserve evidence.** Keep source IDs and order, roles, text, calls,
   arguments, results, errors, diffs, plans, subagent links, attachments,
   original times, model, provider, usage, cost, workspace and unknown fields
   when present. Keep missing facts unknown. A display label is not an
   attachment. Copy selected evidence into Crude; do not retain a whole
   multi-session database for one selection. Do not fetch external links or
   follow untrusted attachment paths outside the reviewed source.
3. **Review before saving.** Show the source, destination, selected contents,
   sensitive-data warning and any omissions. Confirmation must apply to the
   reviewed snapshot. If it changed, require a new preview. Never report a
   partial read as complete. Do not log payloads.
4. **Publish once.** Persist imported provenance independently of account
   settings or live bindings. Distinguish providers, source profiles, sessions
   and revisions. Reimport of the same snapshot opens the existing copy.
   Surface changed history for review without overwriting local continuation.
   A failed or interrupted commit must not publish half a transcript, orphan
   attachments or consume the retry.
5. **Continue explicitly.** Preserve the imported record. Follow the
   [fork ownership rules](../reference/session-commands.md#fork-fork) for
   new work in Crude. Do not transfer credentials, pending actions or runtime
   state. Only an explicit [ACP resume](../plans/stable-v1.md#gate-4-native-acp)
   may reconnect to the vendor session. Never use live replay as a silent
   fallback for import.

## Acceptance

- [ ] Check in sanitized real fixtures and expected results from all eight
  providers. Record producer versions and how to reproduce them. Compare
  saved and reopened data to the originals, including byte-exact attachments
  and tool output. Test with the source no longer available.
- [ ] Cover the [ACP review regressions](https://github.com/opencrude/crude/pull/20#pullrequestreview-6499228684):
  adjacent distinct message IDs versus chunks of one message, a PNG, a 64 KiB
  result with a unique tail, and structured metadata alongside display text.
  Preserve OpenCode v1 `PartJSON`; verify v2 separately.
- [ ] Prove sessions beyond 1,000 are reachable. Exercise Cursor above its
  [10 MiB default](../../third_party/agentsview/parser/cursor.go), Claude
  [saved tool results](../../third_party/agentsview/parser/persisted_tool_result.go)
  above 16 MiB and long JSONL records. Fix proven loss at the reader boundary.
  Do not raise a constant, disable safeguards or truncate the archive. Bound
  memory and work, not the user's history.
- [ ] Compare the full source inventory and checksums, including sidecars,
  before and after preview, success, failure and cancellation. Exercise an
  active writer, corrupt and unknown formats, a missing workspace, concurrent
  imports, restart during save and retry. No duplicates or stale results.
- [ ] Search native and imported sessions together. Open a match, inspect
  complete tool output, copy text and continue with a different model. No
  vendor process starts. Verify keyboard, mouse and touch on desktop and a
  short phone grid using [visual capture](../guides/validation.md#visual-capture).
- [ ] Run focused, race, fuzz and repository checks. Measure dense-session
  memory, cancellation and input-to-paint against
  [Gate 1](../plans/stable-v1.md#gate-1-smooth-on-a-weak-machine).
  Attach measurements, captures and a per-source pass/gap table to the
  handoff. Update the release evidence and current references before closing.
