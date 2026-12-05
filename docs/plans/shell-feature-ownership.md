# Shell feature ownership (blocking)

> **Status: in progress. This is the current priority.** The project owner
> decided on 2026-12-05 that this restructuring is immediate action. **No other
> development starts until it is complete.** Every agent reads this plan before
> any work and continues it before any other task.

## Why

Crude must stay maintainable for years of optimisation and new features. It
must also work as a proper phone-size interface: a Ghostty WASM page in a
browser, reached through a tunnel (Tailscale, Cloudflare Tunnel) to the user's
core. A phone layout needs each shell feature to own its state and to render
its own compact layout. The shell does not allow that today.

The owner's acceptance rule: the code does not need to be "super modular", but
it must be clean enough that other developers can maintain it for years
without criticism.

## Measured starting point (2026-12-05)

- `tui/viewmodel.App` had **357 fields**. **237 of 249** production files in
  `tui/viewmodel` are methods on `App`. This is the main maintenance risk.
- Git alone: 37 App fields and 38 files (8,921 lines). The Git files read 51
  shared App fields and call 53 other App methods; 31 other files call into
  Git. A Git "controller" with an interface back into App would need about 50
  methods: that is a god interface, not a boundary.
- `workspace`, `core` and `app` roots were measured and **stay as composition
  roots**. Their remaining methods only wire owners together (for example the
  Workspace Git methods pass Git, Local History and the open documents to each
  other). Moving that wiring into "services" would only copy pointers and
  forward calls, which [code layout](../reference/code-layout.md#layout-owner)
  rejects. Real owners were extracted: `workspace/livedoc` (documents, LSP
  views, reviewed edits, insight, managed executions) and
  `workspace/editorprediction` (Errand suggestions).

## Stages

1. **Group feature state** (first pass done, verification in progress). Each
   feature's App fields moved into one feature struct held by App, for example
   `App.git gitFeature` in `git_feature.go`. The rewrite is type-checked and
   changes no behaviour. `EditorState`, `Tree` and `AgentView` stay: they are
   already feature models.
   Done (19 features): git, editor, terminals, errand, composer, comparison,
   thinking, savedViews, hub, history, tree, find, sessions, lsp, plans,
   capabilities, launcher, agents, workspaces. App went from 357 to 186
   fields. Remaining single-feature fields (chat, panes, project, diagnostics
   and similar small groups) move in the same way before stage 2 ends.
2. **Move feature-only methods** onto their feature struct. A method that reads
   only its feature's state and its feature's services becomes a method of the
   feature. Start with Git's repository path index, commit-message stream
   updates, and cancel methods for file review and line history. Keep methods
   that publish across Git, editor projections and workspace generations on
   App. App keeps routing, focus, layout and the frame.
3. **Feature sub-models.** Turn each self-contained feature into a Bubble Tea
   sub-model with its own messages, `Update` and layout, in its own package
   under `tui/`. Start with Git. Verify each feature in the real UI with
   `scripts/tuishot.ps1` at desktop and phone sizes before the next one.
4. **Phone layout.** Add the shell's compact phone layout on top of the
   feature sub-models: one feature at a time on screen, touch-size targets,
   no hover-only actions.

## Rules while this plan is open

- Do not start other features, redesigns or performance work.
- Do not add a field to `App` that belongs to one feature. Put it in that
  feature's struct.
- Do not add a forwarding service, alias or god interface to make a split look
  done. Move state and the code that owns it together.
- Keep every gate green after each step: build, `go vet ./...`, wiregen check,
  `make conventions`, docs and design audits, and the focused tests of the
  touched packages. Run the full serial suite at the end of each stage.

## User-reported shell corrections

The owner asked to fix workspace switching, simplify job output, and review
Crude's messages while this refactor is open. Leave other development blocked.
Workspace switching after restart passed the owner's check. The job output
reader uses one terminal stream for the command and its output.

The wording review covers Crude-authored errors, warnings, notices and status
text, not what the user, model, tools or processes write. The first pass
removed shared failure-dialog filler and checked direct notices, panel text,
and dialog fields. It also checked the Settings save and connection paths,
the startup chooser, installer release lookup, and selected Git,
Local History, and editor messages.
`textgate` runs in the design audit. It does not resolve messages passed
through variables or assembled elsewhere.

Continue the review at the message producers, not just the renderers. Check
Settings validation and status, workspace and editor banners, agent-system
messages in chat, and CLI and installer errors. In Settings, start with the
account and language-server forms and the capability details pages. Start the
status and chat pass at the workspace status and run recovery producers, since
they feed more than one view. Use the actual failure or stopped operation on
each surface to check the reason, the safe next step and the placement of
technical details. Keep real diagnostic evidence.

## Acceptance

- `App` holds only shell-wide state (window size, focus, frame, routing) and
  one field per feature.
- Each feature's methods live with its state; no file mixes two features.
- Each feature renders a usable layout at desktop and phone sizes, checked in
  native captures.
- All gates and the full serial suite pass.
