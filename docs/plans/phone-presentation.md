# Phone-size presentation

> Status: IN PROGRESS — compact navigation and browser delivery are implemented.
> A finger in the browser gets the touch chrome of the
> [compact shell](../architecture/shell-host.md). Complete the journeys below on
> native terminals, Android and iOS.

## Current checkpoint

The phone design a finger gets today, checked on an Android phone (Redmi,
Chrome 159, 45×47 cells) through a paired preview core over Wi-Fi:

The rules behind every page are in
[phone layout rules](../guides/component-authoring.md#phone-layout-rules).

- **App bar:** Menu on a tab's list, Back on a page; the name of the place; at
  most two commands (Save, New terminal, More); the connection signal as the
  last item of every page.
- **Tab bar:** Agents, Files, Changes and Terminal as icons, the active one on
  a pill, a count as a badge. On its side the phone has a navigation rail.
- **Drawer:** the workspace with its branch (a tap switches), files with
  unsaved work, then the tools with their counts, Errand and Settings. A drag
  or a flick opens and closes it.
- **Back** goes to the place a page was opened from and lets a file, a picture
  or a review go (`phone_places.go`). A file with unsaved work stays open in
  the drawer. The device's Back does the same.
- **Start page and workspace home:** the last work is a card with the accent
  button, the other workspaces follow with their folder and last use, and New
  workspace is a quiet button.
- **Lists:** touch rows, a search bar, sections that fold. A long press gives
  the menu of a row. A command that destroys something is last.
- **Tabs in a page** run from edge to edge and scroll under the finger
  (`tabs_phone.go`).
- **Workspace, Settings, Session Settings, Performance and Problems** are phone
  pages with native rows, switches and fields, not reduced desktop pages.
- **Chat:** the [compact view](../reference/chat-activity.md) folds finished
  steps to one line each; a tap opens them. Approvals, questions and decisions
  are cards with touch buttons.
- **Viewers and code:** the document takes the width. The diff wraps, and a
  notebook shows a cell's count above it. The tools are in More.
- **Terminal:** the text runs from edge to edge. New terminal and the
  terminal's menu are in the app bar.
- **Menus and dialogs** are bottom sheets. The title of a confirmation is the
  question; a text prompt has a full touch field. Notices are a snackbar in the
  calm fill of floating bars.
- **On its side** the phone keeps its rows for the content: Find is one row, the
  composer one line, and a question has its answers beside the text.
- **Keyboard:** it comes up only for a tap in text or a popup made for typing.

Remaining at this checkpoint:

- iOS and the native-terminal capture of this design are not verified yet. The
  half row between a title and its notes needs the browser client; a native
  terminal shows them on two adjacent rows.

## Goal

Crude must be fully usable at phone size in both the **native TUI** and the
**paired browser TUI**. Narrowing the installed client must give the same
compact layout with a local or remote core, without requiring browser pairing.
Chat is the usual starting point, not the limit of the layout. Editing files,
reviewing changes, using terminals and changing settings must work at the
same size without a wider window or a desktop-only shortcut.

The [paired HTTPS plan](core-protocol-v2.md#remote-transport-replacement) owns
the endpoint, authentication, resume and remote carrier cutover. The core
keeps sessions, agents, documents and terminals. Both clients are detachable
shells, not second cores.

## Layout and navigation

- Verify the [compact shell](../architecture/shell-host.md) at the 60-column
  boundary with short grids and a soft keyboard. Keep important actions
  reachable without hover, right-click, drag or a hardware keyboard. Verify
  switching conversations directly from the chat title and opening urgent
  notices while a draft is visible.
- Use the existing [pane and tab identities](../reference/main-view-panes.md)
  to open exact tabs, including tabs in hidden split groups and floating panes.
  On entry show the current view; do not send a person editing a file back
  to Chat. Where two views no longer fit, offer an explicit switch between
  them. Going wide restores the retained split and dock arrangement. Resize
  and Back must not close tabs, discard drafts or restart a run or terminal.
- Use the [shared Settings sidebar and page placement](../reference/main-view-panes.md#settings-pages):
  the hamburger opens the shared category search, then the selected Settings
  tab fills the screen. Stack labels and controls where needed. Keep scope,
  validation, automatic preference apply, item actions, and Back reachable.
  Moving between the list and page preserves the same owner and pending write.
  Test both the Tabs and Window preferences.
- Follow the [capability mention contract](../reference/capabilities.md#composer-mentions).
  Do not bring back Skills or MCP as navigator destinations. Keep management
  in Settings, the session commands and palette actions, and the shared `@`
  list and chips. Fit the list above the composer without losing draft focus
  or submitting when a mention is picked.

## Compact chat and composer

- Show user messages and follow-ups, agent replies and requests that need
  attention. Replace routine tool and thinking rows with one live activity
  line: a theme icon and a plain description such as **Checking the save
  flow**. Use **Working…** if there is no reliable description. Reuse
  [the shared activity strip and tide](../reference/chat-activity.md); animate
  active work only and do not reflow chat on animation ticks.
- Keep approvals, questions, actionable failures and recovery visible. Give
  the live line and chat actions an **Activity** route to the exact run or
  turn, with the original calls, output, thoughts and diffs available under
  disclosure. The compact transcript changes what is shown by default, not
  what is retained. Do not change the desktop transcript. Live and reopened
  chats use the same compact projection. Keep a reader's place while new
  replies arrive; offer a jump to the latest reply.
- Use **one primary composer button** with a stable location and a label that
  matches its current action:

  | Run and draft | Primary action |
  |---|---|
  | No active run; sendable draft | **Send** |
  | No active run; empty draft | **Talk** when an account and a microphone are there, otherwise **Send**, unavailable |
  | Active run; empty draft | **Stop** this run |
  | Active run; sendable draft | **Send follow-up** through the existing input path |
  | Draft present but blocked or already submitting | Keep the send action unavailable; never substitute **Stop** |
  | Stop requested but not settled | Show **Stopping…**; do not submit or request Stop again |

  While drafting during a run, **Stop** remains available in the run actions
  menu, not as a second composer button. An action change during a press must
  not turn an intended Send into Stop or stop a different run. Use the
  [existing composer](../reference/text-input.md#composer), input receipts and
  exact-run stop command. Clear only the submitted draft revision when its
  receipt confirms acceptance. Stop, refusal and an uncertain receipt must
  not consume unsent text or cause a second send. Blocking questions and
  approvals keep their own controls. Give the button a generous target and
  keep it above the soft keyboard; grow the composer within a height budget,
  then scroll the draft.

## Full file editing at phone size

- Use the [shared editor](../reference/editor.md), not a read-only preview or
  a separate buffer. Open an existing file from Files, search, an open tab or
  a source link. Open the exact existing editor when there is one, with its
  dirty text intact; a source reference lands at its line and column. Follow
  the [attachment navigation contract](../reference/text-input.md#composer)
  rather than inventing a phone-only preview route.
- Make typing, caret movement, selection, clipboard, undo/redo, find/replace,
  Go to Line, completion and snippet navigation usable with touch and the soft
  keyboard. Expose **Save**, **New File** and common edit actions through
  visible controls or the shared editor actions. Keep wrap or horizontal pan,
  the selection and the caret usable as the viewport changes. Use the
  [editor experience plan](editor-parity.md) and
  [local editor automation](../reference/editor.md#local-snippets-and-abbreviations) for action
  semantics; compact controls call those same actions, including when a
  keyboard-only trigger has a menu equivalent.
- Support named-file saves and first save of an unnamed buffer. Fit location
  search, filename, encoding and decisions in the shared Save File flow;
  navigate in steps if needed instead of clipping it. Keep dirty-close choices,
  overwrite review, disk-conflict comparison and recovery available on the
  same viewport. Follow the [editor file workflows](editor-file-workflows.md)
  for exact bytes, identity, receipts and conflict handling. Do not make an
  operation write different bytes or abandon work because of screen size.
- Preserve the file's caret, selection, reading place and undo history when
  switching to chat or another tab and back. Navigation between editor and
  chat must not send a composer draft or write a dirty file outside its
  existing save policy. Apply the same full-width treatment to terminal input
  and scrollback, Git review and other decision surfaces; keep their existing
  owners and exact-target commands.

## Shared implementation

- Put Compact in the [existing shell Host and layout](../architecture/shell-host.md).
  Reuse feature owners, components and command paths. Do not build a second
  shell tree for each client or refactor features that the layout does not change.
- First verify Compact on the installed native client, including file editing
  and save, so layout defects are not gated on browser delivery. Then verify
  the same journeys through the paired browser on real phones. Shipping
  neither a chat-only native preview nor the browser alone closes this plan.

## Browser shell

The [browser shell](../reference/browser-shell.md) runs the shared TUI on
its host. Test the Go Wasm link and Ghostty Wasm terminal together. Verify
real input, media, clipboard, offline recovery and version transitions on
both mobile platforms, including a user-managed HTTPS endpoint.

## Open decisions

- Confirm Compact's entry and exit widths and minimum usable grid from native
  and physical-phone journeys.
- Confirm which browser input and display adapters meet the TUI contracts,
  including soft-keyboard composition, selection and clipboard.

## Acceptance

- **Native terminal:** use the [repository capture workflow](../guides/validation.md#visual-capture)
  on supported native shells. Exercise real input at 44×28 and 32×20 and
  cross the Compact threshold in both directions. Check that the closed
  navigator consumes no columns, only one primary surface is shown, and
  widening restores the desktop layout without dropping work.
- **Chat and navigation:** switch chats, send and steer, stop with an empty
  draft and stop from run actions with a draft. Check pending and uncertain
  sends, press across a state change, and reopen the transcript. Routine tool
  rows must be absent in chat, the exact audit must be reachable, and prompts
  for approval and questions must still work. Open Settings from the menu and
  an exact deep link; test save, failure and Back with a dirty page.
- **Editor journey:** find and open a file; select, paste, undo/redo, search
  and edit; switch to chat; then return and save. Check the actual saved bytes
  and preserved editor state. Create an unnamed file and do its first save.
  Exercise cancel on dirty close, an outside-edit conflict, comparison and
  recovery. Repeat with long lines, Unicode and right-to-left text. A wider
  window must not be needed to reach an edit or save decision.
- **Physical phones:** pair iOS and Android browsers to a separate core by QR.
  Pair the installed native client at the same URL and verify the same
  workspace, session and document state. Repeat the chat and editor journeys
  in portrait and landscape, with the soft keyboard open and no hardware
  keyboard. Check input composition, selection, paste, media and actionable
  error states. Review a diff and use an embedded terminal with usable
  scrolling and access to keys such as Ctrl, Esc and Tab. Record the device,
  grid and terminal/input limits.
- Sleep, rotate, resize, reload and roam networks with dirty text, an agent
  turn and a busy terminal. Resume once without duplicate input, stale
  frames or a lost draft. Revoke a device and verify it cannot reconnect.
- Record cold asset download/startup, input-to-paint and expansion to the
  new viewport, memory, and reconnect under loss and bulk traffic. Keep
  desktop baseline gates and run the
  [remote per-feature matrix](core-protocol-v2.md#per-feature-validation-and-fuzzing).
  Browser emulation or a local screenshot does not replace physical-phone
  evidence.
