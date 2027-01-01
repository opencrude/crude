# Administrator and root starts

> Status: Current — the core keeps the rights it starts with. Only a person can approve additional access.

## Start Crude

The first process to start the shared core determines its rights. Before an
administrator or root launch, the terminal warns that **all agents and
terminals**, including those in connected windows, can change system files.
**Cancel** is the default. Choose **Start anyway** with the arrow keys, or type
`yes`, and press Enter. Enter alone, Esc, EOF and an unavailable terminal do not
approve.
For a headless client, start the core in a terminal first. The launcher asks
before starting its detached copy. A direct `--core` asks at its own terminal.

Opening another window never replaces the running core just to change rights.
If the core has standard rights, an administrator window still uses that core.
If the whole core has extra rights, its **Admin** or **Root** action explains
how to stop Crude and start it again as a standard user. No button can remove
rights that the core itself has.

Windows keeps the high-integrity label on an administrator core's pipe. A
standard process cannot drive it. Open an administrator window to join it,
or stop the administrator core and start normally. The per-user installer
still uses the same account's restricted token. On Unix, `sudo` keeps root.
If it inherited another user's home or profile, Crude selects root's private
profile instead. It never gives ownership of a user's home to another account.

## Give one agent access

Use `/elevate` in the agent chat. The normal confirmation screen describes
what the agent can do. **Deny** is the safe choice. Auto Review and Full
Access do not grant rights. Answer the OS prompt on the host. A remote window
cannot activate Windows UAC. Select the warning beside **Stop** to revoke.
Closing or hiding a tab, ending a turn and detaching a window do not revoke.
Termination of the agent or core ends the grant. It is not stored on disk.

The command manager retains the authorization, not a tab or a model. Blocking,
background and interactive agent commands use the same launch path. Plan
inspections and explicit internal host commands do not borrow it. Revoking
closes the helper connection and stops its owned processes. It cannot undo
changes a command already made. A lost helper is not silently replaced.

## One approval, like sudo

The core keeps one operating system approval (`shellaccess.Shared`). Windows
UAC, polkit or macOS asks once; after that, elevated terminals, agents and
protected saves use the same helper. Crude still asks a person before each
agent gets access and before a window saves protected files.

Each use holds a lease. Closing a terminal or revoking an agent stops only the
processes of that lease. The approval ends after 15 minutes without use, when a
person revokes access and nothing else uses it, or with the core. It is never
stored. Another account always needs its own approval.

A stopped elevated command waits for the helper to confirm the end of its
process tree. A command that stops because access was taken back says so.
Only a helper that does not answer leaves an unknown outcome.

## Open a terminal

Use **New elevated terminal** or **Run as another user…** in the terminal
menu. On a phone, select **More** above the terminal. The original process
stays open. The new tab identifies its access independently of its editable
name: a shield for administrator or root, a person for another account, or a
short word such as `Admin:` without icons. The terminal keeps its whole name.
Tooltips, menus and window titles name the rights in words.

Enter only the account name in Crude. Windows `runas` owns the separate
sign-in console. On Unix, the authorized helper starts a login shell with
`sudo -i -u`. Linux needs polkit and an authentication agent. macOS uses the
system administrator dialog. Local OS permission and access to the executable
are required. The terminal stays alive across window detach, but a core restart
never recreates a privileged terminal from a saved buffer.

## Agent requests

`agent.elevate`, `terminal.elevate` and `terminal.run_as` start a tracked job.
Its receipt confirms the request, not the grant. The turn continues while a
person reviews the request in any eligible window. The job reports the result
and a new terminal ID, if applicable. An agent needs approval to use a protected
terminal even when it knows the ID or previously held an input lease. The
approval applies to that agent and terminal account, not its children.
Administrator or root rights cover only the current account. Each other account
requires a separate decision, even when the entire core runs as root.
The original input is never replayed. Normal command safety rules still apply.

`core/shellaccess` uses a one-use local pipe or private socket. The launcher
closes the listener after connection. Before sending the nonce, the helper
checks that the OS reports the original core PID on that connection. A
missing or different peer PID ends the request without sending any data.
Each command has a bounded Core Wire
stream and its own native process tree. A terminal keeps the usual PTY,
parser and input leases. Helper arguments contain no passwords or command
text. This is not a sandbox against processes already running as the same user.

## Windows

### Files that older versions created

Before this release an administrator window created profile items owned by the
local Administrators group. Ownership checks (`app/internal/corefiles`,
`core/internal/receipts`) accept the account itself, SYSTEM and the
Administrators group as owner and in the DACL (`elevation.TrustedOwner`). Only
an administrator can assign the group as owner, and an administrator already
controls every file, so no other account gains access. Nothing is rewritten at
startup; items move to the account as Crude replaces them.

An ordinary checked save on Windows uses the POSIX replacement of
`workspace/fileio` because its own guard handle keeps the target open. That
replacement compares the staged file's security with the target's.
`elevation.SameAccount` lets the account and the Administrators group stand for
the creator as owner and in inherited allow entries only when they follow
that exact owner change (CREATOR OWNER). Explicit grants, denials, other
accounts, protection flags, labels and attributes must still match.

## Protected file saves

Open a readable file with Ctrl+O. For example, enter `/etc/hosts` or
`C:\Windows\System32\drivers\etc\hosts`. The selected core resolves a typed
path before opening it. This flow applies to a standard core.

After a manual write fails for lack of access, **Request access to save
protected files?** asks once. Cancel is the default. **Request access**
starts the OS prompt (UAC, polkit with an authentication agent, or macOS
administrator authorization). Automatic saves, agent commands and remote
sessions cannot start a prompt or use the access. This is not permission
to read otherwise inaccessible files, clear a read-only flag, replace a
link or change accounts.

Approved access works like a sudo timestamp. It belongs to the window
(core connection) that approved it, and later manual saves in that window
need no second confirmation. The save helper runs under the core's one
operating system approval, so another window confirms in Crude only. The
window's access ends after five minutes without a protected save
(`docsave.SessionIdle`; each save starts the time again), when the window
detaches, or when the helper stops. Other windows, users and remote
attachments must ask on their own. The first save after approval says
that access stays on.

The original refusal belongs to one local connection and workspace for
five minutes. A retry consumes it and gets a new receipt. No document or
mutation lock is held during the prompt. The helper receives only checked
requests through a private local pipe or socket that it dialed; the
listener closes after it connects, so no other process can reach it. The
SHA-256 digest binds the approved first save: path, revision, encoded bytes
and expected disk state. A later save in the same window goes to the helper
only after the OS refuses its ordinary write, and the helper repeats every
target check for it. The original owner checks each result. A broken pipe
ends the access; a lost reply requires disk reconciliation, not another
write.

Existing Windows files use an exclusive, non-truncating handle to keep the
owner, permissions and named streams. A write failure attempts to restore
and check the preimage on the same handle. This is not power-loss atomic.
Unix replacement is restricted to regular, single-link root files in
protected directories with compatible ownership. New destinations use
the checked create-only publisher. A lost helper reply requires disk
reconciliation, not another write.

## Verification

Use focused `TestOneApprovalServesEveryUse`, `TestShellAccessConnectedRequest`, `TestGrantOwnsExactCommands`,
`TestAccessDecisionBoundToOwnerAndRevocation` and `TestCoreRightsQuestionNamesTheDanger`.
Without changing real system rights, these exercise human decisions, task
lifetime and the connected command path. Separately test a fresh profile in
an administrator terminal, an ordinary window, a paired device, real OS
approval and refusal, a second account and a core restart on each target OS.
