# Phone-size presentation

> **Status: not started.** This is the next piece of work after the shell
> feature refactor. Write the decisions and stages below before any code.

## Goal

Crude must work as a proper phone-size interface: a Ghostty WASM page in a
browser, reached through a tunnel (Tailscale, Cloudflare Tunnel) to the user's
core. The core keeps sessions, agents and terminals running; the phone is
another shell that attaches to it, like a desktop window or `crude --ssh`.

## Starting point

- Each shell feature owns its state in one struct held by `App`, for example
  `App.git gitFeature` in `tui/viewmodel/git_feature.go`
  ([code map](../architecture/code-map.md)). Methods that use only that state
  are methods of the feature.
- The remaining `App` methods compose features with workspace services, focus,
  layout and feedback. They stay on `App`.
- A feature becomes its own Bubble Tea sub-model only where the phone layout
  needs it. Do not split features that the phone does not change.

## Open decisions

- Which surfaces the phone shows first, and how it moves between them.
- How the page reaches the core and authenticates, within the
  [network](../reference/network.md) and
  [core client protocol](../reference/core-client-protocol.md) contracts.
- How layout chooses the phone presentation: by size alone or as a separate
  shell profile.
