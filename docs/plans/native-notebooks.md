# Native Jupyter notebooks

> Status: IN PROGRESS — v1 requirement; implementation and acceptance are open.

## Product contract

Open `.ipynb` in an ordinary Crude tab as a native cell editor, not just JSON,
a preview, an external Jupyter web view, or the source-grounded NotebookLM-like
plugin in [Gate 6](stable-v1.md#gate-6-plugins). The same notebook works in the
local native TUI and the paired desktop and mobile Wasm shells. The
[Jupyter notebook format](https://nbformat.readthedocs.io/en/stable/format_description.html)
and [kernel messaging](https://jupyter-client.readthedocs.io/en/stable/messaging.html)
are the compatibility contracts. Crude does not require the JupyterLab UI or
a kernel installed on the shell device.

## Ownership

- The core's shared document service owns notebook bytes, revision, accepted
  edits, Undo, Save, conflict recovery and Local History. Cells and outputs are
  projections of that document, with stable cell IDs and fenced operations.
  Do not keep a second saved notebook model or write independent cell files.
  Read and save supported v4 notebooks without dropping metadata, attachments
  or unsupported MIME entries. Opening an unchanged file must not dirty it.
  Reject newer incompatible formats and offer a source view; any supported
  older-format conversion uses an explicit saved-data migration.
- Use the shared editor for code and text source, and the shared Markdown,
  rich-text and image paths for outputs. Provide create, insert, move, split,
  merge, delete, type changes, collapse, run and clear-output commands; use
  native focus, edit and cell navigation rather than separate controls per
  shell. Keep text, images, traces and large outputs bounded and scrollable;
  saved active HTML/JS is inert, not a way to run code in the browser shell.
  Preserve unsupported output and label what cannot be displayed.
- A core-owned kernel service discovers existing Jupyter kernels, opens one
  only after a deliberate choice on the trusted core, and owns its process,
  queue and notebook lease. Reuse the kernel protocol, including correlated
  shell replies, output publication, stdin prompts, interrupt, restart and
  shutdown. Kernel installation, process execution and trust follow Crude's
  normal controls. Do not embed Python in Crude or assume every notebook uses
  Python. Kernel credentials and connection files stay on the core.
- Bind a run and every output to notebook identity, exact cell source and
  kernel generation. Reject stale replies from retired kernels and show when
  an output belongs to older source. Closing a tab or losing a remote link
  leaves an owned kernel running; the shell rejoins the same execution. End
  kernels on explicit shutdown or their owning workspace's teardown. Never
  replay a cell on reconnect. Save concurrent content and output through the
  existing document fences rather than overwriting another shell's work.

## v1 acceptance

- Open notebooks produced by Jupyter, preserve round-trip data and read the
  saves in Jupyter. Exercise cell edits and moves, execution, rich output,
  author Undo, external changes, dirty reconnect and recovery, including
  large output, malformed files and unsupported output records.
- Run a real Python and a real non-Python Jupyter kernel. Verify selection,
  queued execution, input prompts, failure, interrupt, restart, shutdown and
  reconnect while output is streaming. Check that the retained run is shown
  once and no cell runs without the requested action.
- Use two shells on the same core, including a real mobile browser and the
  paired native desktop shell. Verify narrow editing and cell navigation,
  scrollback, input prompts and focus. Apply the
  [weak-machine budgets](stable-v1.md#gate-1-smooth-on-a-weak-machine) to a
  dense notebook with a busy kernel; neither output nor other editor actions
  may stall typing.

## Checkpoint 2026-12-11

Done in the native TUI, with tests:

- `text/nbformat` reads and writes v4 notebooks with the file's own JSON
  style and unknown keys; an unchanged notebook is not dirty on open.
- `workspace/kernelruntime` runs real Jupyter kernels in the core: spec
  discovery, a native ZeroMQ (ZMTP) transport with HMAC signing, queued
  runs, stdin prompts, interrupt, restart generations, shutdown, heartbeat
  failure and a bounded event ring. A real Python kernel and a real Bash
  kernel pass the integration tests.
- The `notebook.kernel_*` core methods and the remote shell port.
  `TestNotebookKernelsRunThroughTheCore` runs a cell through the core with
  two attached shells and checks that the second shell finds the kernel.
- `.ipynb` editor tabs show the notebook view. Cell changes are minimal
  editor edits, so Undo, Save and conflicts use the shared document owner.
  Alt+V shows the JSON source. `TestNotebookRunsACellOnTheCoreKernel` runs a
  cell from the tab and reads the output in the saved text.
- Outputs: text, errors, pictures through the shared picture path, and
  Plotly 3D figures as embedded interactive scenes with Kitty or Sixel.
- HTML outputs as aligned tables and text blocks; LaTeX outputs and
  Markdown math as Unicode text; Markdown cell attachments through the
  picture path.
- The Commands list: run above, run below, restart and run all, clear all
  outputs, line numbers and hidden cell input.
- One writer for each run. Each notebook screen sends a client token with
  its runs and polls. The kernel service names one writer in
  `RunInfo.Writer`: the owner while it polls, else the live client with the
  smallest token. Other screens show the run but do not write its outputs.
  A screen that becomes the writer reads the run's events again and writes
  all of its outputs. `TestTwoScreensWriteEachOutputOnce` and
  `TestWatcherTakesOverTheOutputsWhenTheOwnerCloses` use a real kernel.
- glTF and GLB models in model tabs, and model tabs that read the file
  again after an external change.

Open for v1 acceptance:

- The paired desktop and mobile Wasm shells, and the two-shell checks in
  a real browser. These shells are the separate paired-shell gate in
  [stable v1](stable-v1.md); they do not exist yet. `text/nbformat` and
  `tui/scene3d` build for `js/wasm` now. The notebook screen does not:
  `workspace/kernelruntime` and `core/shellport` hold native process and
  storage code, so the kernel contract types must move to a package
  without that code first.
- A notebook whose JSON is formatted by hand takes the detected style on
  the first edit, so the first save can reformat parts of it.
- The weak-machine budgets with a dense notebook and a busy kernel.

