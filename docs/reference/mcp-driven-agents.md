# MCP-driven agents

> Status: Current reference — an app such as Gemini or ChatGPT on the web connects to Crude's MCP server and drives a Crude agent with Crude's own tools.

Crude has an MCP server. An app that speaks the
[Model Context Protocol](https://modelcontextprotocol.io) connects to it, for
example a web chat over Tailscale. The app's model becomes the brain of a
Crude agent: it calls the agent's own tools, and Crude runs each call as it
runs a tool call of any model.

There is no difference between a driven agent and a native agent, except one
mark:

- **Capability.** The app sees exactly the tools that the agent has at that
  moment, with the same names and schemas that a model API gets. Plan mode,
  tool limits of a profile and skills change the app's tools as they change a
  model's tools.
- **Control.** Every call runs in the agent's turn loop: the same approvals,
  Auto Review, Full Access, file ownership, steering, Stop and recovery. A
  call that needs approval waits for the person's answer, exactly as a
  model's call does. The person answers in Crude, or in the app when the app
  takes MCP forms (elicitation): the first answer wins.
- **Settings.** The server is an account (**MCP client**) in
  **Settings > Accounts**. A connected app is a model of that account. The
  person chooses it in any model picker, for a new session or for an open
  session, and switches back to any other model the same way.
- **Record.** The session shows in Crude's windows, keeps its history and its
  transcript, and continues when the app connects again.
- **Mark.** Tabs, the agent list, the agent header and the phone bar show the
  MCP mark (a plug, or `MCP ·` without Nerd Fonts) beside the agent, as they
  show the Incognito mark.

Crude starts no MCP server from the command line. There are no `--` flags for
it.

## Set it up

1. Open **Settings > Accounts > Add account** and choose **MCP client**.
2. Set the **Listen address**. `127.0.0.1:7341` is the default: only this
   computer can reach it. To reach Crude from another device, listen on a
   Tailscale or local network address, or put a tunnel in front of the local
   address (for example `tailscale serve`).
3. Set the **Public address** when the app opens Crude through a tunnel or a
   reverse proxy, for example `https://computer.tailnet.ts.net`.
4. Set the **Project folder** of new sessions. Empty means the home folder.
5. Copy the **MCP address** and add it in the app as an MCP server or
   connector. The address holds the account's access key:

   ```
   http://127.0.0.1:7341/mcp/<access-key>
   ```

   An app that sends a header can use `http://<host>:<port>/mcp` with
   `Authorization: Bearer <access-key>` instead.

Crude keeps the access key hidden after the account is saved, like any other
key. Turn on **New access key** to get a new key and a new address. Apps with
the old address must connect again.

The server listens while the Crude core runs, like remote access. Each
listen address serves every MCP client account that uses it; the access key
selects the account. A listener that cannot start shows as a notice that
opens the account settings.

## How a driven agent runs

Package `agent/mcphost` is the server. It runs in the core process and joins
the core as a client, as a shell does. The turn loop's model step for an MCP
client account goes to the host (`turnloop.Driver`) instead of a model API:

1. A session's main agent uses the account and a client's name as its model.
   The client's name is its MCP client name in lower case, for example
   `gemini`. All connections of one client drive the same session.
2. When the app connects, the host starts the agent's turn. A new client gets
   a new session in the account's project folder; a known client continues its
   last session. The turn's input is a line such as "Gemini connected over
   MCP."
3. Each model step sends the agent's current tools to the app and waits. The
   app's tool calls become the step's tool calls. Calls that arrive together
   run as one batch, like parallel tool calls of a model.
4. The next step returns each result to the app. Messages that the person
   types to the agent while it works, and Crude's own notices, go to the app
   with the next result.
5. A decision that the agent or one of its subagents waits for (an approval,
   a question, a model switch) shows in Crude as always. When the app's MCP
   session takes forms, the host also sends it as a form on the tool call
   that waits. An answer in the app goes to Crude as the person's answer;
   Decline denies or skips. An answer in Crude withdraws the form. The app's
   model never sees or answers a decision.
6. The turn ends when the app leaves: when its last MCP session closes, or
   after ten minutes without a request for an app that uses MCP without
   sessions. A call after that starts a new turn.

Rules that keep the agent the same:

- Only a session's main run gives steps to the app. Background jobs (titles,
  memory, summaries, Auto Review) treat the account as having no model API,
  as for an ACP agent program, and use their own models.
- A subagent cannot use an MCP client account: one app is one brain. The
  subagent stops with a notice to choose another model for its role.
- A summary of a driven session that the session's own model would write is
  written from the record instead: the person's requests and the latest tool
  calls.
- When the person moves the session to another model, the app gives no work
  to that model: its next call after the turn ends starts a new session for
  the app, and the old session keeps its model.
- The host keeps each client's session and the account's last tool list in
  `mcp-clients.json` in the core's data folder, so that a client sees its
  tools at once and continues its session after a restart.

## Security

- Every request needs the access key. The key has at least 16 characters;
  Crude makes 32-character random keys.
- A listener on `127.0.0.1` accepts requests whose `Host` header names
  another host, so that a tunnel works, and answers browser preflight
  requests from any origin, so that an app that runs in a browser works. The
  access key guards the server.
- A driven agent has the person's access level. Use Ask or Auto Review for an
  app that you reach from other devices, and answer approvals in Crude or in
  the app's forms.
