<p align="center">
  <img src="assets/crude-icon.svg" width="96" height="96" alt="Crude icon: a drop of crude oil with a terminal prompt">
</p>

<h1 align="center">Crude</h1>

<p align="center">
  <strong>An open-source, cross-platform agentic development environment (ADE) for the terminal.</strong><br>
  AI agents, a language-server editor, persistent terminals and Git review in one workspace.<br>
  Any hosted or local model. Right-to-left languages in every pane.
</p>

<p align="center">
  <a href="https://github.com/opencrude/crude/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/opencrude/crude?include_prereleases&amp;style=flat-square"></a>
  <a href="https://github.com/opencrude/crude/actions/workflows/conventions.yml"><img alt="Checks" src="https://img.shields.io/github/actions/workflow/status/opencrude/crude/conventions.yml?branch=master&amp;label=checks&amp;style=flat-square"></a>
  <a href="LICENSE-APACHE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square"></a>
  <a href="#install"><img alt="Cross-platform: Linux, Windows and macOS" src="https://img.shields.io/badge/cross--platform-Linux%20%7C%20Windows%20%7C%20macOS-lightgrey?style=flat-square"></a>
  <a href="#right-to-left-text"><img alt="Right-to-left languages" src="https://img.shields.io/badge/RTL-languages-2ea44f?style=flat-square"></a>
</p>

<p align="center">
  <a href="#install"><strong>Install</strong></a> &nbsp;|&nbsp;
  <a href="#get-started">Get started</a> &nbsp;|&nbsp;
  <a href="#features">Features</a> &nbsp;|&nbsp;
  <a href="#the-road-to-v1">Road to v1</a> &nbsp;|&nbsp;
  <a href="docs/README.md">Documentation</a> &nbsp;|&nbsp;
  <a href="https://opencrude.github.io/">Website</a>
</p>

![A Python cell and its interactive 3D wave plot in Crude’s notebook editor.](assets/screenshot-waves.png)

<details>
<summary><strong>More screenshots</strong></summary>

**Agent sessions** · Follow an agent’s plan and review its changes.

![An agent reports what changed after completing a five-step plan.](assets/screenshot-agent-plan.png)

**Inline documentation** · Look up a symbol without leaving the editor.

![The HTML editor shows browser support and an MDN link for the meta element.](assets/screenshot-editor-docs.png)

**Split panes** · Keep a notebook open beside your code.

![Go source and a Jupyter notebook in adjacent panes.](assets/screenshot-split-notebook.png)

**Image preview** · Inspect a project image at different zoom levels.

![A PNG open in the preview pane beside a Go file.](assets/screenshot-image-preview.png)

</details>

> [!WARNING]
> **Crude is beta software.** Crude and its agents change files and run commands with your user permissions. Crude is not a security sandbox. Commit your work, keep backups and review what agents do.

## Why Crude

Crude puts the whole development loop in one terminal window. You and the AI agents share one workspace: the same editor, terminals, Git and history.

- **Edit by hand or hand off a task.** Agents work beside you with real tools, in the code you have open.
- **Every change stays reviewable.** Agents report back with evidence. You review each diff and keep or discard it.
- **Your work keeps running.** A per-user core keeps sessions, agents and terminals alive when you close the window. Open Crude again, here or from a paired computer, and continue.
- **The harness is yours.** Project guidance, prompts, tools, Skills and MCP servers stay editable. Each agent role can use a different model.

## Install

| Platform | Command |
|---|---|
| Linux x86-64 (glibc 2.35+) | `curl -fsSL https://opencrude.github.io/linux.sh \| sh` |
| Windows x64 (PowerShell 5.1+) | `irm https://opencrude.github.io/windows.ps1 \| iex` |
| macOS | No release yet. [Build from source](#build-from-source). |

On Windows, a normal terminal and **Run as administrator** both work: Crude starts with your account's standard rights either way. If the [release](https://github.com/opencrude/crude/releases/latest) includes `crude-setup.exe`, open it to install without PowerShell. The same release's `crude.exe --install` also works.

Installer-managed copies update themselves. To update by hand, run the same command again. The [installation guide](https://opencrude.github.io/#install) covers the optional GUI window and manual installation.

**Open with Crude** opens a file in the editor or a folder as a workspace.
Right-click a file or folder in Explorer, Finder or a supported Linux file
manager. On Windows 11, check **Show more options**. On Linux, check
**Scripts**, **Actions** or **Send To**. See [desktop actions](docs/reference/updates.md#desktop-actions-and-fonts).

Installers set up the actions and bundled fonts. After copying a standalone
release or updating with a package manager, start Crude once. For a permanent
source build, run `crude --desktop install` from the copy you intend to keep.
Use `crude --desktop remove` to turn the actions off, including after updates.

## Get started

Run `crude` in your project folder. Crude guides you from there:

1. **Confirm the project.** On first use, Crude shows a short introduction and a folder picker that starts at that folder.
2. **Set up AI.** Add a provider account and choose two models: one for the main agent, and a fast, low-cost one for Errand. Errand does background work such as checkpoints, memory and language-server checks.
3. **Give a task.** Type what you want and press **Enter**.

Press **Ctrl+Alt+P** to see every command and its shortcut.

## Ways to use Crude

| Way of working | How |
|---|---|
| **A project workspace** | Run `crude` in the folder, or pick the folder in the project picker. |
| **One file, fast** | Run `crude path/to/file`. The file opens in the full editor without a project scan. **Open folder as workspace** opens the whole project and keeps your unsaved edits. |
| **Several projects** | Open **Recent Workspaces** in the side rail, or **Switch Workspace** in the command palette. Work in the other projects keeps running. |
| **Earlier sessions** | Open **Workspace** in the footer and choose **Sessions**. |
| **A remote machine** | Open **Remotes** in the side rail. In **Add a connection**, paste the pairing link from the server's **Pair a device** and compare the emoji on both screens. The window stays local. Agents, language servers and terminals run on the server. |
| **Other agents** | Use Claude Code, Codex, Gemini CLI and other agent programs as the main agent or as a subagent, through the Agent Client Protocol (ACP). Run `crude --acp` to use Crude as an ACP agent from an editor such as Zed, or from another agent program. Add an **MCP client** account to let an app such as Gemini on the web drive a Crude agent with Crude's own tools. |

A remote machine needs the same Crude build and remote access turned on in its Settings. See [remote sessions](docs/guides/core-shell-workflows.md#remote-computers-and-invocation-selection).

## Features

| Area | What you get |
|---|---|
| **Agents** | Parallel agents and subagents, each with an optional isolated Git worktree. Plan mode, goals, session forks and reports with evidence. Risky commands wait for your approval. The **Board** shows what agents send each other. |
| **Editor** | Completion, hover, rename, code actions, inlay hints, semantic highlighting and project-wide problems from language servers. |
| **Notebooks and images** | Run Jupyter cells, explore [3D plots inline](assets/screenshot-notebook.png) and preview images beside your code. |
| **Terminals** | Embedded terminals built on the Ghostty terminal engine. |
| **Git and history** | Stage or discard files and hunks, and commit. Restore earlier versions of files from Local History. |
| **Context and memory** | Compaction keeps the whole history. Workspace memory keeps decisions, conventions and lessons, and you can search past sessions. |
| **Models and tools** | Any hosted or local model for each agent role. Search for Agent Skills and MCP servers and install them from Settings. |

## Right-to-left text

Many terminals show right-to-left text reversed or with unjoined letters. Crude arranges the text itself, so it reads correctly in every pane, in Windows Terminal and on Linux.

- **Correct order and shape:** the Unicode Bidirectional Algorithm (UAX #9) and letter joining.
- **Logical editing:** the caret, selections, search matches and copied text follow the source order.
- **Mixed text:** code tokens keep their own direction inside right-to-left sentences.
- **A font with the glyphs:** the installers add Crude RTL, a monospace font for right-to-left scripts.

See the [bidi reference](docs/reference/bidi.md).

## The road to v1

Crude is beta and ships often. Version 1 needs the six gates below and two additional workflows, proven on real hardware. The [stable v1 plan](docs/plans/stable-v1.md) has the criteria and the order of work.

| Gate | What v1 requires | Status |
|---|---|---|
| **1. Weak-machine smoothness** | No visible slowdown on a ThinkPad T450-class laptop (dual-core CPU, 8 GiB RAM, SSD): input-to-paint at most 16 ms at p95, and no stall over 32 ms. | Open |
| **2. Trampoline sandbox** | The workspace runs in a throwaway [microsandbox](https://github.com/superradcompany/microsandbox) microVM. A second Crude core on the host hides host details and audits every message in and out. | Open |
| **3. History import** | Search, preview and import sessions from Codex, Claude Code, Cursor, Gemini CLI, OpenCode, Kimi, Droid and Pi without changing the originals. [Implementation task](docs/issues/2026-12-24-external-session-import.md) · [AgentsView readers](third_party/agentsview/CRUDE.md) · [agent-dump browser reference](https://github.com/xingkaixin/agent-dump) | Open |
| **4. Native ACP** | Run vendor agents over the [Agent Client Protocol](https://agentclientprotocol.com/) with your own login and subscription, within the vendor's terms. Crude does not copy, store or proxy your credentials. | Open |
| **5. Bidirectional text** | Right-to-left languages in every pane. | Shipped |
| **6. Plugins** | WebAssembly plugins hosted by wazero, using Crude's own TUI components. The registry ships with an HTTP client, a database browser and a research notebook. | Open |

| Additional v1 requirement | What it means | Status |
|---|---|---|
| **Native Jupyter notebooks** | Open, edit, run and save `.ipynb` notebooks in Crude. Use kernels on the core and see the same cells and outputs on desktop and phone. | Open |
| **Mobile Wasm TUI and paired desktop** | Expose one HTTPS URL for your core using Tailscale, a tunnel or your own proxy. Scan a QR code to load the Crude page, with Ghostty Wasm and the Go Wasm client, and pair your browser. Tap **Pair**, then check four pictures on your computer. Pair a native desktop at the same URL. QUIC and SSH are gone; native local sockets and pipes stay. See [browser shell](docs/reference/browser-shell.md). | Built; real-browser and distinct-host acceptance open |

## Build from source

You need the Go version in [`go.mod`](go.mod), Zig 0.16.0 and Git. Linux also needs a C compiler, libc headers and `tic` from ncurses.

<details>
<summary><strong>Linux</strong></summary>

```bash
make libghostty
. scripts/libghostty_env.sh
go run .
```

Run `make build` for a standalone binary.

</details>

<details>
<summary><strong>macOS</strong></summary>

Install the Xcode Command Line Tools (`xcode-select --install`), then run:

```bash
make libghostty
make build
./crude
```

You do not need the Ghostty app, full Xcode or a Metal device.

</details>

<details>
<summary><strong>Windows</strong></summary>

```powershell
scripts/bootstrap_libghostty.ps1
. scripts/libghostty_env.ps1
go run .
```

</details>

Source builds use the `~/.crude-dev` profile, separate from the installed release in `~/.crude`. Set `CRUDE_HOME` to use another profile.

## Documentation

- [Documentation index](docs/README.md): architecture, feature contracts and guides.
- [Code map](docs/architecture/code-map.md): which package owns what.

## Contributing

[Report a problem or suggest an improvement](https://github.com/opencrude/crude/issues/new/choose). For a display bug, attach a screenshot. For an interaction bug, show the screen before and after the input. Remove private content first.

Pull requests are welcome. Read [AGENTS.md](AGENTS.md) first: it has the rules for every change and a map to the detailed contracts. Run `make hooks` once per clone so that `git push` runs the same checks as CI.

If Crude is useful to you, star the repository. It helps other developers find it.

### Contributors

- [Mohsen Jadidi (@mnjadidi)](https://github.com/mnjadidi): multi-repository Git workflows and repository navigation ([#8](https://github.com/opencrude/crude/pull/8), [#9](https://github.com/opencrude/crude/pull/9)).
- [AlirezaByteLabs](https://github.com/AlirezaByteLabs): a crash fix in the Files panel ([#10](https://github.com/opencrude/crude/pull/10)).

See [all contributors](https://github.com/opencrude/crude/graphs/contributors).

## Privacy

Crude sends no telemetry, analytics or usage data. It connects only to:

- The model providers you configure. They receive your prompts and what agents send, such as file content and command output.
- GitHub, to check for and download Crude updates. Turn this off in Settings > General > Updates.
- Search engines and web pages, when you or an agent use the web tools.
- Servers you add: Git remotes, MCP servers and paired computers.
- Package sources, when Crude installs a language server, Skill or MCP server under your install settings.

The install commands download Crude from GitHub. On Windows, they also download the Git shell and the window font when the computer does not have them.

## License

Crude's own code is licensed under [Apache-2.0](LICENSE-APACHE). [`LICENSE-MIT`](LICENSE-MIT) applies only to included third-party code. Third-party code keeps its own license: see [NOTICE](NOTICE) and the [Codex attribution](agent/codexio/NOTICE).
