# Clean Room

> Status: Current reference — a session runs Crude in a microsandbox virtual machine with a copy of the folder; the host keeps the keys, audits every message and brings changes back only after review.

A clean room is Crude itself, running in a hardware-isolated virtual machine
with a copy of the workspace folder. The Crude on the host drives it over
[ACP](acp.md) through a trampoline that checks and records every message. The
agent in the clean room can edit its copy of the folder, run any command and
install packages. It cannot read or change the host's files, it never holds a
credential, and its changes reach the folder only when the person reviews
them and brings them back.

## Use

`/cleanroom` acts on the selected session ([session commands](session-commands.md#clean-room-cleanroom)).

1. **Enter.** On a session whose main agent uses a model account, `/cleanroom`
   asks for the network: **No network**, **Package registries only** or
   **Full network**. Crude saves a clean room account for the session's
   account and selects it for this session. The conversation continues: the
   next message starts the clean room with the earlier history.
2. **Work.** The tab and the footer show the clean room badge with its network,
   for example `Clean room · no network`. Crude reads the badge from the
   session's saved account on the host. Nothing that the clean room sends can
   change it.
3. **Review and bring back.** `/cleanroom` > **Review changes and bring them
   back** lists every change with its line counts. **Show changes** opens the
   whole review with diffs. **Bring back** writes the changes in one
   transaction after a restore point. Changes to files that need a second look
   (see [Review](#review)) come back only with **Bring back all**.
4. **Leave.** `/cleanroom` > **Leave the clean room** selects the session's
   account again, with the same model. The clean room keeps its changes until
   the next review or until it is deleted.
5. **Delete.** `/cleanroom` > **Delete the clean room** stops its agents and
   deletes the machine with its disk. The audit log stays.

A folder has one clean room, shared by its sessions. Each start writes the
configuration again, so a session can add its account to a running clean
room. The network of a clean room is fixed when Crude makes it: a session
that asks for another network gets **Delete and make new** or **Use the
current clean room**.

## Where it runs

| Host | Virtual machine |
| --- | --- |
| Linux (x86-64, Arm64) | KVM. The account needs `/dev/kvm`. |
| Windows 11 (x86-64, Arm64) | Windows Hypervisor Platform. |
| macOS on Apple silicon | Hypervisor.framework. |

An Intel Mac and other systems cannot run clean rooms, and Crude says so.
There is no fallback: when the computer cannot start the virtual machine, the
turn fails with the reason, for example a missing KVM device. Crude never runs
a clean room session on the host instead.

The machines run on [microsandbox](https://github.com/superradcompany/microsandbox)
(libkrun). Crude uses `msb` from `PATH` when its version is at least the pin.
Otherwise it downloads the pinned release into its data folder and checks the
archive's SHA-256 before it unpacks it. `agent/cleanroom/runtime.json` pins
the release, the checksum of each platform's archive, the base image
(`buildpack-deps:bookworm-scm`), the machine size (4 CPUs, 4 GiB memory,
16 GiB disk) and the package registries. `TestMicrosandboxPinIsCurrent`
compares the pin with microsandbox's newest release and the release's own
digests.

The program in the machine is Crude for Linux. On Linux it is the running
program itself. On Windows and macOS Crude downloads the Linux package of the
same release and checks it against the release's `SHA256SUMS`. A source build
on those systems names a Linux build in `CRUDE_CLEAN_ROOM_GUEST`.

## How it works

```
host                                              virtual machine
────                                              ───────────────
Crude core ── agent harness ── trampoline relay ═ msb exec ═ launcher ── crude --acp
                │                    │                          │
                │                audit log                     forwarder (127.0.0.1)
                │                                               │
                └── model relay ◄══ Unix socket / named pipe ═══ vsock
                      │
                  account's server, with the host's credentials
```

- **Mounts.** The machine gets three read-only mounts: the Crude program, the
  clean room configuration, and the folder. The launcher copies the folder
  into the machine's own `/workspace` on the first start and records a
  baseline of every file. The machine never writes to the host's disk.
- **Session relay.** The harness talks ACP to the trampoline relay
  (`agent/cleanroom/relay.go`), which talks to `crude --acp` in the machine.
  The relay records each message in both directions before it moves on.
  - The harness offers the clean room no file system and no terminal, and the
    relay removes them from `initialize` again.
  - The harness gives the clean room none of Crude's own tools and none of the
    host's instructions: the Crude in the machine has its own. The relay also
    empties `mcpServers` in every request that opens a session.
  - The clean room may ask permission questions and fill forms
    (`session/request_permission`, `elicitation/create`) and send session
    updates, for the sessions that the host opened. Every other request is
    refused and answered by the relay, so the harness never sees it. File and
    terminal requests are refused this way.
  - An answer to a request that the host never sent is dropped.
  - Each refusal shows in the running turn as a failed step, for example
    "The clean room asked to read “/home/me/.ssh/id_ed25519” on this
    computer. Crude refused". A refusal is never silent.
  - A message longer than 10 MiB ends the connection.
- **Model relay.** Crude in the clean room holds the granted accounts without
  credentials. Each account's address points to the launcher's forwarder on
  the machine's loopback port. The forwarder carries the request over vsock
  to the host's model relay (`agent/cleanroom/models.go`), which removes any
  credential header that the request names, adds the account's own
  credentials (and refreshes OAuth), and streams the answer back. A grant is
  a random token per account and start. A request with another grant, an
  unclean path or a method other than GET or POST is refused.
- **Configuration.** The host writes Crude's configuration for the clean room
  at each start (`app/cleanroom.go`): only the granted accounts, without API
  keys, OAuth tokens or headers; no capabilities, network or turn-log
  settings; no shell override; updates off. ChatGPT accounts get a
  placeholder token that the relay replaces.
- **Lifecycle.** The machine starts with the first agent of the folder and
  stops when the last one ends. It keeps its disk. A review of a stopped
  clean room starts the machine for the question and stops it again. A killed
  machine loses no host authority: the next message starts it again.

## Network

| Setting | Rules |
| --- | --- |
| No network | `--no-net`: no address at all. Model requests use the model relay, not the network. |
| Package registries only | No address except DNS and the registries in `runtime.json` (npm, PyPI, Go, crates.io, RubyGems, Maven, Gradle, NuGet, GitHub, Debian). microsandbox checks the host name of HTTPS requests with its own certificate authority in the machine. |
| Full network | The public internet. Private, loopback and host addresses stay closed. |

An account address can add hosts with `allow=`, for example
`acp:cleanroom?account=<id>&net=registries&allow=git.corp.example`.

## Review

The launcher reports the changes as one change set: added, modified and
removed files, each with the SHA-256 of the copied-in bytes. It follows the
folder's Git ignore rules, never reports `.git`, and skips symbolic links,
files over 16 MiB and change sets over 96 MiB, with the reason. The host
treats the answer as untrusted: it refuses the whole set when a path is not a
clean relative path inside the folder, names `.git`, appears twice, or has
the wrong digest or kind.

The host then checks each change against the folder:

- **Conflict.** The file changed or was removed on the host after the copy, a
  new file's name is taken, the path goes through a link, or the target is not
  a regular file. A conflicting change cannot come back.
- **Second look.** Files that the computer runs or reads by itself:
  `.envrc`, `.env*`, `.vscode/`, `.idea/`, `.devcontainer/`,
  `.github/workflows/`, `.gitlab-ci.yml`, `.husky/`,
  `.pre-commit-config.yaml`, `.gitattributes`, `.gitmodules`, `.npmrc` and
  `.crude/`.

Bringing changes back checks the folder again. If any reviewed file changed,
nothing is written and the person reviews again. Before the write, Crude
keeps a Local History safety snapshot of the files that change, or, without
Local History, a copy in the clean room's `backups` folder. Writes use the
workspace transaction; removals check the file's bytes first.

## Audit log

Each clean room has `audit.jsonl` in Crude's data folder
(`cleanrooms/rooms/<id>/audit.jsonl`, readable only by the user). One line per
ACP message in each direction, per model request and per lifecycle step
holds the time, direction, kind, method, id, session, size, decision
(`allowed`, `refused` or `rewritten`) and reason; a model request adds the
account, target host and path, status and answer size. The log never holds
message content or credentials. **About this clean room** in `/cleanroom`
shows its path.

## Limits

- The clean room sees the whole folder, including files such as `.env`. It
  cannot send them anywhere without network, but with **Full network** it
  can.
- Crude in the clean room has no MCP servers or skills of the host.
- Kill and restart reattach to the same machine; there is no snapshot or fork
  yet.
- Forms from the clean room show in Crude like other agent forms. Treat a
  form that asks for a secret with care.

## Tests

- `TestCleanRoomEndToEnd` in `agent/cleanroom` drives a hostile agent through
  the harness, relay, launcher and model relay on a test runtime: refused
  file, terminal and forged-session requests, no host secrets in the
  environment, the host's credential on the model request, a refused forged
  grant, review and delete.
- `TestCleanRoomInARealMachine` runs the same agent in a real microsandbox
  machine. It also checks that the agent cannot read the host's files by
  path, cannot write the read-only folder and cannot reach the network. CI
  runs it on Linux with KVM (`make test-clean-room-vm`).
- `TestCleanRoomChangesComeBackAfterReview` and
  `TestCleanRoomChangesStopWhenTheFolderChanged` in `workspace`, and
  `TestCleanRoomJourney` in `tui/viewmodel` for `/cleanroom`.
