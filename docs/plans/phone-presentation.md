# Phone-size presentation

> Status: IN PROGRESS — browser delivery and pairing decided; implementation
> and physical-phone acceptance are open.

## Goal

Crude must work as a phone-size TUI in the browser. The user's core serves a
small HTML/JS page, a **Crude TUI Wasm build** and **Ghostty Wasm** at the
same HTTPS URL used by the native desktop remote client. The person exposes
that URL through a tunnel or network of their choice and pairs the phone by
QR code. The [paired HTTPS plan](core-protocol-v2.md#remote-transport-replacement)
owns the endpoint, authentication, resume and removal of the old carriers.
The core keeps sessions, agents, documents and terminals; the phone is a
detachable shell, not a second core or a remote terminal running Crude.

## Starting point

- Each shell feature owns its state in one struct held by `App`, for example
  `App.git gitFeature` in `tui/viewmodel/git_feature.go`
  ([code map](../architecture/code-map.md)). Methods that use only that state
  are methods of the feature.
- The remaining `App` methods compose features with workspace services, focus,
  layout and feedback. They stay on `App`.
- A feature becomes its own Bubble Tea sub-model only where the phone layout
  needs it. Do not split features that the phone does not change.

## Browser shell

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

- Which surfaces the phone shows first, and how it moves between them.
- How layout chooses the phone presentation: by size alone or as a separate
  shell profile.
- Which browser input and display adapters satisfy the existing TUI contracts
  without adding a second editor, terminal or interaction model.

## Acceptance

- Scan a QR and pair from physical iOS and Android phones to a separate core
  host through HTTPS. Pair the installed native desktop at the same URL and
  verify the same workspace, session and document state in both shells.
- In portrait and landscape, open, edit and save a file, submit and steer a
  prompt, approve a request and use an embedded terminal. Check the soft
  keyboard and selection, paste, Unicode and right-to-left input, panes and
  tabs, context menus, media and legible failure/recovery states. No
  desktop-only shortcut may be required for a core action on touch.
- Sleep, rotate, resize, reload and roam networks with dirty text, an agent
  turn and a busy terminal. Resume once without duplicate input, stale
  frames or a lost draft. Revoke a device and verify it cannot reconnect.
- Record cold asset download/startup, input-to-paint and expansion to the
  new viewport, memory, and reconnect under loss and bulk traffic. Keep
  desktop baseline gates and run the
  [remote per-feature matrix](core-protocol-v2.md#per-feature-validation-and-fuzzing).
  Browser emulation or a local screenshot does not replace physical-phone
  evidence.
