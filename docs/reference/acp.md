# Agent Client Protocol (ACP)

> Status: Current reference — Crude drives other agent programs with ACP, other programs drive Crude with `crude --acp`, sessions move between them, and a clean room runs Crude in a virtual machine over ACP.

Crude speaks the [Agent Client Protocol](https://agentclientprotocol.com)
(ACP) in both directions. ACP replaced the MCP gateway that Crude had before:
Crude no longer starts an MCP server for other agents. MCP stays for the tools
that Crude itself uses ([capabilities](capabilities.md)).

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

`/import` lists the sessions that an agent account holds for the current
folder (ACP `session/list`) and opens the selected session as a new Crude
session ([session commands](session-commands.md#import-import)). Crude replays
the agent session, records each message, tool call and plan as ordinary
transcript rows, and binds the new Crude session to the agent session. The
next message continues the same agent session in the agent program, so the
agent keeps its full context and nothing is sent twice. If the agent can no
longer resume that session, Crude starts a fresh one and sends the imported
history.

An agent session goes into Crude one time: the list marks a session that a
Crude session already holds, choosing it opens that Crude session, and the
core refuses a second import. Removing the Crude session removes the link.
Import only reads the agent's history; the agent keeps its own store.

An imported session is an ordinary Crude session. To continue it with a
Crude model, change the main agent's account in `/settings`.

Tests: `TestImportedAgentSessionContinuesInTheAgent` in `agent/harness`, and
`TestImportedConversationIsTheSessionTranscript` and
`TestAgentSessionIsHeldByOneCrudeSession` in `agent/session`.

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
- Prompts with text, images, files and resource links. The answer, thinking,
  tool calls with their edits, and the plan stream as session updates.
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
lists the base and every local change. The root `go test ./...` does not
enter replacement modules, so `make test-acp` runs the SDK suite, its
generator tests, and the `agent/harness` and `agent/acpserver` tests with the
race detector. The Agent Client Protocol job of the Conventions workflow runs
it.
