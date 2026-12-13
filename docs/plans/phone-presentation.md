# Phone-size presentation

> Status: IN PROGRESS — shared compact layout and browser delivery decided.
> Implementation, native terminal acceptance and physical-phone acceptance are open.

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

- Choose Compact automatically from the usable terminal width in cells, not
  from the device, transport or user agent. Start testing near 60 columns;
  tune entry and exit widths from real captures. A short viewport, including
  one with a soft keyboard open, reduces chrome and composer height without
  switching layouts on a height-only change.
- Give one primary surface the full width. Replace the persistent rail and
  sidebar with a hamburger button that opens a full-width navigator. Make
  chats, workspace switching, Files, Open Tabs, Terminal, Git and Settings
  reachable there. The chat title can switch conversations directly. Keep
  workspace Errand in the header and make urgent notices reachable without
  a permanent desktop footer. Use explicit Back and action controls; do not
  require hover, right-click, drag or a hardware keyboard on touch.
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
  Do not keep the old Settings modal.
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
  | No active run; empty draft | **Send**, unavailable |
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

Status (2026-12-13): built differently from the first two points below. The
core hosts one TUI for each paired device and streams it to Ghostty Wasm in
the page; the Go code in the browser is the link and terminal stream client,
not the TUI. See [browser shell](../reference/browser-shell.md) and the
[transport status](core-protocol-v2.md#remote-transport-replacement).
Real-phone acceptance below is open.

- The core serves a small HTML/JS bootstrap, the build-matched **Crude TUI
  Wasm** and **Ghostty Wasm** at the same HTTPS URL used by the native remote
  client. The person exposes the URL through their chosen network or tunnel
  and pairs the phone by QR code.
- Build a browser target for the existing Go TUI and connect it through
  [`shellport.Workspace`](../reference/shell-port.md). Keep the shared
  components, views, layout, editing, controls and command routing. Adapt
  renderer output and browser input at the shell boundary; don't rebuild the
  IDE as HTML forms or keep domain state in JavaScript.
- The HTML/JS bootstrap loads versioned assets and bridges browser resize,
  keys, touch, scroll, soft keyboard and clipboard gestures. Evaluate
  [Ghostty Web](https://github.com/coder/ghostty-web) for the outer terminal
  surface. Run its Wasm renderer on the browser side, not a headless Ghostty
  process on the server. Validate the required Ghostty build and cell,
  width, cursor and input behavior before pinning assets.
- Embedded PTYs and their terminal parser remain on the core. The browser
  shell paints the same retained terminal grid and accepts input through the
  same lease as desktop. Ghostty Wasm presents the outer shell; it must not
  replay PTY output into a second authority for scrollback, cursor or screen
  state. Handle terminal media through the shared presentation boundary.
- Compile and test the browser client without pulling native filesystem,
  process, socket or shell administration owners into it. Serve a matching
  asset set from the core. Pairing, offline, reconnect and version failures
  remain navigable; a browser refresh or device rotation does not stop work.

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
