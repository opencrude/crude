# User message audit

> **Status: in progress.** Review the words Crude writes, including text
> that is assembled at run time. A passing wording check does not close
> this plan.

## What counts as complete

- For each producer, trace the response to every place a person can see
  it. Include a cold start, a live update, a reopened view, and a failure
  from a remote connection where applicable.
- In the actual view, check whether a person can tell what stopped, what is
  at risk, and what they can safely do. Do not require all three parts when
  they add no useful information. Follow [User Language](../reference/user-language.md).
- Test the action as well as the wording. Check that the safe default does
  not discard work and a late action cannot target a replacement view.
  Keep technical evidence available, but not in the primary message.
- Record a regression check and the supported platform or surface exercised.
  Do not mark a row done if any path or platform in it is still unverified.

## Producer and surface inventory

Start with `go run ./tools/textgate -list`. Follow computed arguments back
to the producers. Also review field setters, messages passed through the
core, and non-Go entry points. Output from a user, an agent, an external
tool, or a terminal process is evidence, not prose for Crude to rewrite.
Crude's captions, summaries, and actions around that output are in scope.

One scan during this pass found 592 literal message entries, 146 computed
entries, and 1,227 display or console candidates.
These are source entries, not a count of reviewed messages. Some producers
appear more than once, and some paths, such as a failure serialized by the
core, need tracing beyond the entries. Regenerate the list after changes.

| Surface | Follow the text from | Status |
|---|---|---|
| Workspace switch and draft recovery | Local switch, remote preparation and reply, and the draft store through the operation dialog and Notices | The draft failure and copy action passed a conflicting-save test with an inactive draft and Windows visual checks at 132 and 62 columns. Other workspace and draft lifecycle cases open. |
| Startup, welcome, and workspace picker | Application setup, chooser and path picker; configuration, trust, and reconnect paths | Open. First pass removed shared dialog filler and changed selected chooser messages. |
| Notices, footer, status, desktop notifications | `workspace/workstatus`, core delivery, and shell feedback through Status Overview, the footer, and desktop notices | Open. The direct wording gate is not proof of what survives delivery. |
| Conversation, activity and recovery | Run and provider events, tool-result summaries, permission/approval prompts, questions and session messages through live and reopened chat | Open. Chat tests covered the restore marker and the distinction between absent and hidden output. Native Windows checks at 132 and 62 columns covered the plan strip and the closed and open failed-turn card. Connected tests covered recovery, a lost send reply, a refused answer and a missing answer reply. Review remaining permission and question paths. |
| Editor, files and search | Live documents, save and recovery operations, editor banners, file tree, folder picker and Find in Files | Open. The failed discard and clipboard fallback have focused tests. Continue with read-only files, failed saves, and changes to more than one file. |
| Git and Local History | Git service and file history, diff preparation, merge, review, restore and recovery through panels and dialogs | Open. The connected protection test lost a reply, checked the original result without another write, and checked that Notices kept the diagnostic. Review other results before and after a confirmed write. |
| Settings, language tools and capabilities | Validation, setup, account verification, language server status, approval and configuration save through fields, panels and dialogs | Open. `/settings` explicitly distinguishes Auto from an inherited compaction policy. Tests exercised an active turn, two connected shells, the next request, and reopening the session. Continue with other settings, account usage and tool errors. |
| Job output and terminals | Process state, terminal creation, attach/detach, input, and job control through terminals, job windows and chat | Open. One-scroll job output was verified separately. Check the surrounding messages and actions. |
| CLI, installer, updater and website entry points | `main.go`, `app`, `install.ps1`, `install.sh`, `site/windows.ps1`, `site/linux.sh`, website copy feedback, upgrade and relaunch | Open. The Windows installer passed the 54-case offline suite in Windows PowerShell 5.1 and PowerShell 7, including a Constrained Language window, a crude.exe that Windows refuses to start, an unexpected error with its log, and architecture detection without a runtime answer. An elevated run from `C:\Windows\System32` installed v0.9.10 and the current installer. The Linux website download failure ran in Git Bash, not a native install. CLI session refusals have focused tests. Native Windows checks showed the updater's lost-connection view at 132 and 62 columns. Browser checks at 1,440 and 390 pixels verified denied copy and a subsequent successful copy with the exact command unchanged. |

Third-party code, test fixtures, development commands, and generated files
are not text authorities. If Crude shows their output, review the product
boundary that labels and presents it. Keep exact command output and
diagnostic records intact.

## Inventory pass (2026-12-06)

A second pass read every `text`, `computed` and sentence-length `display`
entry from `textgate -list`, the command palette descriptions, the chat
projection captions and the workspace status producers. It rewrote the
entries that used internal words, raw errors in headlines, semicolons or
stock filler:

- Editor and language features: rename, completion, signature help, code
  actions and navigation now name one next step. Language-server text uses
  **Language Tools in Settings**. Save and reload failures keep the reason in
  Details.
- Recovery and Local History: **Recover Editor Drafts** and the protected
  review page use plain words. Technical evidence stays below the summary.
  Undo and snapshot notices name the action.
- Git, workspace removal, remote install and connection forms: no
  "backend", "receipt", "matching build" or lower-case error text.
- Settings and status: session settings, settings queue, provider storage,
  context summary and memory browser text.

Focused tests were updated where they assert the text. These rows stay open
until each surface is checked in the running product.

## Next paths to check

- Plan review: the connected review test refused a missing revision without
  changing the open editor. The lost-comment-reply test checked the copy action
  without sending an edit. Still verify live transport loss, reopening the
  same review and a lost reply when starting a new session from the plan.
- Workspace removal: distinguish a blocked preview, a refused change and a
  lost reply. Test the original-result control after the user closes and
  reopens the dialog. Preserve the recovery path if the data was moved.
- Language tools: follow a setup or server error from the tool through
  Settings, Problems and Notices. Check whether the named action can repair
  the exact problem with the current workspace and account.
