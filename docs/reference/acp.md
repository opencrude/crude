# Agent Client Protocol (ACP)

> Status: Current reference — Crude drives other agent programs with ACP, other programs drive Crude with `crude --acp`, sessions move between them, and a clean room runs Crude in a virtual machine over ACP.

Crude speaks the [Agent Client Protocol](https://agentclientprotocol.com)
(ACP) in both directions. ACP replaced the MCP gateway that Crude had before,
which `crude --mcp` started for other agents. MCP stays for the tools that
Crude itself uses ([capabilities](capabilities.md)), and for apps such as
Gemini or ChatGPT on the web that drive a Crude agent through the MCP server
of an MCP client account ([MCP-driven agents](mcp-driven-agents.md)).

- **Crude drives an agent.** An agent program, such as Claude Code, Codex,
  Gemini CLI or OpenCode, is an account in Crude. Any role that takes an
  account (the main agent, a subagent role, a named profile) can use it.
- **An agent drives Crude.** An editor or another agent program starts
  `crude --acp` and uses Crude as its agent.
- **Sessions move.** `/import` opens a session of an agent program in Crude
  and continues it there.

## Crude drives an agent program

Package `agent/harness` is the ACP client. Knowledge about agents is data:
`agent/harness/registry.json` is a snapshot of the official ACP agent registry,
and `agent/harness/launchers.json` names the package runners (for example
`npx` and `uvx`) that can start an agent from a package. The code names no
agent. Crude downloads the registry at most once a day, through Crude's
network settings, and again when an account names an agent that its copy does
not have. The snapshot stays the fallback.

### Agent accounts

Add an agent in **Settings > Accounts**. The account has the protocol `acp`
and one of two addresses:

```
acp:<registry-id>                              an agent from the registry
acp:command?path=<program>&arg=<a>&env=K=V     any program that speaks ACP
acp:cleanroom?account=<id>&net=<policy>        Crude in a clean room
```

The third form runs Crude in a virtual machine with a copy of the folder, with
the models of the named account, through an audited relay ([clean room](clean-room.md)).
`/cleanroom` makes these accounts.

Registry agents include Claude Agent (`acp:claude-acp`), Codex
(`acp:codex-acp`), Gemini CLI (`acp:gemini`), GitHub Copilot, Cursor,
OpenCode, goose, Amp, Qwen Code, Kimi, Cline, Factory Droid, Auggie, Kiro,
Mistral Vibe, Junie, Kilo and Devin. `acp:crude` starts another Crude with
`--acp`. Crude uses the program on `PATH` when it finds one. Otherwise it
installs the registry's binary for this platform, or starts the package with
a launcher. The agent keeps its own login and model calls.

The models of an agent account come from the agent's model option. The model
`default` leaves the choice to the agent.

### What a turn does

A turn of a role that uses an agent account goes to the agent program. The
agent process stays open in a pool and serves the next turn of the same
session.

- **Prompts.** Crude sends only the conversation that the agent does not hold
  yet. After a rewind or a change of account, the agent starts a fresh
  session with the earlier history.
- **Files and terminals.** The agent reads and writes files, and runs
  commands, through Crude. Edits show as Crude edits with their line counts,
  and commands run in Crude terminals.
- **Permissions.** A permission request of the agent is a Crude approval, with
  the agent's own choices.
- **Forms.** A form of the agent (ACP elicitation) shows as Crude questions.
  The answers go back to the agent. Crude declines a form with a field that it
  cannot show.
- **Plans, compaction and usage.** Plan entries become the Crude plan. When
  the agent makes its conversation shorter, the transcript says so. Token
  usage and cost go to Crude's usage figures.
- **Bindings and resume.** Crude records which agent session belongs to a
  Crude session. A new process resumes or loads that agent session, so
  nothing is sent twice.
- **Nothing is cut.** A tool result keeps all of the output that the agent
  reports, and its raw output when that holds more. A Crude terminal keeps
  a command's whole output in a file until the agent releases it, and keeps
  it for the transcript after that; `terminal/output` returns the newest
  bytes within the agent's `outputByteLimit`, or all of them. The
  conversation that an agent did not see goes whole, with its images. Only
  when the agent reported a context window that it does not fit, the whole
  conversation goes as a file that the agent can read, linked in the prompt,
  with the newest part that fits half the window.
- **Commands.** The agent's own commands, such as `/review`, go to the agent:
  a draft that is only an unknown `/name` is sent as a message when the main
  agent of the session uses an agent account. Commands with arguments are
  sent as text in all sessions.

Tests: `TestRunnerDrivesAnACPAgentThroughAFullTurn`,
`TestRunnerResumesTheAgentSessionInANewProcess`,
`TestRunnerStartsAFreshSessionWithHistoryAfterARewind`,
`TestRunnerDeniedPermissionStopsTheEdit`, `TestAgentFormIsAskedAsCrudeQuestions`
`TestRunnerShowsPlanUpdatesAndCompaction`,
`TestCatalogRefreshAddsNewAgentsAndKeepsTheSnapshot` and
`TestResolveDownloadsTheRegistryForAnUnknownAgent` in `agent/harness`.

## History import

Crude reads the sessions of other agents in two ways, and keeps both
([session commands](session-commands.md#import-import)):

1. **From the agent's own files**, without starting the agent and without an
   account. This is the default.
2. **From the agent program over ACP**, which lists and replays its sessions
   itself (`session/list` and `session/load`). This reaches an agent whose
   files Crude cannot read.

Files are read with the [pinned AgentsView readers](../../third_party/agentsview/CRUDE.md).
`agent/sessionimport/sources.json` names the agents, the AgentsView reader of
each store and where each store is on each platform. Crude's copy of the
readers keeps what an import needs whole (`scripts/agentsview/crude.patch`):
no record, saved output or transcript is cut at a size, each message keeps
the source records that it was read from, and an output that the agent saved
apart from its session is read in place of the shortened text that its model
got. A SQLite store is read from a private copy with its write-ahead log, so
a running agent is not disturbed, and a source file is never written.

`agent/sessionimport` turns the readers' result into Crude's record:
messages in order with their ids, times, models, providers and usage when
the source records them, attachments with their bytes (found in the source
records), tool calls with their input and file changes, complete tool output
with the text that the model was given beside it, subagent sessions and the
workspace folder. Each message keeps its source records unchanged, so a
field that Crude does not map is kept as the source wrote it. What a source
does not have (a time, a folder, an output that the agent did not keep) is
reported as incomplete, never filled in.

An import saves the record in the new session's database (`imported_session`
and `imported_messages`, session format 8) and writes the transcript from it.
A message without a source time is marked as such. Assistant rows name the
source's provider and model and no Crude account, so nothing is billed again.
The import is built in a staging folder and moved into place; a record of
imports under a lock makes a repeated, concurrent, cancelled or interrupted
import save one session, and a retry finishes an interrupted one. The import
saves only the session that the person previewed: the record must have the
digest of the preview.

An agent program that loads a session over ACP replays it to Crude. Crude
records that replay in the same record: each message keeps its boundary and
`messageId`, every content block keeps its data, a tool result keeps the
agent's complete output and its raw output beside the text that the agent
shows, and plans and other updates are kept. ACP gives no message times, so
they stay unknown. Loading a session can change the agent's own files, so
Crude loads one only when the person chooses to continue it in that agent.

Continuing in the agent binds the saved Crude session to the agent session:
the next message resumes it in the agent program, so nothing is sent twice.
If the agent cannot open that session any more, Crude starts a new one with
the whole conversation and says so in the turn.

Tests: `TestFixturesReadWholeAndLeaveTheSourceUnchanged`,
`TestReviewCasesHoldOnTheReaders`, `TestAClaudeSavedOutputAbove16MiBIsReadWhole`,
`TestACursorTranscriptAbove10MiBIsReadWhole`, `TestOpenCode2RowsAreRead`,
`TestPagesCoverEverySessionOnceWithoutALimit`, `TestALargeSessionIsReadWhole`
and `TestARunningAgentsDatabaseIsReadFromACopy` in `agent/sessionimport`; `TestImportedHistoryKeepsItsSourceWhole`,
`TestEveryFixtureImports`, `TestConcurrentImportsMakeOneSession`,
`TestAnInterruptedImportIsFinishedOnRetry` and
`TestAReplayedSessionKeepsItsMessagesAfterARestart` in `agent/session`;
`TestAReplayedSessionKeepsEverythingTheAgentSent` and
`TestImportedAgentSessionContinuesInTheAgent` in `agent/harness`;
`TestHistoryImportBrowserPreviewsThenImports` in `tui/viewmodel`.

## Credentials

Crude starts the vendor's own agent program, and the agent signs in with its
own login, the same way as in its own terminal. Crude does not read, store,
copy or send a subscription credential, and it does not give one person's
login to another person. The agent program gets the environment of the Crude
process and the variables that its registry entry names, nothing more.

When the agent needs a sign-in, Crude asks the agent to use its own sign-in
method. If that method needs a terminal, Crude shows the agent's own sign-in
command for the person to run. The vendor's limits, sign-in and terms stay
with the vendor.

What Crude does with a credential, in short:

- It does not see one. The agent program signs in by itself, in its own
  process, with its own stored login or the variables of its own
  environment.
- It does not store, copy, log or send one. Identity and logs name an agent
  by its address, with the values of arguments and variables left out.
- It does not share one. Each person's Crude starts that person's own agent
  program; Crude has no server that relays a login.
- It does not go around a vendor limit. Rate limits, quotas, models and
  plans are the agent's, and Crude shows the agent's own errors.
- An import reads files that the agent stores on the person's own computer.
  It does not read a login file, and imported history stays on that
  computer.

## Other programs drive Crude

`crude --acp` talks ACP on its standard input and output. Package
`agent/acpserver` attaches to the Crude core like any other shell, so a
session that an ACP client drives is an ordinary Crude session: it shows in
Crude's windows, keeps its history, and uses Crude's accounts, tools,
approvals and settings.

A Zed configuration:

```json
{
  "agent_servers": {
    "Crude": { "command": "crude", "args": ["--acp"] }
  }
}
```

The server supports:

- `session/new`, `session/list`, `session/load`, `session/resume`,
  `session/fork` and `session/close`.
- Prompts with text, files and resource links. The server does not offer
  images or audio in its prompt capabilities. The answer, thinking, tool
  calls with their whole output and edits, and the plan stream as session
  updates.
- The modes Ask, Plan and Auto, and a model option with the models of
  Crude's accounts.
- Crude's approvals as ACP permission requests. Crude's questions go to the
  client as forms when the client supports forms, and as permission
  requests when it does not.
- `session/cancel`.

Crude keeps its own accounts, so `authenticate` has nothing to do.

Tests: `TestPromptStreamsTheAnswer`, `TestToolCallAsksForPermission`,
`TestCancelStopsTheTurn`, `TestListLoadAndResume`, `TestModesAndModel`,
`TestQuestionsByPermission` and `TestQuestionsByForm` in `agent/acpserver`.

## The SDK

`third_party/acp-go-sdk` is a copy of the official Go SDK,
`github.com/coder/acp-go-sdk`, moved to ACP schema 1.39.0. Its `CRUDE.md`
lists the base and every local change. A message line can be as long as
the connection's byte budget; a longer one is answered from its first bytes
(a request gets an error reply, a response fails its call) instead of
closing the connection. The root `go test ./...` does not
enter replacement modules, so `make test-acp` runs the SDK suite, its
generator tests, and the `agent/harness` and `agent/acpserver` tests with the
race detector. The Agent Client Protocol job of the Conventions workflow runs
it.
