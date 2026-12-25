# MCP-driven agents

> Status: Current reference — an app such as Gemini or ChatGPT on the web connects to Crude's MCP server and drives a Crude agent with Crude's own tools.

Crude has an MCP server. An app that speaks the
[Model Context Protocol](https://modelcontextprotocol.io) connects to it, for
example a web chat through a tunnel. The app's model becomes the brain of a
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
- **Auto Review.** The person writes to the app, so Crude does not know what they
  asked for. The reviewer hears that an app gives the work (`driven_by_app`), and
  does not see Crude's own start message as a request. Ordinary project work runs;
  an action with high risk still asks the person.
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
   connector. The address holds the account's access key, so the app needs no
   sign-in:

   ```
   http://127.0.0.1:7341/mcp/<access-key>
   ```

   An app that signs in uses the address without the key,
   `https://<host>/mcp`. It then opens Crude's sign-in page, and the person
   enters the MCP address or the access key there one time. An app that sends
   a header of its own can use `Authorization: Bearer <access-key>` on the
   same address.

An app on the web reaches Crude only through an HTTPS address with a public
certificate: `tailscale funnel`, a Cloudflare tunnel or a reverse proxy in
front of the listen address.

Crude keeps the access key hidden after the account is saved, like any other
key. Turn on **New access key** to get a new key and a new address. Apps with
the old address must connect again.

The server listens while the Crude core runs. The core does not stop when the
last window closes as long as this server listens, so that an app can connect
at any time. An explicit stop, and the restart for a new version, still stop
it: the core first asks the host to release it (`core.OutsideServer`), so an app
that is connected and runs nothing does not hold it back. That app continues in
the same session with its next call. Each listen address serves every MCP client account that uses it; the
access key selects the account. A listener that cannot start shows as a notice
that opens the account settings.

## How a driven agent runs

Package `agent/mcphost` is the server. It runs in the core process and joins
the core as a client, as a shell does. For an MCP client account the turn loop
gives the whole turn to the host (`turnloop.ExternalRunner`), as it gives the
turn of an [ACP agent program](acp.md) to `agent/harness`:

1. A session's main agent uses the account and a client's name as its model.
   The client's name is its MCP client name in lower case, for example
   `gemini`. All connections of one client drive the same session.
2. When the app connects, the host starts the agent's turn. A new client gets
   a new session in the account's project folder; a known client continues its
   last session. The turn's input is a line such as "Gemini connected over
   MCP."
3. The app gets the agent's current tools, and is told when they change. Each
   tool call runs at once in the turn (`ExternalTurn.CallTool`), with the
   approvals, the order rules and the transcript rows of a model's call. Calls
   run beside each other: a long command does not hold back a file read.
4. A result carries what else the app must know: messages that the person
   types to the agent while it works, Crude's own notices, and the results of
   calls that the app stopped waiting for.
5. A decision that the agent or one of its subagents waits for (an approval,
   a question, a model switch) shows in Crude as always. When the app's MCP
   session takes forms, the host also sends it as a form on the tool call
   that waits. An answer in the app goes to Crude as the person's answer;
   Decline denies or skips. An answer in Crude withdraws the form. The app's
   model never sees or answers a decision.
6. The turn ends when the app leaves: when its last MCP session closes, or
   after ten minutes without a request for an app that uses MCP without
   sessions. A call after that starts a new turn.

### Calls that take long

Most apps close a request that says nothing for a minute or two, and so do
many tunnels. A call therefore belongs to the turn and not to the request:

- A call that names a progress token gets progress messages while it runs.
- A call without one gets an answer after 50 seconds: the tool still runs, and
  the same call again waits for its result.
- A call that the app sends again with the same tool and arguments joins the
  first one. It never runs twice while the app misses its result. This counts
  too when the first request still looks open, because a tunnel does not always
  tell that the app closed it. Equal calls that arrive within two seconds are
  separate calls of one batch.
- A request that the app closes does not stop the tool. The result goes to the
  app with its next answer. A tool that only waits, such as `wait`, ends.
- When two requests in a row end after the same time, that time is the app's
  own limit. Crude answers before it from then on, and keeps the limit in
  `mcp-clients.json`.

### What the app's model knows

The app keeps its own instructions, so the server adds only what the app
cannot know (`prompt.MCPClient`): how to work with the agent's tools, the
project folder, the environment of the agent's system prompt, and the names of
the project's rule files, which the model reads with `read_file`.

Each tool carries MCP annotations from the tool's own effect
(`mcptools.Tool`): a title, whether it only reads, whether it can destroy
something, and whether it belongs to a connected tool server. An app asks the
person less for a tool that only reads. A tool with an unknown effect counts
as one that can destroy something.

### Rules that keep the agent the same

- Only a session's main run gives work to the app. Background jobs (titles,
  memory, summaries, Auto Review) treat the account as having no model API,
  as for an ACP agent program, and use their own models.
- A subagent cannot use an MCP client account: one app is one brain. The
  subagent stops with a notice to choose another model for its role.
- A summary of a driven session that the session's own model would write is
  written from the record instead: the person's requests and the latest tool
  calls.
- When the person moves the session to another model, the app's turn ends
  after the calls that run. The app gives no work to that model: its next call
  starts a new session for the app, and the old session keeps its model.
- The host keeps each client's session, the account's last tool list and the
  environment text in `mcp-clients.json` in the core's data folder, so that a
  client sees its tools at once and continues its session after a restart.

## Sign-in of apps

An app that gets no key in its address signs in with OAuth 2.1 as the MCP
authorization rules say (`agent/mcphost/oauth.go`):

- A request to `/mcp` without a token gets `401` and the address of
  `/.well-known/oauth-protected-resource/mcp`. That names the sign-in server,
  whose facts are at `/.well-known/oauth-authorization-server`.
- The app registers itself at `/oauth/register`, opens `/oauth/authorize` in
  the person's browser, and gets its tokens at `/oauth/token`. PKCE with S256
  is required. `/oauth/revoke` ends a sign-in.
- The sign-in page names the app and the host that the browser goes back to.
  The person proves that the server is theirs with the MCP address or the
  access key.
- The page sends the browser back with a page and not with a redirect answer.
  Chrome and Edge can stop a form whose answer goes through a second site.
- Crude stores no client and no token. Client IDs and tokens carry their facts
  and a signature. The account's access key signs the tokens, so a **New
  access key** ends every sign-in of the account at once.
- An access token works for one hour. The refresh token stays the same until
  the sign-in ends, because Gemini keeps the first one.
- The addresses in these answers come from the request's `X-Forwarded-Host`,
  `X-Forwarded-Proto` and `Host`. When a proxy sends none of them, the
  account's **Public address** counts.

A wrong key in the address gets `401` without a sign-in offer: signing in
cannot help that address. A person who opens the address in a browser sees a
page that says what it is for.

## Connect Gemini on the web

1. Put an HTTPS tunnel in front of the listen address.
2. On a computer, open Gemini > **Settings > Connected Apps > Custom apps >
   Add a custom app** and enter `https://<host>/mcp`. Gemini calls this place
   **Connectors** for some accounts.
3. Sign in on Crude's page with the MCP address or the access key.
4. Name the app, and use `@name` in a chat.

Gemini asks for each tool at first. The person can set **Always allow** for a
tool on the app's page; Crude's own approvals stay as they are. Custom apps
need a personal Google account with **Keep Activity** on. Google's
[developer mode](https://gemini.google.com/devmode) shows every request
between Gemini and Crude.

## Security

- Every tool request needs the access key or a token that the person allowed
  with it. The key has at least 16 characters;
  Crude makes 32-character random keys.
- A listener on `127.0.0.1` accepts requests whose `Host` header names
  another host, so that a tunnel works, and answers browser preflight
  requests from any origin, so that an app that runs in a browser works. The
  access key guards the server.
- A driven agent has the person's access level. Use Ask or Auto Review for an
  app that you reach from other devices, and answer approvals in Crude or in
  the app's forms.
