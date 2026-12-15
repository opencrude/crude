# Administrator and root starts

> Status: Current — one standard-rights core for every window, whatever rights a window has.

Many users open their terminal with **Run as administrator**, or run Crude
with `sudo`. Crude starts in those windows without a reinstall or a profile reset.
A window cannot use a core to gain rights that it does not have.

## Rules

- **One core with standard rights.** Every window of an account attaches to
  one core that runs with the account's standard rights. A window opened as
  administrator and a normal window share that core, its sessions and its
  files.
- **The same account, never another one.** Crude lowers rights only to the
  same account's own standard token. It never borrows another account's token
  and never gives another account access to a file.
- **Files from any window stay the account's files.** Items that an
  administrator window created are accepted by a normal window, and the
  reverse. A replacement that would change who can open a file is still
  refused.
- **No standard window drives an administrator core.** When the only core
  has administrator rights, a standard window waits for it to close. It never
  sends that core commands.

## Windows

Except for the isolated [save helper](#protected-file-saves),
`app.PrepareProcess` runs first in `main`, before the console, crash report,
profile or core. When `internal/elevation.Elevated` reports a full token, it
starts the same command again in the same console with
`elevation.StandardToken` and waits for its exit code. The administrator
process only waits; console control events reach the child.

Windows keeps the account's standard rights as the *linked token* of the
elevated token. A process without the TCB privilege gets that token only at
identification level, so `CreateProcessAsUser` refuses it ("a required
impersonation level was not provided"). This was the defect that made v0.9.17
refuse every administrator start. `StandardToken` instead restricts a copy of
the process's own token, which needs no special privilege
([CreateRestrictedToken](https://learn.microsoft.com/en-us/windows/win32/api/securitybaseapi/nf-securitybaseapi-createrestrictedtoken)):

- groups that are deny-only in the linked token (the local Administrators
  group) become deny-only,
- privileges that the linked token lacks are removed,
- the integrity level, default owner and default DACL are copied from the
  linked token, so files it creates belong to the account, as from a normal
  window.

An elevated logon without a linked token (for example an SSH logon) uses
`CreateRestrictedToken` with `LUA_TOKEN` and `DISABLE_MAX_PRIVILEGE`, a
deny-only Administrators SID, Medium integrity and the user's own default
owner. Both paths check that `TokenElevation` is zero. If the OS cannot create
or start a lower-rights token, Crude keeps the caller's rights instead of
refusing to open. SYSTEM is not a user's desktop and does not change account.

The environment is passed unchanged, so `CRUDE_HOME`, `WT_SESSION` and the
terminal settings stay. A window title shows `[Administrator]` only when a
process really keeps administrator rights, as VS Code does.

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

### The core endpoint

A core with administrator rights adds a High integrity label with no write up
to its named pipe. The DACL alone admits the account's standard processes, and
they could otherwise run commands with the core's rights. A standard dialer
then receives `corewire.ErrAdministratorCore`. The shell says "Crude runs with
administrator rights in another window or session. Close it to continue
here." and waits up to 90 seconds; the core closes a minute after its last
window when no work runs. This is a safety boundary if Windows could not
start a restricted process. An older version's administrator core without a
label is reachable through the normal handover.

### Installers

`install.ps1`, the site command and `crude.exe --install` install from an
administrator window for the same account. `crude-setup.exe` and
`--install` first continue with standard rights like any start. Updates run
inside the standard core.

## Linux and other Unix systems

Root that uses another account's profile continues as that account.
`sudo -E` or a sudoers policy can keep the caller's `HOME`; root would then
create files in that profile that its owner cannot read, and the owner's next
start would fail. `PrepareProcess` (`app/startup_unix.go`) finds the owner of
the selected profile home. The account must match the sudo caller, real UID,
or login home. The development profile stays separate. Crude then:

1. gives root-owned items under the data directory back to that owner, inside
   an `os.Root`. It checks the opened identity and changes ownership through
   that descriptor. It skips symbolic links, hard-linked files, other devices
   and other users' trees,
2. replaces the process with the same command as that owner (groups, group,
   user, then `exec`), with `USER` and `LOGNAME` set and a foreign
   `XDG_RUNTIME_DIR` removed.

Root with its own home (`sudo -i`, an SSH login as root) keeps root and its own
profile. If the system refuses the change, Crude continues as root; the repair
runs again on the next start as root. A standard process that meets a
root-owned core item gets the path and a request to have ownership restored.

## Protected file saves

Open a readable file with Ctrl+O. For example, enter `/etc/hosts` or
`C:\Windows\System32\drivers\etc\hosts`. The selected core resolves a typed
path before opening it. The editor and the core keep standard rights.

After a manual write fails for lack of access, **Request access to save
protected files?** asks once. Cancel is the default. **Request access**
starts the OS prompt (UAC, polkit with an authentication agent, or macOS
administrator authorization). Automatic saves, agent commands and remote
sessions cannot start a prompt or use the access. This is not permission
to read otherwise inaccessible files, clear a read-only flag, replace a
link or change accounts.

Approved access works like a sudo timestamp. It belongs to the window
(core connection) that approved it, and later manual saves in that window
need no second prompt. It ends after five minutes without a protected save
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

## Remote and paired windows

Elevation is a property of each local process. An SSH or paired window runs
its shell on the client; the core host applies these rules to its own core.
The icon font probe (`tui/fileicons`) also runs in the local shell.
An authorized remote user can edit files accessible to the host account.
When the host requires administrator approval, review the shared document
in the same workspace on that host and save there. The connecting machine
cannot grant rights on the host.

## Verification

- `go test ./internal/elevation ./app/internal/corefiles ./core/corewire
  ./workspace/fileio ./app -run 'Elevat|Standard|TrustedOwner|ValidateDescriptor|ValidatePath|AdministratorCore|SharedReplacement|CheckedSave'`
  in a normal shell covers the rules. The cross-rights tests
  (`TestElevatedStartContinuesWithStandardRights`,
  `TestElevatedRemoteFirstStartSharesTheDesktopCore`,
  `TestAdministratorCoreRefusesStandardProcesses`,
  `TestCheckedSaveOfFileCreatedWithAdministratorRights`) run their standard
  half in a child process. They need an elevated test process and skip
  without one; run them from an administrator terminal
  before changing this area. Under the old byte comparison the checked-save
  test fails with "file access metadata differs".
- Product journey: open a release in an administrator Windows Terminal, then a
  normal one, on the same profile; check the process tokens (both shells and
  the core at Medium integrity) and that both windows attach to one core.
