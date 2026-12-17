# Show every agent's work in the Background jobs deck

> Status: Current open user request. The cross-agent view is not implemented.

## Report and reproduction

Start a long command in one agent and an MCP activation in another. Switch
to a third agent with no jobs. The deck follows the agent's own projection.
There is no single place to find both jobs, see who owns them and inspect
their progress. Switching conversations to look for work does not scale to
thousands of jobs.

## Required outcome

Extend the existing **Background jobs** deck, not a second dashboard. Give
it two independently collapsible sections:

- **Current agent** — the selected agent's jobs.
- **Other agents** — all remaining jobs visible to this shell in the
  workspace, including other sessions, children, minimized agents and
  Errand. Show the owning agent's name on every row. Distinguish duplicate
  names without exposing private sessions.

Include every kind of work that enters the deck: asynchronous commands,
skills, MCP downloads, installation and startup, and future job types.
Keep the [activation lifetime](../reference/background-commands.md#activation-jobs):
a connected MCP server is not a still-running installation.
Keep the deck reachable even if only other agents have work.

Use the retained job inventory, not just mounted conversations. Offer one
search across both sections by agent, job name, command or handle. Keep
progress and counts accurate while collapsed. Preserve each section's
disclosure state, the query, focus and scroll anchor during updates.
Opening the deck must not switch agents or take focus from the composer.

## Acceptance tests

1. Switch agents while commands and MCP jobs run. Each visible job appears
   once, moves to the correct section and keeps its output and progress.
   Reconnect, close a tab and switch workspaces. No stale or private rows leak.
2. From either section, open output, follow a job to its originating call,
   and stop a selected running job. Route by the exact owner and job lifetime,
   never the selected agent or display name. Check duplicate handles, a job
   finishing during confirmation, and a mixed-owner batch. Retained finished
   jobs still show output but cannot be stopped.
3. Exercise search, both disclosures and row actions by keyboard, mouse and
   touch at desktop and phone sizes. New progress must not jump the list,
   reopen a collapsed section or steal focus.
4. With thousands of mixed jobs, measure update and paint separately. Use
   virtual rows and incremental updates. Idle frames must not enumerate
   every agent, fetch every log or rebuild the whole list.
