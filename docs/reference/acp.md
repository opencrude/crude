# Agent Client Protocol (ACP)

> Status: Current reference — Crude drives other agent programs with ACP, other programs drive Crude with `crude --acp`, and sessions move between them.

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
- **Sessions move.** The sessions of agent programs stand among the earlier
  agents of Crude. One click opens one, and it goes on in Crude or in its program.

## Crude drives an agent program

Package `agent/harness` is the ACP client. Knowledge about agents is data:
`agent/harness/registry.json` is a snapshot of the official ACP agent registry,
`agent/harness/launchers.json` names the package managers that can install an
agent from a package, and `agent/provider/agent_programs.json` says how each
agent asks for approval and takes the models of a Crude account. The code
names no agent. Crude downloads the registry at most once a day, through Crude's
network settings, and again when an account names an agent that its copy does
not have. The snapshot stays the fallback.

### Agent accounts

Add an agent in **Settings > Accounts**. The account has the protocol `acp`
and one of two addresses:

```
acp:<registry-id>                              an agent from the registry
acp:command?path=<program>&arg=<a>&env=K=V     any program that speaks ACP
```

Both take `account=<id>`: the agent then uses the models of that Crude
account ([models from an account](#models-from-an-account)).

Registry agents include Claude Agent (`acp:claude-acp`), Codex
(`acp:codex-acp`), Gemini CLI (`acp:gemini`), GitHub Copilot, Cursor,
OpenCode, goose, Amp, Qwen Code, Kimi, Cline, Factory Droid, Auggie, Kiro,
Mistral Vibe, Junie, Kilo and Devin. `acp:crude` starts another Crude with
`--acp`. Crude starts the version that it installed itself, then a program on
`PATH`, and otherwise installs the registry's binary for this platform or the
agent's package. Installs are in `~/.crude/agents/installed`, one folder for
each version, and are made in a staging folder first, so a stopped install is
never used. An older version starts at once while Crude installs a newer one
beside it.

### Models from an account

An agent program can work with its own sign-in or with an account of Crude
(**Models from** in the account settings). With an account, one change of the
key, the address or the model in Crude applies to all agents that use it, at
their next turn.

- `agent_programs.json` holds for each agent the arguments, variables and
  files that connect it to an account with an HTTP model API. Texts in it are
  templates with the values of the account (`.Root`, `.V1`, `.Key`, `.Model`,
  `.HeaderLines` and others). Files hold no key: they name a variable.
- A program from `acp:command` can use the same values in its `env` values,
  for example `env=OPENAI_API_KEY={{.Key}}`.
- When only a setting in the person's own folder of the agent decides about
  the sign-in, the agent gets a folder of its own. Crude's changed files are
  in it, and everything else is a link to the person's files, so their
  extensions, skills, memory and sessions stay. Crude never changes the
  person's own agent settings.
- An account with a browser sign-in cannot give its models to an agent
  program. That sign-in belongs to Crude.

Without an account, the agent keeps its own login and model calls. Its models
come from the agent's model option, and the model `default` leaves the choice
to the agent.

### What a turn does

A turn of a role that uses an agent account goes to the agent program. The
agent process stays open in a pool and serves the next turn of the same
session. The person works as with a model of Crude: the same composer,
approvals, tool rows, plan, subagents, undo and history.

The program starts in a private folder, not the core's home folder. Some
programs scan that folder before they answer the first request. Model
discovery uses the private folder too. Each real session still receives its
own project folder over ACP.

- **Crude's own tools.** The agent gets all tools of Crude from a tool server
  named `crude` (`agent/mcptools`), over HTTP on this computer with a secret
  address, or over `crude --agent-tools` for an agent that takes only stdio.
  A call runs as a tool of Crude: Crude's approval, one row and Crude's
  result, whatever form the agent uses to report it. A tool that runs longer
  than the agent waits goes on, and its result reaches the agent later. Some
  agents, such as OpenCode, keep one tool server for a folder and use it for
  every session in it. The server then gives each call to the turn of the
  session that the agent names in the call. When the agent names none, as Kilo
  does, the call goes to the turn in which the agent announced it. An address
  answers until the last session of the folder closes. An agent that reads tool
  servers only from its own settings, such as Cline, gets a program and a
  settings file for each session (`tool_file` in `agent_programs.json`).
- **Instructions.** Crude's system prompt and the project guidance go to the
  agent as its system prompt, or once before the first message when the agent
  takes none. Memories, notices and messages of other agents reach it as they
  reach a model of Crude: before a prompt, and with the result of a Crude tool
  while it works. A picture goes to the agent as a picture. Cline says that it
  takes pictures but drops the ones in a prompt (`no_pictures` in its program
  data), so its model opens them with `read_file`. The message names the
  path of any other attachment that the agent cannot take, and a video comes as
  pictures of it.
- **Steering.** An agent that takes input during a turn gets it at once. Any
  other agent gets it with the result of its next Crude tool, or is stopped
  after its own tool call and gets it as the next prompt, so no work is lost.
  A memory or a notice that Crude finds during a turn never starts another
  answer: it goes with the next tool result or the next prompt.
- **Prompts.** Crude sends only the conversation that the agent does not hold
  yet. After a rewind or a change of account, the agent starts a fresh
  session with the earlier history. The same happens when the agent refuses two
  prompts in a row in a session that it kept, for example because the session
  names a model that the agent does not have now.
- **Files and terminals.** The agent reads and writes files, and runs
  commands, through Crude. Edits show as Crude edits with their line counts,
  are in Local History, and never run at the same time as an edit of another
  agent. Commands run in Crude terminals. An agent that uses a shell of its own,
  such as Codex, sends the output with its tool call, and the row shows it. An agent with `own_reads` in the
  data reads files itself, because it cannot make a new file when the client
  reads for it.
- **Permissions.** Crude sets the agent to its mode that asks, and then
  decides itself: Manual, Auto Review, YOLO and Plan mode work as for a model
  of Crude. A question that remains is a Crude approval with the agent's own
  choices. **Always** is a promise of Crude, so it holds for all agents.
  For a call of Crude's own tools the person gets only the question of Crude,
  when the tool runs. Each question has an id of its own.
- **Questions.** An agent that asks with Crude's own question tool goes on, as a
  model of Crude does, and gets the answer as the person's next message.
- **Forms.** A form of the agent (ACP elicitation) shows as Crude questions.
  The answers go back to the agent. Crude declines a form with a field that it
  cannot show.
- **Plans, compaction and usage.** Plan entries become the Crude plan. When
  the agent makes its conversation shorter, the transcript says so. Token
  usage and cost go to Crude's usage figures. [Account usage](account-usage.md)
  can also show the program's quota pools. Only a live connection that
  advertises `quota` receives `quota/status`. A `quota/status_update`
  replaces the snapshot, including when it is empty. The plan in a session
  update is the task list, not a billing plan.
  [agent.compact](control-contract.md#agent-context-compaction) can run the
  program's `/compact` between prompts. It checks the command list of that
  live session, not the saved suggestions. It does not start a program,
  grant tools or send ordinary text if the command is missing. Only a
  completed compaction update confirms success. A normal prompt reply alone
  does not confirm that the program shortened its context.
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
- **Commands.** The agent's own commands, such as `/review`, are in the
  composer's list, in a group after Crude's commands
  ([session commands](session-commands.md)). A command goes to the agent alone,
  because agents read one only at the start of a prompt; what Crude has to
  say goes with the next message. A command that the person sends during a
  turn waits for its end. Crude keeps the last list of each agent and folder
  in `~/.crude/agents/commands.json`, so the list is there before the first
  message.

Tests: `TestRunnerDrivesAnACPAgentThroughAFullTurn`,
`TestRunnerResumesTheAgentSessionInANewProcess`,
`TestRunnerStartsAFreshSessionWithHistoryAfterARewind`,
`TestRunnerDeniedPermissionStopsTheEdit`, `TestAgentFormIsAskedAsCrudeQuestions`,
`TestRunnerShowsPlanUpdatesAndCompaction`,
`TestCatalogRefreshAddsNewAgentsAndKeepsTheSnapshot`,
`TestResolveDownloadsTheRegistryForAnUnknownAgent`,
`TestInstalledProgramComesBeforeTheTerminals`, `TestAgentUsesCrudesTools`,
`TestSteeringReachesAWorkingAgent`, `TestAgentGetsCrudesInstructions`,
`TestAgentUsesTheKeyAndModelOfAnAccount`, `TestShareHomeKeepsThePersonsFolder`,
`TestAgentCommandGoesAlone`, `TestAgentCommandWaitsForTheTurn`,
`TestSharedToolServerServesEachSession` and
`TestMemoryDuringATurnStartsNoSecondAnswer` in
`agent/harness`; `TestAgentsGetTheModelsOfAnAccount` in `agent/provider`;
`TestAgentCommandIsAMessage` in `tui/input`.

## History import

Crude reads the sessions of other agents in two ways, and keeps both
([session commands](session-commands.md#import-import)):

1. **From the agent's own files**, without starting the agent and without an
   account. This is the default.
2. **From the agent program over ACP**, which lists and replays its sessions
   itself (`session/list` and `session/load`). This reaches an agent whose
   files Crude cannot read.

The optional `shellport.HistoryIndex` reads disposable metadata from one index
per core. Startup and every attached workspace share the same owner. `HistoryBrowse` and `HistoryFolders` read an immutable snapshot,
not the agents' files. Only `HistoryRefresh` discovers stores. Overlapping
requests share a scan. The first refresh makes the newest page available
before finishing each store. Small updates append changed rows; removal or
compaction replaces the checkpoint. A damaged cache is rebuilt on demand.
It never authorizes a file read, a workspace or an agent launch.

The index reads a bounded header for Claude, Codex and Pi JSONL transcripts.
For formats without a distinct header it takes the reader's session metadata
and first user text. Codex writes its instructions and tools before the first
prompt, so its header can take 1 MB. An entry names its parent (`Entry.Parent`)
when a subagent ran it. A session without a message of a person is not an
entry. `HistoryBrowse` leaves out the sessions that Crude started itself over
ACP (`session.WithoutOwnHistory`): their chat is already in Crude. A database and WAL form one change unit: after a
change the store is listed again, and only the sessions that changed are read.
A session in a database has its own time, not that of its file or project, and
its locator names the agent's own folder, never the private view. The index
keeps metadata, not transcript bodies, credentials or program arguments.
An explicit literal program home from a saved ACP command can add a store.
A matching account, installed program and existing folder do not prove that
the program supports loading or resuming a session. No agent starts to
answer these questions.

The startup browser uses application [history settings](settings.md#sessions-of-other-programs).
Attached browsers also apply their workspace switch. A changed filter takes
effect before paging, counting and grouping cached entries. Refresh discovers
new directories; a missing extra directory is a `missing` problem for that
source, not a failed refresh. An extra directory grants no ACP association.
`sessionimport.Sources()` supplies the built-in IDs, names and registry agents
without reading the host or making an RPC.

Files are read with the [pinned AgentsView readers](../../third_party/agentsview/CRUDE.md).
`agent/sessionimport/sources.json` names the agents, the AgentsView reader of
each store and where each store is on each platform. Crude's copy of the
readers keeps what an import needs whole (`scripts/agentsview/crude.patch`):
no record, saved output or transcript is cut at a size, each message keeps
the source records that it was read from, and an output that the agent saved
apart from its session is read in place of the shortened text that its model
got. A SQLite store is read through a private view in `~/.crude/store-views`
(`storeView`): a copy of its write-ahead log beside a second name of the same
database file, which the readers open read-only. Nothing copies a database of
many gigabytes, a running agent is not disturbed, and a source file is never
written. A database without a write-ahead log, on another disk or on Windows is
copied whole, and a listing then waits 20 times as long as the copy took before
the next one. A read checks that the database stayed the same, and starts again
when the agent moved its log into it. A process has one view of a database at a
time, since SQLite keeps one index of the log for a file.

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
import save one session, and a retry finishes an interrupted one.

Opening a chosen session through `HistoryLatest` does not save it, start an
agent or accept input. Large, independently readable JSONL sources can open
on their newest complete records. Other sources open whole. Once the chat
opens, `HistorySave` verifies the same store, session and source version,
reads the full record and uses the existing import transaction. The index
never supplies the transcript to save. A changed selection requires a new
opening. Only ACP replay accepts an agent session ID at session creation.

The workspace import ledger records the indexed size and modification and
update times at save. Browse marks a saved chat current when these match,
when an older entry has no stamp, or when that chat owns the original link.
An unchanged digest reuses the saved chat even after a timestamp change.
A new digest saves a separate chat unless the previous chat owns the link;
then the save returns that owner. The earlier saved conversation stays intact.

A click on a chat of another program saves it without an opening
(`HistorySaveRequest.Newest`): it is read once, as it is now.
The save result gives the existing or new Crude ID, not an active session.
Normal session admission and authoritative hydration follow. The original
input owner retains any early draft and its attachments until admission;
there is no second submission queue and no dispatch against a partial chat.

`shellport.ImportHistoryBatch` runs the same open and save operations for
an explicit selection, in order. Progress identifies each attempted item by
its original position. A definite failure leaves later selections eligible.
Cancellation or an uncertain receipt stops the batch without replaying the
operation. Already saved sessions stay available. The batch opens no agent.

An ACP root's first nonempty `session_info_update` title is a fallback for an
empty workspace registry title. The registry stores it separately from the
agent name and the memory summary. It never replaces a summary title, changes
the activity clock or creates a memory. Incognito and Errand are excluded.

An agent program that loads a session over ACP replays it to Crude. Crude
records that replay in the same record: each message keeps its boundary and
`messageId`, every content block keeps its data, a tool result keeps the
agent's complete output and its raw output beside the text that the agent
shows, and plans and other updates are kept. ACP gives no message times, so
they stay unknown. Loading a session can change the agent's own files, so
Crude loads one only when the person chooses to continue it in that agent.

Continuing in the agent binds the saved Crude session to the agent session:
the next message resumes it in the agent program, so nothing is sent twice.
A normal program session that loses its old link can start over with the
conversation. A different ACP program starts normally with the imported
conversation. Registry identity or a configured store override, not the
account label, identifies the source program. **An explicit original-program
selection cannot fall back to a new session.**

`SetHistoryContinuation` applies to one open, saved chat between turns. It
checks the observed route revision and uses the ordinary session settings
transaction. A model change does not replace the transcript. Switching to
the original requires an unambiguous source in the selected program's store,
the same folder, the last acknowledged source digest and a retained message
boundary. A durable lease excludes another Crude writer. Crude cannot lock
out an independent copy of the program. A detected external change blocks
continuation. A failed attach never falls back to `session/new`.

The next ordinary ACP prompt quotes the turns the program missed. It does
not execute historical tools or submit old prompts one by one. Unsupported
attachments, a lost boundary, or uncertain delivery block a replay. The
watermark advances only after the program answers and Crude records the turn.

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
`TestAnotherAgentsSessionOpensAsAChat` in `tui/viewmodel`.

## Credentials

An agent account without **Models from** uses the agent's own login, the same
way as in its own terminal. Crude does not read, store, copy or send a
subscription credential, and it does not give one person's login to another
person. The agent program gets the environment of the Crude process, the
variables that its registry entry names, and the variables of its data entry.

An agent account with **Models from** gets the API key and address of the
selected Crude account in the environment of its process. The variables of
the agent's own login are left out, so that no request goes to the wrong
account. The key is not in a file, an argument, a log or an address.

When the agent needs a sign-in, Crude asks the agent to use its own sign-in
method. If that method needs a terminal, Crude shows the agent's own sign-in
command for the person to run. The vendor's limits, sign-in and terms stay
with the vendor.

What Crude does with the login of an agent, in short:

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
- Prompts with text, pictures, audio, files and resource links. Crude keeps the
  bytes with the session, as it keeps attachments of the composer. The answer,
  thinking, tool calls with their whole output and edits, and the plan stream as
  session updates.
- The command `/compact`. Other commands of the composer have a protocol method
  or are for a Crude window.
- A turn that waits for the person, for example because the model takes no
  audio, ends the prompt with the reason. The next prompt goes on.
- The modes Ask, Plan and Auto, and a model option with the models of
  Crude's accounts. A selection identifies both the account and the model.
  The reply reflects the saved selection even when two accounts offer the
  same model.
  A session does not wait for an account that answers late, such as an agent
  program on its first start. Its models follow as a change of the options.
- Crude's approvals as ACP permission requests. Crude's questions go to the
  client as forms when the client supports forms, and as permission
  requests when it does not.
- `session/cancel`. A prompt that arrives while another one runs replaces it.
- `_session/steering`: input for the turn that runs. The answer to
  `initialize` offers it as `_meta.steering`. The outcome is `injected`,
  `startedNewTurn`, or `promptRequired` when no turn runs and the client asked
  for no new one.

When the client ends without `session/cancel`, the turn goes on in Crude, as it
does when a window closes. A question of that turn waits in Crude's windows, and
the turn keeps its file claims until a person answers or stops it.

Crude keeps its own accounts, so `authenticate` has nothing to do.

Tests: `TestPromptStreamsTheAnswer`, `TestToolCallAsksForPermission`,
`TestCancelStopsTheTurn`, `TestNewPromptReplacesTheRunningOne`,
`TestSteeringJoinsTheTurn`, `TestListLoadAndResume`, `TestModesAndModel`,
`TestSwitchAccountWithSameModel`, `TestModelsOfASlowAccountFollow`,
`TestQuestionsByPermission` and
`TestQuestionsByForm` in `agent/acpserver`.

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
