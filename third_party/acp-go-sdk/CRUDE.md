# Agent Client Protocol Go SDK

Crude speaks the Agent Client Protocol (ACP) through this copy of the official
Go SDK, `github.com/coder/acp-go-sdk`.

## Base

- Upstream: https://github.com/coder/acp-go-sdk
- Base commit: `35272678141a7533a7dc58977ee419ceceb6af3b` on `main`
  (2026-11-24), after release `v0.20.0`. Upstream pins ACP schema `1.34.1` at
  this commit and `1.32.0` at `v0.20.0`.
- Schema: `schema/` holds the ACP schema `v1.39.0` files from
  https://github.com/agentclientprotocol/agent-client-protocol, tag
  `schema-v1.39.0` (commit `0514d64fa228df0b9def0446829d49046fc2e0f4`).
- License: Apache-2.0, kept in `LICENSE`.
- go.mod in the root module requires `github.com/coder/acp-go-sdk v0.20.0` and
  replaces it with this folder. The version number only names the base. The
  code is this folder.

The root `./...` glob of Crude does not enter replacement modules. Run the
suite here: `make test-acp` from the Crude root, or the commands below.

## What is not copied

Upstream's `.agents/`, `.github/`, release notes, migration notes, mise and
treefmt files are not copied. The round-trip corpus that upstream keeps under
`.agents/skills/verify-schema-bump/roundtrip/testdata/` is in
`testdata/roundtrip/`, and the tests read it from there.

`example/` is kept. Its agent is the fake ACP agent that the SDK's own tests
start, and Crude's conformance tests start it too.

## Local changes

1. **Schema 1.39.0.** `schema/` and `schema/version` are the 1.39.0 files, and
   every `*_gen.go` file is generated again from them. The stable methods
   `auth/status`, `session/options`, `session/set_title` and the
   `auth/status_update` notification lost their `Unstable` prefix
   (`AgentAuthStatus`, `AgentSessionOptions`, `AgentSetSessionTitle`,
   `ClientAuthStatusUpdate`). New stable types include `SubagentUpdate`,
   `StateUpdate`, `PlanUpdate` and `ErrorStopReason`. New unstable parts
   include `quota/status`, `UsageUpdate.cumulativeUsage` and the error codes
   `QuotaExceeded` (-32003) and `Overloaded` (-32001). `PromptResponse.usage`
   is gone from the schema.
2. **Reviewed stable changes.** The generator refuses an unstable merge that
   changes a stable Go type. Schema 1.39.0 has four such changes, and each one
   is correct. `schema/accepted-stable-changes.txt` lists them, one exact line
   each. `cmd/generate/internal/load.ReadAcceptedStableChanges` reads the file,
   and `stablecheck.Compare` takes the lines and refuses a listed line that no
   longer occurs, so the list cannot go stale.
3. **Nested decode errors on Go 1.27.** Go 1.27's `encoding/json` does not add
   the outer field to an error that a nested `UnmarshalJSON` returns. Upstream's
   tests fail there. The generated decoders now return
   `plainFieldError(err, v, b)`, which calls `qualifyNested` in
   `errors_path.go`. On the error path only, it decodes the members again to
   find the member that fails, and sets the outer type and the full field path.
4. **Go 1.27 type names.** `cmd/generate/internal/emit/presence_test.go`
   compares with the runtime name of `json.RawMessage`, which Go 1.27 prints
   as `jsontext.Value`.
5. **Tests for the new schema.** Tests that used the renamed types or the
   removed `PromptResponse.usage` use the new names and
   `UsageUpdate.cumulativeUsage`. `inbound_bench_test.go` lists
   `quota/status`. `duplicate_member_test.go` uses the new `IdleStateUpdate`
   shape.

6. **No fixed line limit.** Upstream reads with a `bufio.Scanner` that stops
   the connection at a 10 MiB line, so one large tool result or image ended
   the session. `linereader.go` reads lines of any length. A line up to the
   byte budget arrives whole; a longer one is read to its end without being
   kept, and `Connection.oversized` answers it from its first bytes: a
   request gets a -32603 reply, a response fails the call that waits for it,
   and a notification closes the connection as before. Tests:
   `TestLineReaderReadsLinesLongerThanItsBuffer`,
   `TestLineReaderSkipsALineOverTheBudget` and
   `TestLongNotificationsArriveWhole`.

## Update

1. Copy the new upstream tree here, without the files that are not copied.
   Move the round-trip corpus to `testdata/roundtrip/` and change the paths in
   the tests.
2. Put the wanted schema files in `schema/` and set `schema/version`.
3. Run `go run ./cmd/generate` from `cmd/generate` (see `cmd/generate/README.md`).
   If the generator refuses a stable change, read the change. Add its line to
   `schema/accepted-stable-changes.txt` only when the change is correct.
4. Keep each local change above that upstream does not have yet, and remove
   the ones that upstream now has. Update this file.

## Test

From this folder:

```sh
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
cd cmd/generate && go vet ./... && go test -count=1 ./...
```
