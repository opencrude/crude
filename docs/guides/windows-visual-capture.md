# Windows Visual Capture

> Status: Current guide for native Windows Terminal TUI acceptance.

Use [`scripts/tuishot.ps1`](../../scripts/tuishot.ps1) to build Crude, launch
it in a dedicated Windows Terminal window, drive keyboard or mouse input, save
PNG evidence, and close only the window created by that capture.

Do not use WSL to reproduce a Windows rendering or input defect. WSL changes
the terminal, process, clipboard, filesystem, and input path under test.

## Prerequisites

- PowerShell 7 (`pwsh`)
- Windows Terminal (`wt.exe`)
- NirCmd (`nircmd.exe`) on `PATH`, or its absolute path in `NIRCMD`
- The normal Windows Crude build dependencies

Example when NirCmd is not on `PATH`:

```powershell
$env:NIRCMD = 'C:\Tools\nircmd\nircmd.exe'
```

## Font profile for icon acceptance

For Crude's patched rail and file icons, prefer the `JetBrainsMono NF` family
over `JetBrainsMono NFM` in Windows Terminal. Both variants have the same
JetBrains Mono text advance, cap height, line height, and baseline. The `NFM`
variant additionally scales every patched icon into one text-cell ink box,
which makes the rail glyphs look like small dots. `NF` keeps their natural
outlines while Crude's terminal-width calibration owns the resulting grid
advance.

The capture script deliberately does not edit the terminal profile. It records
the terminal and font configuration the user actually selected.

## Check complex script widths

Use a temporary UTF-8 Markdown or Typst file with this line repeated near a
wrap boundary: `हिन्दी | বাংলা | ខ្មែរ | 中文 | END`. Open it, select a word,
replace it, undo, scroll away and back, and switch between two file tabs.
Check that `END` and the separators stay at the same columns after repaint,
that the next blank row has no stray letters, and that selection restores the
original source. Repeat on a narrow grid. Check the `TERM width_calibrated`
record for this shell. A successful cross-build or a matching screenshot on a
Linux terminal is not a native Windows Terminal result.

## Record interactions

Put `video:start` and `video:stop` around ordinary steps, before `quit:F9`.
For example, `video:start key:Down key:Down sleep:1 video:stop quit:F9`.
A single `record:5` records a stationary five-second interval instead. Use
one recording per fresh output directory and keep it under 120 seconds.
FFmpeg with libx264 must be on PATH or selected by `FFMPEG_BIN`.

The driver pipes the visible terminal client to `native-window.mp4` without
microphone or desktop audio. A per-window GDI device context gives black
frames for GPU-rendered Windows Terminal. The driver checks the foreground
window, process, bounds and occlusion before and after each pixel copy.
Moving, resizing or covering the window aborts the recording. Only record
synthetic fixtures. Check decoded frames and actual timestamps, not the
requested sampling frequency. For the Problems right edge, use
`CRUDE_VISUAL_PROBLEMS_EDGE=1` with `TestProblemsEdgeVisual` at 114×32 and
50×22. Choose restricted mode, then F2. Inspect both file counts and the last digit of each location.

## Basic capture

From the repository root:

```powershell
pwsh scripts/tuishot.ps1 .\tmp\crude-shots
```

Use `-WindowX` and `-WindowY` to place the dedicated window on a second monitor.
Negative coordinates are supported. For example, `-WindowX -1900 -WindowY 0`
selects a display to the left of the main display without changing its profile.

The script saves `01-boot.png`, prints the exact HWND, client geometry and
requested grid, and closes the dedicated window before returning.

`-WtProfile <name or GUID>` opens the window with one Windows Terminal profile,
for example a profile whose font list ends with `Crude RTL` for right-to-left
acceptance. The script never edits profiles; add a test profile yourself and
remove it afterwards.

A test program that runs the shell must embed `captureShell` or call
`fileicons.Warm()` before the app exists. Without the font check the window shows
letters where Crude has icons, and the capture does not show the product.

Capture tests must not call `t.Log`, `t.Error`, `t.Fatal`, `fmt.Print` or another
raw terminal writer while the TUI runs. Keep findings in the visual model.
Report them only after `Program.Run` returns and the UI's asynchronous work
joins. Write the pass sentinel after those checks, never from `Update`.
A successful screenshot command does not imply that the fixture passed.
Checks must also be passive: read the last painted cell buffer, not `View()`.
The latter commits incremental output; a discarded assertion call can consume
the very frame that the capture is meant to verify.

Use a prebuilt binary to avoid rebuilding between visual checks:

```powershell
$env:CRUDE_BIN = 'C:\path\to\crude.exe'
pwsh scripts/tuishot.ps1 .\tmp\crude-shots
```

## Resize one running window

Use `resize:50x14 resize:60x20 resize:61x21 resize:106x30` outside a video
recording. Each step uses the current cell size and captures the same window.
Windows Terminal can refuse a width below its minimum. The driver reports a
refusal rather than claiming that a larger window represents the target.

For the Voice controls, use `CRUDE_VISUAL_VOICE=desktop`, a viewmodel test
binary, `-test.run=^TestVoiceVisualAcceptance$`, and a fresh `CRUDE_VISUAL_PROOF`
file. Start at 106×30. Press F4 to show a reply with **Read aloud**. Resize, press F2 for Settings, resize back, press F3 for
the agent picker and `quit:F9`. Check for `VOICE_PASS`. The fixture does not
open devices. It intentionally keeps desktop input and plain icons. Check the
browser separately with its own fonts and touch reports.

## Keyboard workflow

Steps use the same vocabulary as the Linux
[`scripts/tuishot.sh`](../../scripts/tuishot.sh) workflow:

```powershell
pwsh scripts/tuishot.ps1 -Cols 160 -Rows 40 .\tmp\settings `
  'key:ctrl+alt+p' `
  'type:application settings' `
  'key:Return'
```

Supported named keys include arrows, Enter/Return, Escape, CapsLock, Tab, Backspace,
Delete, Home, End, PageUp/PageDown, Space, Insert, and F1-F12. Chords accept
`ctrl`, `alt`, `shift`, and `win`/`super`.

Acceptance must verify the received event, not just the requested step. In the
2026-10-18 native environment, `key:shift+Left` reached a standalone Bubble Tea
probe as plain Left; a raw console probe already received unmodified `ESC [ D`
with zero modifier state. Scan-code and paced-chord trials did not change it,
so those driver changes were removed. This environment does not establish native
Shift+arrow acceptance. Rendered App/component journeys cover the intended
modifier, while real pointer captures cover native selection; do not report the
Shift screenshots as a pass or infer Shift inside individual text controls.

Key names identify the key the application receives. PowerToys Keyboard Manager
also remaps injected input, so the script reads its active single-key remaps and
injects the key that produces the requested one. On a machine that swaps Caps
Lock and Esc, `key:Escape` therefore sends Caps Lock and the application receives
Escape; the log names each remap it applies. Before this, an injected Escape
arrived as Caps Lock; that was not a product failure. Do not change the user's
mapping to run acceptance. The same probe decoded Ctrl+Alt+Enter as Ctrl+Alt+J;
that injected chord does not establish replace-all acceptance. Use the pointer
replace-all control and real App key-event journeys rather than inferring that
the modal received a key it did not receive.

`type:` uses Unicode `SendInput`; it does not modify the clipboard.

## Mouse workflow

Mouse positions are terminal cell coordinates, not desktop pixels:

```powershell
pwsh scripts/tuishot.ps1 -Cols 120 -Rows 30 .\tmp\mouse `
  'move:3,7' `
  'click:3,7' `
  'wheel:35,20,4' `
  'drag:45,12,70,12'
```

`drop:14,3` uses OLE to offer a synthetic text file with spaces in its name
from the capture directory. It does not type the path or use the clipboard.
The target must still be the dedicated window. Use an isolated workspace.
Aim at a folder, a composer and a pane in turn. Check the reviewed target,
then verify the copied row, draft chip and editor contents respectively.
Verify **Paste text**, **Place…**, Escape and the wrapped button row on a
short grid. The OLE copy result alone does not prove Crude received the file.
Use `TestDesktopFileDropVisual` with `CRUDE_DESKTOP_DROP_CAPTURE=1` and
`CRUDE_CAPTURE_EVIDENCE` set to a fresh path. At 120×32, run `await:ready`,
`key:Return`, then `drop:14,3`, `drop:62,28` and `drop:68,14`. After each
drop select Copy, Attach and Open respectively. Finish with `quit:F9`.
The fixture checks the release targets, the original and copied bytes,
the session attachment and the opened document.

For outbound gestures, use `CRUDE_VISUAL_DRAG=1` and
`-test.run=^TestDragVisualAcceptance$` at 100×28. Leave space beside the
terminal for the script's private receiver. `dragout:15,8` requires an
OLE copy of the fixture's `notes.txt` with its exact contents. `tear:55,2`
releases `beta.go` outside the terminal. Inspect the resulting Crude pane
window. The fixture does not spawn another shell. Finish with `quit:F9`.
Also use a secondary monitor with a different scale and negative screen
coordinates. Measure the receiver after both windows have settled. The
pointer and the receiver must be on the same display as the capture.

For Markdown image zoom use `TestImageFileVisualAcceptance` with
`CRUDE_VISUAL_IMAGE_FILE=1`, `CRUDE_VISUAL_MARKDOWN_IMAGE=1` and a fresh
`CRUDE_CAPTURE_EVIDENCE` path. Use `await:ready key:Return key:F2 sleep:1.5`,
then `click:37,12` at 120×32 or `click:20,8` at 54×18. Check the original
960×480 image, zoom with the wheel and verify `quit:F9`.

For the Language Tools row check, use a viewmodel test binary with
`CRUDE_VISUAL_LANGUAGE_TOOL_ROW=1` and
`-test.run=^TestLanguageToolRowVisualAcceptance$`. Use F4 to observe the
unselected second tool, then click that row and use F4 again. Wait one
second, click the same row, and use F4 to check that its overview opened.
Choose the click cell from the native grid, not a headless layout. Finish
with `quit:F9`, and run the desktop and compact captures one at a time.

For Language Tools actions, use a viewmodel test binary with
`CRUDE_VISUAL_LANGUAGE_TOOL_ACTIONS=1` and
`-test.run=^TestLanguageToolActionsVisualAcceptance$`. Use F4 to check that
the collection has no Workspace servers or Tools at once limit button and to focus
the tools. Press Shift+F10 to open the selected suggestion's menu and Enter to
choose Remove. This suggestion has no installed program. Use F5 to check
the removal and recovery instructions, then Enter to open the
tool and F6 to check that its page has no tabs and has Enable on its action
bar. Finish with `quit:F9`. The evidence
file reads `PASS language tool actions`. Capture 160×40 and 80×24.

For agent state icons, use a viewmodel test binary with
`CRUDE_VISUAL_AGENT_STATES=1` and
`-test.run=^TestAgentStateIconsVisualAcceptance$`. The fixture opens the
Agents view with agents that ask a question, run, own a background command,
are paused and are idle. Use F4 to check that **Current agents** lists them in
that order with their icons and that no retired shape is painted, then
`quit:F9`. The evidence file reads `PASS agent state icons`. Capture 160×40
and 80×24.

For file and unused-agent close, set `CRUDE_VISUAL_MAIN_PANES=close` and
`-test.run=^TestMainPaneVisualAcceptance$`. Choose restricted mode with
`key:Return`. At 104×28 use `click:35,2 shot:agent click:24,2 sleep:0.65 shot:draft quit:F9`.
At 54×18 use `key:ctrl+w shot:agent key:ctrl+q sleep:0.65 shot:draft quit:F9`.
Check that only Alpha remains, with its unsent draft and its conversation.
F9 checks the remaining live agents as well as the tabs.

For agent rename and unsaved documents, set `CRUDE_VISUAL_AGENT_MENUS=1`
and `-test.run=^TestAgentMenusVisualAcceptance$` on the viewmodel test binary.
Use `type:Edited key:F2 key:F7 type:Atlas key:Enter key:F8 sleep:1.6 shot:workspace quit:F9`.
Check **Rename agent…** on the inactive tab and the selected name in the
prompt. The tab should read **Atlas** and the editor should keep its edit.
Check **Unsaved documents (1)** in the Workspace panel header at 160×40 and 80×24.

For the Agents page details, use a viewmodel test binary with
`CRUDE_VISUAL_AGENT_DETAILS=1` and
`-test.run=^TestWorkspaceAgentDetailsVisualAcceptance$`. Use F2 to show
Previous agents in the sidebar, F3 to check the idle heading and select
one agent, and Esc to clear. The selector must align above the row checks.
Use F4 to open the
Agents page. Optionally press F7 to mark a saved row and F8 to check
`[-] 1 selected` and clear it. Use F5 to press Enter on the saved agent's row (the same activation
as one click), F6 to check the header, the tiles and the **Back**, **Open
agent** and **Delete** footer, and F6 again to scroll one page while the footer
stays, then `quit:F9`. Check that the tabs, page and buttons align with
the composer and the separators reach both edges of the dock.
The evidence file reads `PASS agent details`. Capture
160×40 and 80×24.

For the running work that blocks an update, use a viewmodel test binary with
`CRUDE_VISUAL_UPDATE_WORK=1` and
`-test.run=^TestUpdateWorkVisualAcceptance$`. Use F4 to choose Restart to update
while fourteen items run in three workspaces, F5 to check the list, its
**Inspect** rows and the **Force Update Now** and **Cancel Update** footer,
`key:Tab` and `type:build` to search, F6 to check the result, F7 to force the
restart and check its note, then `quit:F9`. The evidence file reads
`PASS update work`. Capture 160×40 and 80×24.

For the Files menu, use a viewmodel test binary with
`CRUDE_VISUAL_TREE_REVEAL=1` and
`-test.run=^TestTreeDesktopRevealVisualAcceptance$`. Use F2 to open the
file menu while a different tab is active. Check that the copy actions are
direct rows. Use Down, then Right to open **Open in**. Use Left, Down and
Right to open **Language**. Type `.py` and check that Python is the matching
row. Finish with `quit:F9`.

The same fixture opens the editor menu with F4 and the inactive tab menu
with F3. On the editor menu, verify that clipboard actions and Find are
visible before opening a submenu. Use F5, then Right to open **Language**.
Type `zig` and verify the Zig result. Run this at desktop and compact sizes.

For the composer caret, run the viewmodel test binary with
`CRUDE_VISUAL_COMPOSER_SIZE=1` and
`-test.run=^TestComposerSizingVisualAcceptance$`. Press Esc if the fixture
asks about folder trust. Use F8 to prepare a draft
one cell short of filling its wrapped row. Type `x` and check that the block
caret appears on the next display row, not over the final character.
Capture shortly after typing, before the caret's blink cycle can hide it.

Pointer movement uses native `SendInput` motion, not only `SetCursorPos`.
The latter can move the desktop cursor without delivering terminal hover/drag
events. A standalone Bubble Tea probe verifies press, held motion and release;
a screenshot of the pointer's new position alone does not prove a drag occurred.

Available steps:

| Step | Meaning |
|---|---|
| `key:<spec>` | Send one key or chord. |
| `await:<literal line>` | Wait for an exact line in a new `CRUDE_CAPTURE_EVIDENCE` file. |
| `quit:<spec>` | Send the final key and require a clean product exit. |
| `type:<text>` | Send literal Unicode text. |
| `move:<col>,<row>` | Move the pointer to a cell. |
| `click:<col>,<row>[,<button>]` | Click left (1), middle (2), or right (3). |
| `drag:<c1>,<r1>,<c2>,<r2>` | Capture once while held and once after release. |
| `dragburst:<c1>,<r1>,<c2>,<r2>,<steps>` | Flood captured pointer motion without sleeps. |
| `wheel:<col>,<row>,<n>` | Vertical wheel; negative values move up. |
| `hwheel:<col>,<row>,<n>` | Horizontal wheel; negative values move left. |
| `sleep:<seconds>` | Wait without capturing. |
| `mark:<label>` | Append the label and the Unix time in milliseconds to `marks.tsv` in the output folder. Put it right before an input step to time that input against an external observer. |
| `shot[:label]` | Save an additional screenshot. |

For the failed-server action, run the viewmodel test binary with
`CRUDE_VISUAL_PROBLEMS_RESTART=1` and
`-test.run=TestProblemsRestartVisualAcceptance`. Press F2, click **Restart
failed servers**, then use `quit:F9`. Check that the warning remains visible
and the footer says **Restart blocked. See Workspace.** The fixture writes
`PASS problems restart` to `CRUDE_CAPTURE_EVIDENCE` after the program exits.
Capture at 160×40 and 80×24; the narrow action wraps below the filter.

Ready waits fail if the product exits or the window closes. A previous run's
evidence is refused. `quit:` must be the last step; it checks the product exit,
not only the terminal window. Run `pwsh scripts/test_tuishot.ps1` for the wait
and exit regressions without opening a window.

Windows Terminal is launched in focus mode with `--size <columns>,<rows>`.
This removes tab-strip ambiguity. Profile padding can make the actual grid
smaller than the requested size; acceptance fixtures must record their received
window size and use their published hit targets. Pointer steps measure an actual
cell through the exact window's text provider, excluding profile padding and
scrollbars. Win32 and
text-provider measurements use per-monitor physical coordinates, including
negative desktop positions and different display scaling. A missing grid fails
closed instead of guessing from the full client rectangle.

## Safety and ownership

Windows Terminal commonly hosts several windows in one process. Process IDs
therefore do **not** identify the window that a capture owns.

The script instead:

1. Takes a snapshot of existing top-level Windows Terminal HWNDs.
2. Launches a uniquely named `CrudeShot-<GUID>` window.
3. Accepts only the new HWND carrying that exact unique title.
4. Activates and verifies that exact HWND before every input or capture.
5. Discards a screenshot if another window takes focus during capture.
6. Closes the exact HWND it created, never every `WindowsTerminal.exe`.

An exclusive lock file rejects concurrent Windows captures and releases
automatically if the owning process exits. Do not bypass it: terminal focus and
desktop input are process-global resources.

The default is to close the window on success or failure. For an explicit
interactive review:

```powershell
$env:KEEP_OPEN = '1'
pwsh scripts/tuishot.ps1 .\tmp\review
```

The script prints the retained HWND. Close that dedicated window after review
and clear `KEEP_OPEN`; never leave a `CrudeShot-*` window running.

## Configuration

Parameters may be passed directly or supplied through environment variables:

| Parameter | Environment | Default |
|---|---|---:|
| `-Cols` | `COLS` | 160 |
| `-Rows` | `ROWS` | 40 |
| `-WindowX`, `-WindowY` | — | 0, 0 |
| `-PaintWait` | `PAINT_WAIT` | 5 seconds |
| `-StepWait` | `STEP_WAIT` | 0.7 seconds |
| `-CrudeBin` | `CRUDE_BIN` | build a temporary binary |
| `-CrudeCwd` | `CRUDE_CWD` | repository root |
| `-CrudeArgs` | `CRUDE_ARGS` | empty |
| `-WtProfile` | `WT_PROFILE` | the default profile |
| `-KeepOpen` | `KEEP_OPEN=1` | off |

Crude stderr is retained at `%TEMP%\crude-tuishot\crude.log`.

## Native editor syntax

Build `go test -c ./tui/viewmodel` into a temporary executable and select it
with `-CrudeBin`. Pass `-CrudeArgs '-test.run=^TestEditorSyntaxVisualAcceptance$ -test.v'`.
Set `CRUDE_VISUAL_SYNTAX=rust` for a Rust file or `objc` for an Objective-C
`.m` file. Check the detected language and source colors, then type and undo
an edit in the mounted editor. Capture desktop and narrow windows separately.
Finish with `quit:F9`. The fixture does not start a language server.

## Live reply acceptance

Build `go test -c ./tui/viewmodel` into a temporary executable and select it
with `-CrudeBin`. Pass `-CrudeArgs '-test.run=^TestLiveReplyNativeVisualAcceptance$ -test.v'`.
Set `CRUDE_LIVE_REPLY_VISUAL=1` and run once at 132×34 and once at 76×24.
Set a new `CRUDE_CAPTURE_EVIDENCE` file for each run. Type
`Please reply, then wait.`, press Return, and wait
for `await:reply-visible-before-wait-end` before sending any further input.
Check that the reply is visible once and the transcript shows the active
wait; at the narrow size the reply can wrap. Use `quit:F12` to verify that
the connected fixture made no follow-up provider request.

For cold-reopen ordering, run `TestTranscriptReopenNativeVisualAcceptance`
in the native viewmodel test binary. Put `CRUDE_TRANSCRIPT_VISUAL_DIR` in
scratch storage and give each capture a new `CRUDE_CAPTURE_EVIDENCE` file.
At 132×40 and 76×26, set `CRUDE_TRANSCRIPT_VISUAL_PHASE=live`, wait for
`await:composer-ready`, type `Start and wait.`, and wait for
`await:first-prompt-typed` before pressing Return. After
`await:reply-before-note`, send `Please finish now.` and wait for
`await:transcript-in-order`. Capture and use `quit:F12`. Run again with the
same fixture folder and `CRUDE_TRANSCRIPT_VISUAL_PHASE=reopen`. Capture
after `await:transcript-in-order` without sending any input, and verify
clean exit. Each size uses a separate fixture folder.

## Git History acceptance

Build `go test -c ./tui/viewmodel` into a temporary executable. In
`scripts/tuishot.ps1`, select it with `-CrudeBin` and pass
`-CrudeArgs '-test.run=^TestGitHistoryVisualAcceptance$ -test.v'`. Set
`CRUDE_GIT_HISTORY_ACTION` before each capture: `open`, `compare`, `checkout`,
`branch`, `tag`, `annotate`, `amend`, `undo`, `pick`, `revert`, `rebase`, or
`browse`. Give each capture its own `CRUDE_CAPTURE_EVIDENCE` path. The fixture
publishes `history-ready` and the mounted coordinates. Right-click a commit,
click the menu action, complete its review, and end with `quit:F12`. The
fixture checks the Git result or the open review after the terminal exits.
`browse` checks paging, fuzzy search, two filters applied together and
clearing the filters while keeping the search.

## Git Changes acceptance

Use the native viewmodel test binary with
`-test.run=^TestGitChangesCheckboxVisualAcceptance$ -test.v`. Set
`CRUDE_GIT_CHANGES_VISUAL=layout` and a new `CRUDE_CAPTURE_EVIDENCE` path.
Capture at 156×39 and 76×26, one at a time. The fixture writes `changes-ready`
and the click cells. Repeat with `CRUDE_GIT_CHANGES_VISUAL=stage`: click
**Select all**, then clear it, check `other.txt`, and click **Stage 1**.
Capture the full, partial and staged states. `quit:F12` checks the real Git
index after exit: `other.txt` joined `staged.txt`; the other files did not.

For progressive loading, run `TestGitChangesVisualAcceptance` with
`CRUDE_GIT_CHANGES_VISUAL=load` at 156×39 and 52×21. The fixture changes 600
files in a disposable repository and opens Changes. It writes `preview-ready`
when the selected file is ready to open and `all-ready` when every file has
loaded; `preview-ready` must come first, within two seconds. Capture after
each line, scroll the list while files load, then `quit:F12`. A prepared file
does not show a diff until the person opens its review tab.

For grouped Changes, run `TestGitAllChangesVisual` with
`CRUDE_VISUAL_GIT_ALL_CHANGES=1` at 135×36 and 50×22. Wait for the three
disposable repositories. Press Esc to stay in restricted mode if asked.
Check the `api` group, tap its name to fold it, then check `docs`. Use
**Stage 6** (**Stage** on a phone). The six files join the one
already staged in `web`. The Commit button now shows seven files in three
repositories. Quit with `quit:F9`. The connected test also checks the
indexes, the reviewed discard, the commits and the unselected work.

## Live composer attachments

This check uses a real account and costs tokens. Use an isolated `CRUDE_HOME`
with only the selected account and a disposable project. Enable turn logs
only in that profile. Do not copy personal prompts or publish the logs.
Run the built executable with `--workspace` pointing to the project. Use
`scripts/tuishot.ps1` for one model at a time.

1. Make `notes.txt` with a fresh random verification phrase and `panel.png`
   with four different color quadrants. Do not put answers in the filenames.
2. Open **New Session**. Press Ctrl+P, type `notes.txt`, press Enter to
   mark it and Ctrl+Enter to attach it. Repeat for `panel.png`. Confirm
   both chips are in the draft. Ask for the phrase and the four colors in
   clockwise order from the top left. Do not mention tools in the prompt.
3. Check the visible answer against the files. Check the **first** recorded
   request for the exact text and native image bytes once each, and for
   `read_file` among the available tools. The answer must take one request
   and zero tool calls. Repeat with the text file alone in a fresh session.
4. For cross-model compaction, configure a different Errand in the isolated
   profile. Include a short synthetic WAV, MP4 and a labeled PDF on a main
   connection that accepts them. Ask the agent to remember the phrase.
   Run `/compact` and ask for it again. Check the exact characters in the
   summary and the answer, not just how they look in the terminal.
   Inspect the writer's recorded request: a text-only Ollama model gets no
   images or binary files. An image-capable Ollama model can also get the PNG
   and image previews. Anthropic Messages can also carry the PDF. Neither
   protocol should receive raw WAV or MP4 data.
5. Close the shell and stop only the isolated core. Remove the test profile.

`TestPreparedAttachmentsDescribeDeliveredContentAcrossProtocols` checks
encoding without a live account. `TestHumanCompactThroughALimitedErrandKeepsPromptToolsAndTask`
checks that the continuation still receives the active image.

## Clipboard-image acceptance

Windows Terminal normally owns Ctrl+V and Ctrl+Shift+V as terminal paste
actions. An image-only clipboard produces an empty bracketed paste
(`ESC[200~ ESC[201~`), not necessarily an application Ctrl+V keypress.
Crude's chat composer handles that event by reading the system clipboard image
on its existing asynchronous worker and persisting an ordinary attachment.
Changing the terminal's paste bindings is not required.

`TestConnectedClipboardImageReachesProviderExactly` verifies the connected
composer, framed inline/chunked transport, binary storage and exact provider image
payload. `TestConnectedNativeClipboardImage` additionally uses the real OS reader
when `CRUDE_SYNTHETIC_CLIPBOARD=1`; run it only while owning a synthetic 2×2 PNG
clipboard fixture, preserving/restoring the previous clipboard in memory. Never
enable it against an arbitrary user's clipboard. Native Windows acceptance passed;
the shared Linux build compiles, but native Linux clipboard acceptance is separate.
The 4.8 MB uncompressed image passes ordinary execution; its race-instrumented
end-to-end test still exceeds the existing eight-second journey bound during
context preparation. No bound was relaxed and that gate remains open.

For a native check, save the original clipboard, put a small synthetic bitmap
on it, open a new session without submitting a prompt, and send `key:ctrl+v`.
Wait for the attachment chip and verify the existing draft stays intact. Repeat
with `key:ctrl+shift+v`, then restore the original clipboard. Never use private
clipboard contents as a test fixture.

Separately test ordinary text paste: it must insert the terminal-delivered text
once, without importing an image or re-reading unrelated clipboard text. Empty
pastes in the launcher, file tree, editor, popup fields or blocking decks must
not attach an image to a hidden composer. Session changes while an image read
is in flight must reject the stale result.

## Session Memory acceptance

Build the native viewmodel test binary. Set `CRUDE_BIN` to that binary,
`CRUDE_ARGS` to `-test.run ^TestSessionMemoryVisualAcceptance$ -test.v`, and
`CRUDE_VISUAL_SESSION_MEMORY=1`. Capture at 132×34 and 76×24, one window at a
time. Press Return to open the disposable folder in restricted mode. Press
Down seven times, then Left. Capture the form with **Memory** set to **Off**.
The desktop form must show the plain number beside **Sub-agents at once**.
Use `quit:F9` to assert that the control and the painted frame both show Off.
The connected session test covers saving, reopening and publication to another
shell separately.

## Pane divider acceptance

Build the native viewmodel test binary and set `CRUDE_BIN` to that binary.
Set `CRUDE_ARGS` to `-test.run=^TestPaneDividerVisualAcceptance$ -test.v`.
Set `CRUDE_DIVIDER_VIEW` to `settings`, `question`, `restore`, `merge`,
`diff`, or `rail`, and set `CRUDE_CAPTURE_EVIDENCE` to a new file for each run.

On a wide grid, use `await:divider-ready`. Use the fixture's `cell` line for
the start of the drag; use the measured cell, not a headless layout's column.
Capture before, during, and after the drag. Use `quit:F12` to assert that the
divider moved. In Settings, drag the outer edge of the shared sidebar. In the diff,
start on a source row and release outside it to check pointer capture. Repeat
Settings on a narrow grid; the scope switch and tab close must stay usable.
For `rail`, first drag the border beside the icons. Verify that neither the
border nor the tree moves. Then drag from the reported `cell`, at the outer
edge of Files. That edge must move. Check that the branch strokes connect and
the visible paths and scroll position stay the same.

## Agent controls and jobs

Run `TestRunControlsVisualAcceptance` with `CRUDE_VISUAL_RUN_CONTROLS=1`
at 110×32 and 44×18. Check the activity line, draft and seven synthetic
jobs in the automatic deck. Check the two counts beside Workspace. F2 or
the job count opens Workspace → Jobs. Check that the notice stays unread.
Use Esc to return. Check the page arrows when the list is short.
Click Stop on the activity line. Keep the run and its draft. Use `quit:F9`.
The fixture does not start commands or contact a provider.

Set `CRUDE_VISUAL_SINGLE_JOB=1` for the one-job case. The bottom rule
belongs directly below the command. F3 opens Tools. Check that **Skills**
opens the session switches and `@1` beside the job count opens Tools.
The header must not repeat the server count. Selecting Full Access in the
header opens a warning window with Cancel focused, not a second deck tab.

Use the following fixture at 114×29 and 40×18 to check slash suggestions.
Type `check this /`. The list spans the composer. Press Down, type `sett`,
then press Escape. Check that the full draft stays in the composer.

For `TestPersistentVisualAcceptance`, set `CRUDE_VISUAL_PERSISTENT=1`.
Type `/persistent` and press Enter. Only `test-model` offers Persistent in
this simulated catalog. Press Enter to enable it. Check the infinity mark at
102×25 and 40×18. Run `/persistent` again to restore the previous effort.
The window uses a test account. The separate opt-in live test sends only a
synthetic timer request to the selected ChatGPT account.

For `TestImageFileVisualAcceptance`, set `CRUDE_VISUAL_IMAGE_FILE=1` and
`CRUDE_VISUAL_PDF` to an absolute PDF path. F2 opens a copy with a temporary
client profile. Use B to bookmark the page. Select text and press M. Check that
C and X place a comment and a text box. A opens the list. Check the mark at
both zoom levels. Closing the viewer must leave the source file unchanged.

## Agent work on a page

`TestLiveReaderAgent` in `./app` is a real model in the real interface. It has
only Crude's own commands, a private home and a scanned exam of two pages that
is made for the test, so a model must look at the page to read it. Build
`go test -c ./app` and select it with `-CrudeBin`. Pass
`-CrudeArgs '-test.run=^TestLiveReaderAgent$ -test.v -test.timeout=16m'` and set:

- `CRUDE_READER_CONFIG`: the absolute path of a Crude `config.json`. The test
  copies one account into memory, without its refresh token.
- `CRUDE_READER_ACCOUNT`, `CRUDE_READER_MODEL` and, when the model has levels,
  `CRUDE_READER_THINKING`.
- `CRUDE_READER_TRACE`: a file for the commands and results as JSON lines. It is
  written after a clean exit.
- `AWAIT_SECONDS=300`, because `await:` waits for an answer.

For a text document set `CRUDE_READER_FILE_TOOLS=1`, open `homework.typ` and ask
for its answer and a correct formula. The model then has the file tools and no
Full Access, so answer each request yourself. The live view must show the
changes.

Press Enter to trust the folder, open `exam.pdf`, return to the chat, ask and
wait for `await:turn 1`. Try a strong and a small vision model. Check that the
page opens beside the chat, that the note names the agent and its page, that
the answer is on the page in the right place, and that the note and the frame
go when the answer ends. Ask for a drawing on page 2: the view must go there.
At 60×30 the chat stays and the footer has the note. Without a question, press
D in the page for the ink palette and draw with each tool at 170×46, 60×30 and
44×20. Each run uses the account's quota.

## Native image acceptance

Windows Terminal 1.22+ can use Sixel for Crude's file-image tabs and native
attachment previews. Crude must receive DA1 feature 4 and measured cell pixels;
the presence of `WT_SESSION` alone is not acceptance. Kitty stays preferred on
terminals that confirm both protocols.

Build the viewmodel test binary with the native cgo environment, then run
`TestImageFileVisualAcceptance` with `CRUDE_VISUAL_IMAGE_FILE=1` or
`TestSixelAttachmentVisualAcceptance` with
`CRUDE_VISUAL_SIXEL_ATTACHMENT=1`. Set `CRUDE_VISUAL_EXPECT_GRAPHICS=1` and
`CRUDE_VISUAL_EXPECT_SIXEL=1`. If the disposable workspace asks for trust,
choose **Open in restricted mode** before F2. The file fixture emits `ready`
when that prompt opens, for `await:ready` followed by `key:Enter`.
F2 enters the real file/reference open path; F9 checks the last painted image
placements, exits and writes `PASS image native`
to `CRUDE_CAPTURE_EVIDENCE` only after the program returns and assertions pass.
Use `quit:F9`. Fixtures never print test failures into a running TUI.

For a PDF, set `CRUDE_VISUAL_PDF` to a synthetic document with several
Persian lines, a red and blue gradient diagram on white and dark labels.
Use `TestImageFileVisualAcceptance` as above. At 112×31 and 54×18, select
from the first line to the fourth with `dragburst:`. Start on text, not
the margin. Check for one even tint per line and no loading stripes.
Press Esc, scroll until the figure crosses a strip boundary, then press I
twice. The original and themed views must agree on the color names and
positions. Check the highlights and the bottom of the figure for holes or
seams. Zoom twice with `key:=`, press P and drag horizontally over text.
The page should follow the pointer. Finish with `quit:F9`.

For an SVG, also set `CRUDE_VISUAL_SVG=1` in the file fixture. Record
the transition with `video:start`, `key:F2`, `sleep:3` and `video:stop`.
Measure from the first frame with the file
tab to the first drawing. Check that refinement does not blank it. Check
that the three view modes, zoom and Fit share one strip. Check the
two-color **Build pipeline** heading, **Test**
and **Ship**, the curved arrow, the grid and the shadows at desktop and narrow
sizes. Close the sidebar for a wider preview on a phone. F9 requires a
drawing in the SVG tab, not a raster image tab.

For inline rendering, use synthetic `.md` and `.typ` files. Put a plain
title above 12 paragraphs like `Case 1: $x^2 + 1$ and $y_i = 2$ imply
$z^3 + 3$ with $p = 4$.` Use distinct numbers for all 48 equations.
Record opening the file, dragging across two lines from inside a drawing,
clearing the selection, clicking one equation and pressing Esc. Repeat
at a narrow width, choosing coordinates from the wrapped lines. Look for
readable text before first paint, no stripes or blank intervals, selection
behind the ink and only one open formula. Check the recording timestamps:
the recorder can miss a short blink. `TestSixelInlineFirstFlushAndSelection`
replays the writer's first flush without waiting for a later repair.

`TestModelFileVisualAcceptance` with `CRUDE_VISUAL_MODEL_FILE=1` does the same
for a 3D model tab. F2 opens a small cube through the real file open path. F9
checks that the model tab is mounted and that it shows a picture with the
expected protocol, then writes `PASS model native`. Use arrows, `+` and `W`
between the shots to see the model turn, zoom and change style.

Capture sequentially at 160×40 and 80×24. Check the synthetic image's small
text, fine checker pattern, colour gradient, zoom/pan, window cover/uncover and
close/reopen. Dithering reduces Sixel's colour bands; its 256-colour palette is
not full RGB. Pixel and alpha regressions also decode the actual writer output
through the existing VT/Sixel parsers.

## Errand usage ring acceptance

Build the native viewmodel test binary. Run `TestErrandRingVisualAcceptance`
with `CRUDE_VISUAL_ERRAND_RING=1`. For native images set
`CRUDE_VISUAL_EXPECT_GRAPHICS=1`, `CRUDE_VISUAL_EXPECT_SIXEL=1` and
`CRUDE_FONT=0`. Leave `NERD_FONT` unset. Set `CRUDE_VISUAL_WT_FACE` to
the capture profile's actual face list. The fixture mirrors that list in
its disposable home for the font probe. With the default JetBrainsMono NF
profile, check for a 2.2 display aspect in the evidence, not the virtual
Sixel aspect of 2. The fixture repeats the product probe through the real
writer after the test shell's synthetic initial size. F9 checks all twelve
painted markers against the native placement. Compare the ring center with
the folder and Settings gear. Check all three rows for clipping. F7 switches dark and light
themes. Check the ring on both backgrounds.

For the text fallback, unset both graphics expectations and install the
working tree's Crude RTL first, as setup does: a content-named
copy in `%LOCALAPPDATA%\Microsoft\Windows\Fonts` and its per-user
registration. Use a Windows Terminal profile whose face list names
`Crude RTL`. Set `CRUDE_VISUAL_EXPECT_CRUDE_FONT=1`. Test binaries isolate the user profile
(`internal/testhome`), so the font probe cannot read the terminal settings
there; also set `CRUDE_FONT=1` and `NERD_FONT=1`. Check the probe itself
with a normal build in the same profile. Use `await:ready` and `key:Escape`,
then F2 to F6 for 72, 100, 15, 0 and 38 percent. Check that each state is
one closed circle around the star, with no gap at the cell edges, a heavier
arc for the remaining usage and warning ink at 15 and 0 percent. `quit:F9`
checks the painted cells and writes `PASS errand ring`. Capture 160×40 and
80×24 in separate windows. At 50×22, use Menu → Errand instead of the rail.

## Capability mention acceptance

Compile the native `tui/viewmodel` test binary and select
`TestCapabilityMentionVisualAcceptance` with `CRUDE_VISUAL_CAPABILITY_MENTION=1`.
Capture 160×40 and 80×24 in separate windows. Dismiss any trust prompt, press
F2 to type `@`, then capture the list. Press Down and Tab to select the
same-name MCP row. Capture the chip. Quit with F9; the fixture must report
the exact inserted chip and exit successfully.

## Settings page acceptance

Use a disposable home and workspace with the real executable. Capture at
160×40, 80×24 and 50×22 in separate windows. Open Settings from the gear,
then select Appearance, Editor and Terminal. Verify that each is a distinct tab
and that its content does not repeat the tab title. Change scope in the sidebar
and verify the workspace label and inherited values. At 50×22 the navigator
and page appear separately; use the gear to return to the navigator. Check
that a stacked field can be edited and saves without a Save button.

`TestPhoneSettingsNavigatorReturnsToSamePageWithKeyboard` also checks that
Tab from search reaches the scope switch and Esc returns to the same page.

For the Add account wizard, set `CRUDE_VISUAL_SETTINGS=1` and run
`TestSettingsJourneyVisual`. F2 opens Accounts and F3 starts the wizard.
Down, Enter selects Custom. Check the address example and optional key.
Esc returns to the connection choices. F5 opens Editor. Ctrl+F opens Find
without a Back link on desktop; 50×22 retains Find and Back for touch.
Set `CRUDE_VISUAL_SETTINGS_WINDOW=1` to exercise the modal instead of tabs.
F12 opens Memory Agent. Check for one plain Back arrow beside the breadcrumb
in the window. Open **Advanced**. Check the ranking switch and model pickers,
then scroll through the other topics without opening another heading.
Use `CRUDE_VISUAL_SETTINGS_TOUCH=1` on a narrow grid to check the phone header.
Quit with `quit:F9`. Do not enter real credentials in a capture.

For clipped notebook outputs use `TestModelFileVisualAcceptance` with
`CRUDE_VISUAL_MODEL_FILE=1`, `CRUDE_VISUAL_NOTEBOOK_MEDIA=1` and both
native graphics expectations. Press F2 after the trust choice. Scroll from
**Tetra** into the two-color PNG. Check both edges and use F9 to exit.

Use `CRUDE_VISUAL_NOTEBOOK_PICKER=1` with `TestNotebookPickerVisual` to
open a disposable notebook at **Choose kernel**. Check **Jupyter server**,
**Environment folder** and **Set up with Errand** at 135×36 and 50×22.
Cancel without submitting a credential or setup request. Quit with `quit:F9`.
Add `CRUDE_VISUAL_NOTEBOOK_SYNTAX=1` for the C++ fixture. Close the picker,
press Enter, End and Alt+Down. Check the plug, Run all, and the two repeated-key
tooltips. The line must move with syntax colors intact. For nearest-first
folders set `CRUDE_VISUAL_FOLDER_DEPTH=1`, run `TestFolderDepthVisual`, type
`download`, then use `quit:F9`. The root Downloads must be first and selected.

For **Open File**, also set `CRUDE_VISUAL_OPEN_FILES=1`. Select **Open in
restricted mode** on the test workspace. After the decision settles, press
Ctrl+O. Compare the picker with the Files tree at 160×40 and 50×22. Check
the aligned **Places** and **Drives** columns and the filled folder symbols.
Type `png|svg` and use `quit:F9`. Only `photo.png` and `drawing.svg` should
remain.

## Limits

- The physical desktop must be available and unlocked.
- A user focus change during a capture intentionally fails closed.
- NirCmd captures the active window, so exact foreground verification is part
  of the safety contract.
- The workflow validates the user's configured Windows Terminal profile and
  font. It does not alter terminal settings or infer a font from the operating
  system.
