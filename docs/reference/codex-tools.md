# Codex tool adapters

> Status: Current — native patch and command interfaces integrated with Crude.

## Selection and ownership

`agent/codexio/` is first-party code copied from `fgn/applypatch` commit
`95ed66f6d36a575b00001f2e27aedc1ec7455812`, adapted against OpenAI Codex
`aa380897f67b91e1a47d530d7286d497b6726d3f`. There is no external Go module or
vendor directory. The package retains upstream MIT/Apache-2.0 notices, attribution,
upstream tests, and the 1,558-case recorded Rust-reference corpus.

A case-insensitive `gpt` in the effective model ID selects the native profile.
Each child resolves its own model. `write_file` and `edit_file` are replaced by
one complete `apply_patch` tool. Other models keep their existing editor tools.
Explicit tool and filesystem policies remain separate from the patch language:
a missing standalone `move_file` does not remove move-with-edit from patches.
Read-only roles do not gain filesystem writes. All write-capable roles use the
same engine, not smaller role-specific implementations.

Crude does not embed or select vendor behavioral prompt templates. The root
`agent/prompt/` package supplies the same canonical policy to GPT, Claude, Gemini,
routed and local models; escaped user profile instructions are a lower-priority
overlay. The owner map and development checklist live in
[model prompts and project guidance](prompt-architecture.md). Do not restore
an agent/codexio/prompts/ tree, model-family base-prompt selection, or an `agent/` forwarding
API to implement a native tool. Codex-specific behavior is limited to the tool
and wire interfaces in this document. The native patch grammar and tool
description remain authoritative when `apply_patch` is offered. Prompt caching
remains workspace-scoped and is cleared when the workspace changes.

## Patch contract

On Responses and Codex endpoints, `apply_patch` defaults to a custom/freeform
tool with the upstream name, description, and Lark grammar. A gateway that
explicitly rejects the custom tool type gets the JSON function form instead.
Chat Completions, Anthropic,
Gemini and Ollama endpoints, including third-party gateways, receive an ordinary `apply_patch`
function with a required string `input` parameter; these endpoints reject
`tools[n].custom`. The Chat adapter wraps patch text in JSON on the wire and
unwraps it on receipt. Execution and persisted history still use raw patch text,
so switching between Chat and Responses does not corrupt replay. Chat function
calls do not enforce the upstream Lark grammar server-side; the host validates
the patch before mutation. Other unsupported wire protocols fail explicitly.

The engine supports add, delete, update, move-with-edit, destination overwrite,
multiple operations on the same path, multiple hunks, context/EOF markers,
lenient whitespace and Unicode matching, no-op success, and partial application.
Both upstream reconstruction modes are available; the integrated tool selects
`PreserveLineEndings`. `NormalizeToLf` retains the upstream algorithm, including
its trailing-empty-line sentinel. Syntax is validated before the first mutation.
Incomplete streamed calls cannot execute merely because their text happens to
form a syntactically complete patch.

`fileio.Editor.ApplyCodexPatch` owns the filesystem application under the shared
mutation lease. Paths resolve against the session workspace without rewriting
patch input. Absolute paths are supported. Every committed write/delete records
its exact preimage and postimage under `apply_patch`, including both sides of
move-overwrite and operations preceding a later failure. The existing history
service supplies scoped undo. Unrelated changes and source preconditions remain
protected. Existing symlink/hardlink and tracked-size policies still apply;
remote environment IDs require an actual configured environment rather than
being silently redirected to the local filesystem.

On Windows, a completed `read_file` has closed its handle. Text, media,
document conversion, preview and grep readers allow delete sharing while they
are open. An overlapping compatible reader can keep reading the old file while
an atomic patch publishes the new one; a reader that denies delete sharing or
a read-only or inaccessible target still prevents the patch. A new path uses
no-replace publication even if another writer creates it after the last
precondition check. Local History receipts and editor disk reconciliation keep
their ordinary conflict and undo rules for both workspace and authorized
external paths.

Patch results retain the upstream success summary and add real multi-file diffs
for the transcript. Partial failures display both the error and committed diffs.
No-op successes remain ordinary visible results, not fabricated diff cards.
Human permission grants cover every operand and operation; a grant for an
update does not implicitly approve deletion or an outside move destination.

## Runtime integration

GPT command-enabled agents also receive native `exec_command` and `write_stdin`
interfaces. These use the existing per-agent command manager and the agent
command shell from Settings › Agents, with an explicit `shell` argument for
another installed shell and login selection, pipes or PTY, numeric session IDs, yielding, stdin continuation,
output budgets, cancellation, and shutdown ownership. Unix uses PTY and Windows
uses ConPTY; Windows runtime behavior requires Windows verification beyond
cross-compilation. Existing command tools remain available. Requests for
escalation and interactive input pass through the permission system.

GPT `update_plan` uses the upstream step/status snapshot schema without a
revision field. The adapter writes the existing declarative plan store;
IDs/revisions are host-owned and
removed steps remain cancelled in the audit record. The model does not have to
invent Crude-specific plan IDs to follow its upstream guide.

`multi_tool_use.parallel` uses the same execution and permission pipeline as
individual tools. Chat Completions, Responses, Codex, Anthropic and Ollama all
encode it as the
ordinary function `multi_tool_use_parallel`; OpenAI reserves the `multi_tool_use`
namespace. The adapters map this exact function name to the canonical execution
identity on receipt, including streaming and replay. No raw JSON rewriting or
protocol fallback is involved, and switching protocols never rewrites persisted
calls. Actual application tool namespaces remain supported by Responses.
Independent reads and read-only commands execute
concurrently; permission-producing calls serialize their prompts. Batch results
remain ordered, durable, and disclose child errors rather than claiming success.
An unavailable tool, nested batch or invalid child argument is a failure of
that entry, not a reason to discard independent calls. Ollama results include
the wire tool name matched by call ID, not by completion order.

## Codex video delivery

The ChatGPT subscription endpoint and the OpenAI Responses API have different
video interfaces. `agent/provider/codex_video.go` discovers the first-party
`video_understanding.video_view` tool in the signed-in account's Codex Apps
catalog. It checks the connector identity and input shape. The app is separate
from the Responses `video_read` tool type. No other connector is published or
called. No Codex CLI installation is required.

Only a direct, interactive root with file reads, creation permission and
the enabled media inputs can request hosted reads. `video_read` defaults to
local decoding. Its optional `source: "codex"` selects the hosted app after
discovery. A human must approve the exact original before the first upload.
Approval, denial, unsuccessful upload attempts and the hosted file reference
are scoped to the current run and connection. The app uses captured bytes,
never a model-provided path, URL or hosted file pointer. It does not expose
signed URLs in the transcript. A denied upload or unavailable view returns a
tool error; a local result never claims to come from the hosted service.

Hosted reads support metadata, timed frames up to 60 fps, and audio. For
cropping or faster sampling use the local reader. See [settings](settings.md)
and [live acceptance](../guides/validation.md#live-diagnostic-acceptance).

## Verification and limits

Run `go test ./agent/codexio ./workspace/fileio ./agent/provider ./agent ./agent/session ./agent/tools ./workspace`
and the TUI projection suites. Tests cover source preservation, strict-mode
absence, multi-file moves/overwrites, partial failure, raw tool replay, mixed
model profiles, child ownership, permission denial/grants, durable snapshots,
and production message-scoped undo.

The optional live reference tests accept `CODEX_APPLY_PATCH_BIN`, an executable
accepting the patch as its sole argument. A wrapper around a Codex CLI binary
can invoke `codex --codex-run-as-apply-patch "$@"`. Run:

```sh
CODEX_APPLY_PATCH_BIN=/path/to/apply_patch PARITY_CASES=5000 PARITY_SEED=726492 \
  go test ./agent/codexio -run 'TestCodexParityLive|TestNormalizedModeLiveParity' -v
```

The recorded corpus is deterministic and runs without Rust or network access.
Live differential tests compare success/failure and final bytes, not model
quality. This integration does not claim to implement every optional Codex
service (remote environments, hosted search, plugins, or model-side services),
or guarantee identical performance across different models/providers.
