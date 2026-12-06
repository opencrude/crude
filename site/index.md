# Crude — the agentic development environment

> Humans and agents, side by side. Crude is an agentic development environment (ADE) for your terminal: a real editor, language servers, terminals and Git, with a team of AI agents that remember how you work.

Crude is free and open source (Apache-2.0). It is cross-platform: Linux x86-64, Windows x64, and macOS from source. Beta.

**Beta warning.** Crude and its agents can change files and run commands. Agent commands run with your user permissions; Crude is not a sandbox. Commit your work and keep backups. The installer shows this warning and asks for consent before it changes anything.

## Ways to use Crude

One binary covers several workflows.

- A project workspace: run `crude` in a folder, or name it: `crude ~/code/example`. The session stays alive when the window closes.
- One file, the full IDE: run `crude src/main.go`. The file opens, its folder becomes the workspace, and the folder tree stays closed until you ask for it.
- Several workspaces in one window: open another workspace or session without leaving the terminal, and switch with the tabs and the command palette.
- A remote machine over SSH: `crude --ssh build-host --workspace /srv/project` keeps the editor local and runs agents, language servers and terminals on the server.
- From another program: `crude --mcp` offers Crude's control as an MCP server, so a script or another agent can drive a running Crude.

## Right-to-left text

Crude arranges bidirectional text itself: right-to-left languages read correctly in the editor, the chat, the terminal and every dialog, even in terminals that show these languages reversed. The caret, selections, search matches and copied text stay in logical order.

## Install

| System | Command |
|---|---|
| Linux x86-64 (glibc 2.35+) | `curl -fsSL https://opencrude.github.io/linux.sh \| sh` |
| Windows x64 (PowerShell 5.1+) | `irm https://opencrude.github.io/windows.ps1 \| iex` |
| macOS | No release yet. [Build from source](https://github.com/opencrude/crude#build-from-source). |

Both commands run the installer of the latest release. To read the installer first, download it from the release and run it:

```bash
curl -fsSL https://github.com/opencrude/crude/releases/latest/download/install.sh -o install.sh
bash install.sh
```

```powershell
Invoke-WebRequest https://github.com/opencrude/crude/releases/latest/download/install.ps1 -OutFile install.ps1
.\install.ps1
```

Run the same command again to update. In a desktop session, the installer asks whether to add an optional window with its own terminal and font; `--gui` (Linux) or `-Gui` (Windows) adds it without the question. No administrator rights are needed.

### First run

1. Open a terminal in your project folder and run `crude`.
2. Go to **Tools → Settings → Accounts** and add a provider account.
3. Go to **Agents** and select a model.
4. Type your idea in the composer and press **Enter**.

Press **Ctrl+Alt+P** to see every command and its shortcut. Press **Alt+F12** to open the terminal.

## Multi-agent — Work in parallel. Review one report.

Jia, the lead agent, splits a task across child agents. Each one can work in its own Git worktree, so parallel edits stay separate until you review them. Every agent reports back with evidence: the tests it ran and the files it changed.

- Git worktree per agent
- Reports with evidence
- Plan mode & goals

## Workspace memory — Never explain twice. Crude remembers.

Decisions, conventions and hard lessons become workspace memory, each with the evidence behind it. Relevant memories come back in every new session. Long sessions are compacted, never deleted, and every past session stays searchable.

- Six memory kinds
- Search past sessions
- Edit or forget any memory

## Editor & language servers — A real IDE. Not a chat box.

Completion, hover, rename, code actions and inlay hints come from real language servers. Agents ask the same servers for definitions, references and problems. Problems cover the whole project, even files you never opened.

- Semantic colors
- Multiple carets
- Project-wide problems

## Persistent core — Close the window. Nothing stops.

A per-user core owns your sessions, agents and terminals. Close Crude in the middle of a task, come back tomorrow, or attach from another machine over SSH. Builds and agents are still running.

- PTY & ConPTY terminals
- Attach over SSH
- Recoverable runs

## Review & safety — Agents propose. You decide.

Stage or discard every file and hunk. Risky commands wait for your approval. Local History keeps a snapshot of each change, so any file can come back, even after an agent edit.

- Hunk staging
- Command approval
- Local History restore

## Errand, the workspace agent — Problems don’t wait. Neither does Errand.

Errand works in the background of every workspace. When a language server stops or project setup breaks, Errand investigates and asks you only when the decision is yours. Your open tab and unsent text stay untouched.

- Always on
- Asks, never assumes
- Never takes your focus

## Everything else — one keystroke away

| Feature | What it does | Area |
|---|---|---|
| Goals with a verifier | An independent verifier decides when a goal is done. | Agents |
| Plan mode | Agree on the plan before any file changes. | Agents |
| Session fork | Branch a conversation to try another approach. | Agents |
| Skills & MCP | Add tools with an exact preview of source, revision and digest. | Agents |
| Any model, per role | Any open-source or closed model, hosted or local. Pick one for each agent role. | Models |
| Reviewed rename | Language-server renames you preview before they apply. | Editor |
| Multiple carets | Edit many places at once, with JetBrains-style motions. | Editor |
| Find in files | Search and replace across the whole project. | Editor |
| Minimap & folding | Indentation guides, folded rows and a minimap. | Editor |
| Split panes | Agents, editors and terminals side by side. | Workspace |
| Git staging & merge | Stage hunks, switch branches, resolve conflicts. | Git |
| Local History | Every save and agent edit, restorable with a preview. | Safety |
| Command approval | Risky commands wait for you. YOLO mode keeps hard blocks. | Safety |
| Performance dashboard | Frame times, memory and live system state, inside Crude. | Insight |
| Attach over SSH | Run the core on a server. Attach from anywhere. | Core |
| GUI window | Optional window with its own terminal and font. One command updates both. | Platform |
| Themes | Dark, light, midnight, warm and high contrast. | Appearance |

## Questions

**Is Crude free and open source?**
Yes. Crude is free and open source under the Apache 2.0 license. You bring your own model accounts.

**Which systems does Crude support?**
Linux x86-64 with glibc 2.35 or later, and Windows x64 with PowerShell 5.1 or later. There is no macOS release yet. On macOS, build Crude from source.

**Which AI models can Crude use?**
Any model you like: open-source or closed, from a hosted provider or running on your own machine. You choose a model for each agent role.

**Do agents run commands without asking?**
No. Risky commands wait for your approval. If you turn on YOLO mode, hard blocks and restore safeguards still apply, and Local History keeps a snapshot before agent edits.

**What happens when I close the window?**
Nothing stops. A per-user core keeps sessions, agents and terminals running. Open Crude again to attach, locally or over SSH.

**Is Crude a sandbox?**
No. Crude is beta software and agent commands run with your user permissions. Commit your work, keep backups and review agent actions. A trampoline sandbox, where risky work runs in a disposable microVM and the host core audits the traffic, is a v1 gate.

**In which ways can I use Crude?**
Open a project workspace with `crude`. Open one file with the full IDE with `crude path/to/file`. Keep several workspaces or sessions in one window. Run the core on a remote machine with `crude --ssh HOST --workspace PATH`. Or let another program drive a running Crude with `crude --mcp`.

**Does Crude support right-to-left languages?**
Yes. Crude arranges right-to-left languages itself with UAX #9 and letter joining, in every pane, even in terminals that show these languages reversed. Editing, search and copy stay in logical order.

**Can I keep using a subscription I already pay for?**
Not yet. Crude uses your model accounts today. v1 adds native Agent Client Protocol support, so Crude can start a vendor agent under your own login without copying or sharing your credentials.

## Links

- Source: https://github.com/opencrude/crude
- Documentation: https://github.com/opencrude/crude/blob/master/docs/README.md
- Releases: https://github.com/opencrude/crude/releases
- Report a bug: https://github.com/opencrude/crude/issues
- Code signing policy: https://github.com/opencrude/crude#code-signing-policy
- Privacy: https://github.com/opencrude/crude#privacy
