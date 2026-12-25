# Session fixtures

Each folder is a home folder, or the part of one, as the agent left it after
a real session. The fixture test copies it to a temporary folder, reads it
through the catalog and the AgentsView readers, and checks the result and the
checksums of every file.

## How they were made

Each agent ran once on Linux, in an empty project folder, against a local
test model server. The server speaks the OpenAI, Anthropic and Gemini APIs.
It answers the first request with a call of the agent's shell tool that
prints 65,530 `x` and `THEEND` (65,536 bytes), and answers after the tool
result with text. One prompt also attaches an image. So each fixture holds a
user message, a tool call, a complete tool output larger than the agents' own
display limits, an image and a model answer.

| Folder | Agent and version | Notes |
|---|---|---|
| `claude-code` | Claude Code 2.1.358 | Full output in the project's `tool-results` folder. |
| `codex` | Codex 0.180.0 | Full output in the rollout's command events. |
| `gemini-cli` | Gemini CLI 0.74.1 | Its saved output file was deleted by the agent; the complete text comes from what Gemini CLI showed the person (`resultDisplay`). |
| `opencode` | OpenCode 1.19.6 | The database is a `VACUUM INTO` copy, without a write-ahead log. |
| `pi` | Pi 0.73.1 | Full output in `tmp`, Pi's log of the command. |
| `kimi` | Kimi Code 2.9.1 | Full output in the task's `output.log`. |
| `droid` | Droid 1.41.0 | Droid keeps 32 KiB of the output; the record reports that. |
| `cursor` | none | Built in Cursor's `state.vscdb` layout, because Cursor needs a Cursor sign-in. |

## What was removed

The agents' own system instructions, tool descriptions and notices were
replaced with `[Removed from this fixture: the agent's own instructions.]`,
because they are the vendors' text and not part of a person's session. The
fixtures hold no keys: the test server took any key.

The repository's ignore rules match `.claude/`, `.gemini/` and `tmp/`, so
files here are added with `git add -f`. Once added, Git tracks them.
