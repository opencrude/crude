# Network transport

> Status: Current reference — outbound HTTP policy and authenticated remote-core access.

## Product surface and authority

Application Settings has one **Network** group, ordered last in the rail after
the AI, Security, and IDE groups:

| Page | Controls |
|---|---|
| Connection | TCP connect timeout, TLS handshake timeout, TCP keep-alive idle/interval/probes, idle-pool lifetime, idle connections per host, HTTP/2 compatibility and health checks |
| Proxy | My proxy / No proxy / From the system; type, address, user name, password, name lookup, direct servers, programs, ChatGPT voice, **Test** |
| Certificates | Minimum TLS version, additive custom CA file, exact leaf-certificate exception, exact-host mTLS identity |
| Remote access | Host-local opt-in, web listen address, public address, optional certificate, retained-session grace, core fingerprint, pairing window and device revocation |

**Configure Proxy** in the Command Palette opens the Proxy page of this
workspace. A workspace can have its own [proxy](#one-route-for-each-workspace). It shows the other values
read-only: it cannot add trust exceptions or client identities. The application
settings persist under `network` in `config.json`, whose permissions are
owner-only. A workspace keeps its proxy in its own database. The password is
masked, refuses Copy and Cut, and never leaves the core: a shell gets a marker.
The core puts the stored password back only for the same server and port, and
never from an HTTPS proxy to another type. It is not encrypted on disk. Certificate/private-key bytes are never persisted in settings;
only their paths and exact destination hostname are stored.

`internal/network/` owns outbound HTTP transport and scalar settings. Remote-core carriers
have the separate mandatory pinned end-to-end device link below; HTTP
proxy or certificate settings cannot weaken core authentication. `app/` owns
persistence and publishes its validated immutable default snapshot. Account connections retain their own
request/progress/attempt budgets; they do not implement another proxy/TLS stack.
A client captures time limits and TLS policy when it is made. It reads the proxy
again for each request, so a change reaches a running agent and a connected MCP
server with their next request. A request that has started does not change.

Preferences Save runs certificate validation and persistence off the UI thread.
Its exact retained form is busy until the owning workspace/overlay result arrives.
Failure keeps the same draft open. A late result cannot close a replacement
Settings window or redirect a workspace save into another project's database.

Invalid saved policy does not stop the IDE shell. Startup shows a recovery dialog
and blocks new outbound clients locally until a valid explicit repair. Malformed
application configuration also blocks outbound activity rather than silently
using defaults. No direct fallback, reset, or trust widening occurs.

## One route for each workspace

`network.Route` is the only owner of a proxy choice. Each workspace has one
(`Workspace.Route`). Its services ask the route for a client. They never see or
select a proxy.

- There is no function that makes a client without a route. Work that belongs to
  no workspace (updates, the model catalog) uses `network.Application`.
- `AccountManager.Via(route)` gives every provider client of a workspace its
  route, including sign-in refresh, search and voice.
- Services that all workspaces share (the tool store, agent programs, Git
  commands) read the route from the context: `Route.Context`, `RouteOf`. The
  core puts it in the context of every workspace operation.
- `TestProductionHTTPConsumersCannotBypassNetworkPolicy` refuses other HTTP
  clients in the whole repository. A shell's link to its own core is the one
  exception.

A workspace uses the application's proxy until it selects its own. Its choice is
complete: no field comes from the application. **Same as application** keeps the
address for the next time. If the saved choice cannot be read, the route blocks
the network. It never uses the application's proxy or a direct connection
instead.

**Programs** get the same choice as `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY` and
`NO_PROXY` (`Proxy.Environ`): terminals, agent commands, Git, kernels, language
servers and stdio MCP servers. **Also for programs** turns this off. Agent
programs such as Codex use an account, so they always get it, and workspaces with
different proxies never share one running program. A program keeps the values that
it started with. With **From the system**, programs keep the system's values, except
that a `socks5` or `socks4` address becomes `socks5h` or `socks4a`.

Crude cannot route a browser, Git over SSH, or a program that ignores these
variables. ChatGPT sign-in opens the browser, but the core exchanges the code over
the workspace's route.

**Test** (`Route.Check`) reaches the server of the main agent without account
data. It also works for a choice that is not saved yet. When a SOCKS proxy fails,
it asks the proxy for one public server (`1.1.1.1`) by address and by name. Only a
proxy that reaches the address and not the name is reported as `ErrProxyNames`.

### Addresses that must not leak

A service can block an account when its requests and its DNS lookups come from
different places.

- With a proxy, the proxy looks up names. Crude sends the name also for the
  `socks5` and `socks4` schemes, which by convention look it up on this computer.
  Only the name of the proxy server itself is looked up here.
- A SOCKS proxy that cannot look up names gives a clear error
  (`ErrProxyNames`). **Name lookup: On this computer** accepts the risk. The
  warning stays on the page. Crude never selects it.
- ChatGPT voice uses the workspace proxy for the offer, sideband and media.
  The offer contains no local candidates. `Transport.MediaProxy` checks the
  endpoint, not each address from the answer. It opens the available paths
  together: SOCKS5 UDP ASSOCIATE and a TCP tunnel to a passive port 443
  candidate. The proxy address and authentication stay the same. A mixed
  HTTP/SOCKS port can provide both. An HTTPS proxy uses TLS and CONNECT only.
  Both handshakes get the normal connection timeout. Once one succeeds,
  the other has at most two more seconds. Only an explicit refusal of every
  attempted path ends retries. A failure never selects a direct connection.
- **ChatGPT voice without the proxy** (`Proxy.DirectCalls`) is only for a proxy
  that cannot carry the call. It sends the sound directly and exposes the
  person's address. The warning stays on the page. Signaling still uses the
  proxy. Check the route on each media write and every 100 ms in silence.
  A change closes the old path and the conversation opens a new one on the
  current route. See [voice](voice.md#chatgpt-sign-in).

## Notebook servers

The workspace core uses the workspace's route for both Jupyter
REST calls and the WebSocket upgrade. Use HTTPS except for a loopback host.
The masked URL accepts a Jupyter `token` query parameter or HTTP Basic user
information, not both. The core removes credentials from the destination and
uses the Authorization header. Redirects are refused. The picker shows the
host, not the URL. No server error body is included in a status or log.
Only explicit discovery or refresh contacts a server. Starting a cell on a
selected server creates a kernel; restart and shutdown target only that ID.

## Connection policy

### Shell-to-core link health

The persistent **Crude** wordmark is the shell's quiet connection-health control.
The former always-visible Local/connected/carrier/RTT string is removed. Healthy
connections keep the ordinary static accent wordmark; connecting a destination
workspace or reconnecting uses the shared `ui.TextTide` ink sweep. Reconnecting
and measured round trips of at least 250 ms add a static warning mark; unavailable
connections show a static error mark. Only connection work requests fast ticks;
healthy and settled attention states keep the existing idle cadence.

A remote attachment adds a remote icon to the wordmark, a quiet tint between the theme background and foreground,
and a signal icon on the right. The signal reflects the existing round trip:
three bars below 80 ms, two below 250 ms, and one at 250 ms or above. An
outline means no current sample, including during reconnect. Switching back to
a local core removes the tint and both icons. Both controls open the same
connection details.

Hover/click opens the shared native **Connection to core** popover, also reachable
through the palette's **Connection Details**. It shows current connection name,
a color-coded **State** value, carrier, observed round trip, transport notices
and **Connections** / **Report a bug** actions. The popover closes when the
pointer leaves it or on Esc. The state appears once in the
read-only details, not as a second heading. The round-trip row uses the same thresholds as the signal
icon: **Normal**, **Elevated**, and **Degraded**. Without a sample it shows
**No sample**, not zero latency. Sub-millisecond samples read `<1 ms`.
A retained sample after loss is labelled **last sample**. This is link
responsiveness, not provider health, throughput, packet-loss detection or proof
that every replica update is applied. Carrier heartbeat/resume remains the only
transport-health owner; the UI adds no probe or retry loop. The Workspace adapter
continues to report reconnecting while its fresh-attachment owner retries after
SDK resume expires, and closed attachments cannot report live telemetry.
The web byte-stream mux samples its latest heartbeat probe only after
the peer responds. Setup time and superseded echoes do not become measured RTT.
A fresh sample replaces the previous observation after a stall.

Hover is passive, keeps the draft and active pane, and stays open while the pointer
enters the adjacent popover. Read-only text remains complete and scrollable on
narrow grids. Leave, Escape, outside click, modal takeover and attachment changes
dismiss it; explicit click/palette activation permits keyboard reading and Tab to
the native actions. Below the usable popover size, the compact wordmark and
existing Remotes rail/palette navigation remain available.

### Outbound HTTP defaults

| Setting | Default |
|---|---|
| TCP connect timeout | 30 seconds |
| TLS handshake timeout | 10 seconds |
| TCP keep-alive after | 30 seconds |
| TCP keep-alive interval | 10 seconds |
| TCP keep-alive probes | 3 |
| Idle connection lifetime | 90 seconds |
| Idle connections per host | 10 |
| HTTP/2 | Enabled |
| HTTP/2 health check after | 15 seconds |
| HTTP/2 health check timeout | 15 seconds |
| Minimum TLS | TLS 1.2 |

For outbound HTTP, TLS 1.3 is an explicit stricter minimum. Remote core
links do not depend on TLS: the end-to-end link seals every byte whatever
carries it. Disabling HTTP/2 is a compatibility
control, not the default. Connection establishment is distinct from model
response waiting; the provider progress watchdog remains the sole owner of
header/stream silence. An explicit provider/account Connect timeout overrides
both its TCP and TLS establishment budgets. An unset provider Connect timeout
inherits the separate Network budgets.

For streaming chat, each NDJSON record has the same 64 MiB limit as a
buffered JSON response. A partial record is checked as it arrives, before
joining its fragments. Neither record framing nor SSE event limits impose a
byte limit on the whole conversation.

An operation that creates a private provider client closes its idle connections
when it finishes, after consuming the response and any retries. It does not
flush a shared HTTP client. The configured idle lifetime continues to apply to
pools whose owner can issue further requests.

An account-bound client keeps the original binding. It must still be current
when the client joins the request queue and when it sends a request, even
when the endpoint uses no authentication. Replacing the account cannot
redirect a queued request to the new account. Crude checks the connection
settings before binding credentials, including headers and extra request
fields. A revoked client stops without transport retries. This does not
mark the provider as permanently unavailable. Search results from the old
connection do not change the new account's web search status.

Dead pooled connections are detected for every protocol: HTTP/2 connections
are pinged after the configured read silence and closed when the ping goes
unanswered; TCP keep-alive probes (idle, interval, count) close dead HTTP/1.1
and HTTP/2 connections alike. A connection that dies during a retry cooldown is
therefore redialed rather than reused by the next attempt. These are
idle-connection probes, not request deadlines.

A provider progress stall retires only the actual failed transport connection,
including a pooled HTTP/2 connection that remains locally established while
traffic is blackholed. The next automatic attempt may redial using the same
captured routing/TLS policy; it does not rebuild the transport or fall back direct.
Retirement can interrupt other streams multiplexed on that failed connection.
Their accepted-output recovery safeguards remain in force. Ordinary cancellation
and overall deadlines do not retire a connection as a progress failure.

All automatic cooldowns, including rate-limit hints, use the independent
[five-minute retry contract](run-recovery.md#shared-cooldown-contract). A connect,
request, progress, or maintenance-job timeout is not a retry cooldown.

## Proxy protocols

Environment mode snapshots `HTTP_PROXY`, `HTTPS_PROXY`, and `NO_PROXY`, preferring
uppercase over lowercase. It preserves CGI protection for `HTTP_PROXY`; it does
not implicitly interpret `ALL_PROXY`. Direct mode ignores proxy routing. Custom
mode uses one configured URL, subject to the explicit bypass list. A new proxy
starts with this computer (`localhost`, `127.0.0.1`, `::1`) in that list.

| Scheme | Destination DNS | Authentication |
|---|---|---|
| `http` | Proxy resolves the destination | URL-userinfo Basic |
| `https` | Proxy resolves the destination; proxy hop is TLS | URL-userinfo Basic |
| `socks4` | As `socks4a`; local IPv4 lookup only when accepted | SOCKS user ID; passwords are rejected |
| `socks4a` | Proxy/remote lookup | SOCKS user ID; passwords are rejected |
| `socks5` | As `socks5h`; local lookup only when accepted | RFC 1929 username/password when configured |
| `socks5h` | Proxy/remote lookup | RFC 1929 username/password when configured |

Bypasses accept comma-separated exact hosts, domain suffixes, IP addresses and
CIDRs, with supported optional ports. HTTPS destinations use an owned,
cancelable CONNECT tunnel with separate proxy TLS and origin TLS configuration.
Proxy failure never falls back to a direct connection. Proxy errors redact
credentials, and cancellation closes a stalled handshake.

The current HTTPS tunnel uses HTTP/1.1 CONNECT. An exclusively HTTP/2-CONNECT
proxy is unsupported. This is not a subprocess sandbox: a program can ignore the
proxy variables that it gets.

## Trust and mutual TLS

System chain and hostname verification is on by default. An **Extra CA file**
adds PEM issuers to system trust; ordinary chain, hostname, time and minimum-TLS
checks remain in force.

**Trust one certificate** requires both an exact hostname and the
SHA-256 of the peer's leaf DER certificate. Matching that exact certificate
deliberately replaces chain, hostname and validity-period verification for that
configured hostname only. This permits a reviewed self-signed, expired or
otherwise invalid certificate without a global “trust everything” option.
The pin is a requirement, not a fallback: certificate rotation or a mismatch
fails closed until the user reviews and updates it. Verify the fingerprint
through a trusted channel, not solely from the connection being repaired.

An **mTLS identity** requires certificate file, key file and exact destination
hostname together. It is offered only to that origin, never to unrelated
redirects or HTTPS proxies. Hosts are canonicalized for case, trailing dot and
IDNA; matching is exact, not wildcard, and currently applies across ports.
The current settings surface supports one client identity and one leaf exception.

PEM reads are bounded at 16 MiB per file. Missing, malformed, mismatched or
oversized material fails Save/connection construction. No fallback transport
silently ignores a bad CA, key, pin or proxy.

## Coverage

The shared policy is used by provider chat/model discovery, provider OAuth,
public model catalogs, web tools, capability sources/downloads, MCP HTTP
connections and MCP OAuth. Local callback listeners are not outbound clients.
Model-catalog refresh captures new policy per request; successful refresh cadence
is independent of its capped failure-retry schedule.

For [Typst imports](rich-content.md#typst-imports) the attached core checks
workspace trust before fetching an archive. Only the package name and exact
version go into an HTTPS GET to `packages.typst.org/preview/`. No document
bytes or local paths go to the registry. The request uses the workspace's
proxy and the application's TLS policy, a 15-second deadline, no redirects and an 8 MiB limit.

`internal/network/` tests real HTTP/HTTPS forwarding and CONNECT, all SOCKS handshakes and
DNS variants, cancellation, redaction, custom trust, mTLS redirect/proxy isolation,
leaf-pin isolation, TLS minimums and HTTP/2. Provider integration tests exercise
proxy changes for existing clients, custom CA use and fail-closed
missing material. App/settings tests cover persistence, scope and busy/failure
ownership. Cross-compilation is not a claim of native-platform acceptance.

## Transport invariants, timeouts and stalled connections

- `internal/network/` owns the shared outbound HTTP transport for providers, OAuth,
  catalogs, web tools, capability and Typst downloads and MCP HTTP/OAuth. Connection and
  Certificates are application-only pages; a workspace can have its own proxy.
  Remote access separately administers host admission. Workspaces
  cannot grant trust or client credentials. Secure system trust, exact-host leaf
  exceptions and exact-host mTLS stay isolated from proxies/unrelated origins.
  Proxy failure never falls back direct, and invalid material fails closed.
  Certificate reads and preference persistence run off Update with retained
  form/workspace ownership; an unchanged request keeps its captured policy.
  See `docs/reference/run-recovery.md` and `docs/reference/network.md` for the
  authoritative contracts, coverage and explicit limits.
- **Account timeouts are one shared transport policy.** Accounts
  expose the longest request, the connection limit, the silence limits, and
  attempt/backoff budgets in **Advanced → Timeouts and retries**. There is no template
  inheritance or Override dialer switch. Progress defaults
  are 60/45/300 seconds and require minimum <= initial <= maximum. Streaming and
  non-streaming requests honor the overall deadline across retries, even when
  the caller already has a longer deadline; close/completion/error releases the
  stream timer. Unlimited overall duration does not disable progress detection.
  An explicit provider/account connect setting also owns its TLS handshake
  budget; unset values inherit the separate Network TCP/TLS defaults. Neither
  is a competing response-header timeout.
- **Chat ranking yields to serving requests.** Only one chat ranking may
  occupy a connection's request slots. If all slots are busy, a foreground
  request cancels that ranking and waits for normal release. Cancellation
  does not change the learned ceiling or trigger a replay.
- **Progress-stall recovery retires the exact failed connection.** HTTP/2 stream
  cancellation alone can leave a blackholed pooled connection eligible after
  cooldown. Provider watchdogs capture `httptrace.GotConn` and close only that
  connection when a typed upload/header/download stall wins; ordinary stop and
  overall deadline do not flush the pool or change routing/TLS. Sibling streams
  on the failed connection may be interrupted and retain normal accepted-output
  continuation safeguards. Real same-client and root/child upload tests must prove
  automatic redial plus complete payload delivery, not just a finished countdown.

## Remote core access

Remote-core access is distinct from provider/web HTTP policy. `app/` owns both
application configuration and listener lifecycle; `core/` owns authenticated
admission, retained sessions and device checks. The application prepares and
validates new listener sockets before committing configuration under the existing
settings lock, publishes admission/listener ownership only after durable Save, and
aborts only newly reserved sockets on failure. Only a change of remote access
prepares listeners, so a busy port never refuses a proxy or timeout. When
`config.json` changes outside Crude and its port is busy, all other settings
load and Crude reports the port. A save does not publish a setting that
failed to bind, nor retire established carriers just because the listen address
changed. A new address on the port that the endpoint already has replaces its
socket: the old one closes first, established links stay, and a failed bind or
save binds the old address again. Unexpected listener failure is surfaced, not
silently treated as saved and healthy.

Another program can hold port 7340, for example a second copy of Crude. A
change that a person makes in Remote access then takes the first free port of
the next 20 on the same interfaces. The core stores that port in the same
write, so the address stays the same after a restart. Any other port, and a
port behind a **Public address**, never moves: the save fails and names the
port. A start of the core and a change of `config.json` never choose a port.

**Network → Remote access** is application-owned and administrable only from the
selected core's authenticated host-local session. It exposes the opt-in, the web
listen address (default `127.0.0.1:7340`), an optional public address and
certificate/key files, session grace (default 900 seconds), the core fingerprint,
the pairing window with its link and QR code, pending requests with their emoji,
paired devices and confirmed Revoke. Workspace scope and web attachments are
read-only. The page watches the core's remote-access revision; pairing decisions
and revocation are explicit operations. The public address takes precedence.
Otherwise **Automatic** binds one local interface. The core ranks running
adapters by hardware and link properties, subnet, address family and route.
It prefers a physical LAN to a tunnel even if the VPN owns the default route.
Windows uses IP Helper, Linux uses sysfs when available, and other systems use
portable interface flags, addresses and name hints. Route lookups send no
packets. No privilege, network scan or external service is required. An adapter
that emulates ordinary Ethernet can be indistinguishable from a LAN; select the
wanted interface explicitly in that case.

`remote_listen_address` stores one ordered selection as a single preference.
`@lan:port` is automatic. `@if/<query-escaped name>:port` follows the named
interface. Multiple selections use comma-separated addresses on the same
port. The ranked inventory keeps one address per adapter per family. An
unqualified choice uses one address. `@4/`, `@6/` or `@both/` before `lan` or
`if/…` selects IPv4, IPv6 or both. Both follows both available addresses on
the same adapter, not another network. Missing families never widen a bind.
A literal host and port stay fixed. `0.0.0.0` opens all IPv4 interfaces,
`[::]` all IPv6 interfaces, and an empty host opens both on separate sockets.
`@local` opens both loopbacks. A wildcard advertises the highest-ranked compatible
address or, if none exists, the host name. Advertising never expands the bind.
The first selected interface that is online supplies the pairing link.
The other live addresses appear on Access. Automatic HTTPS includes
all selected IP addresses in the certificate. Changing the selection reserves
all new sockets before saving and reuses unchanged ones. A failed change
releases the new sockets and restores any displaced wildcard or specific binds.
Every 15 seconds while using dynamic addresses the host checks for adapter
changes. If the selection is unavailable, Crude withdraws the link rather than
opening another interface. It checks again when the network changes.

Automatic keeps plain HTTP for loopback and an explicitly configured reverse
proxy. A direct network bind uses HTTPS with a self-signed RSA-2048/SHA-256
server leaf, an address SAN and a TLS 1.2 minimum. Go generates the key and
certificate without an OS utility or trust-store installation. The core stores
them together in its private `local-https.json` and renews before expiry or
when the advertised host changes. A generation failure refuses the preparation;
it never enables cleartext. The Settings view publishes the browser's SHA-256
leaf digest alongside the separate link identity. Native clients first use
system TLS trust. A failed TLS handshake can supply a self-signed leaf only
when both host signatures bind its key to the independently pinned Crude
identity. Only this leaf is trusted for the second handshake, with normal
hostname and validity checks. No global root or exception is added.

**HTTPS** can replace automatic generation with two PEM files or the exact
SHA-256 of a system identity. A host-local read lists public metadata only.
`go-certstore` opens the Windows user and machine Personal stores, macOS
Keychain, or the Linux user NSS database and default p11-kit token when
available. The core needs normal signing rights. It does not collect PINs,
export keys, elevate itself or change store permissions. Unlock the store or
ask the administrator for signing access if necessary. A saved identity is
resolved again when preparing a listener. An unavailable or incompatible
choice is not replaced by a same-name certificate. Abort, replacement and
shutdown release native signers and store handles.

The listener serves the browser
client, `/link` for native clients and `/terminal` for browser shells; see
[browser shell](browser-shell.md) for paths, proxy setup, the page and the hosted
shell. TLS on the way is never what authenticates a device or the core:
`core/remotelink` runs a hybrid post-quantum handshake (X25519 with ML-KEM-768,
Ed25519 with ML-DSA-65) inside the WebSocket and seals every record with
ratcheting ChaCha20-Poly1305 keys, so a proxy that ends TLS sees only ciphertext.
Native clients refuse plain `http://` to a host that is not loopback.

A device joins only while the owner holds a five-minute pairing window open.
The owner compares all four pairing emoji on the two screens before accepting.
The code is fixed by a commitment before either side sees the other's values.
The core accepts one device per window. It stores the device's public identity,
never a reusable secret. A paired device pins the core identity; a changed identity stops the
client with a warning. Revocation commits durably and immediately closes that
device's links, sessions and hosted shell; a resume rechecks the device under the
same admission boundary. Turning remote access off closes the window and ends
every paired-device session.

Requested listen addresses remain user configuration, not a claim that a socket
is bound. The application prepares and validates the new socket and certificate
before committing configuration, publishes the policy only after durable Save,
and aborts only the newly reserved socket on failure. Established device links on
an old socket stay open when the address changes; a certificate or public address
change applies to the next connection. A listener failure is surfaced in Remote
access, not treated as saved and healthy. Shutdown cancels and joins every
socket, hosted shell and serve loop.

A new SDK connection follows its caller's establishment deadline, including the
device-link handshake before Hello/Welcome. Startup negotiates the
proposed root’s profile identity once. Selecting that root transfers the live
session to the workspace. Selecting another root negotiates its own identity. A
resumed connection gets the same establishment budget (at least the default),
capped by the remaining negotiated grace. A slow handshake must not be cut
short on every retry. With no caller deadline it keeps the default ten-second
bound. After a workspace is attached, the shell requests its independent initial
snapshots in parallel and publishes them together. They share the attachment
deadline and cannot publish after a failed attachment. Once a workspace is ready,
an unconfirmed close of the detached startup-navigation session is a notice, not
an attachment failure. The SDK gives live close one second plus two measured
round trips, up to five seconds. It does not claim cleanup without the core's
receipt. The [remote network lab](../guides/remote-network-lab.md) exercises these
boundaries.

`Welcome.LocalHost` records immutable authenticated admission provenance. It is not
inferred from a Local label, loopback address or the latest carrier: replacing a
web carrier with a local one cannot grant host administration. `Hello.Device`
only narrows an OS-authenticated local bridge to a paired device (the browser
shell that the core hosts for it). A network peer cannot use it to authenticate
or gain local rights.

### Client connection manager

The **Remotes** activity rail is the shell-host connection manager, independent of
the selected core's settings. HTTPS pairing is the only way to reach another
computer; there is no SSH carrier, install helper or command-line remote flag.
The view is an accordion of three sections, like Agents:

- **Connections** lists Local and the paired computers. A slim edge marks the current
  computer. The right side shows a round trip such as `238 ms`, **Online**,
  **Offline**, **Reconnecting…** or **Needs pairing**. The second line shows
  the address without `https://`, and the tooltip adds the last error.
  **Test connection** reports `<name> answered in 238 ms.` A row unfolds to its
  recent folders, **Open folder…**,
  **Test connection**, **Disconnect** (current remote) and **Remove…**
  (confirmed; not the current remote). An unpaired entry offers **Pair again…**.
  Both resource lines target the exact connection's context menu.
- **Add a connection** is an inline form. Paste the pairing link that the other
  computer shows (`https://host:port/#pair=…`) and select **Pair**. The link
  pins the computer's identity. Its owner checks the pictures and decides.
  With a plain address, the connecting person must also compare the pictures
  and select **They match** if they are the same. The new connection opens in
  Connections, ready to open a folder. The name comes from
  the host (`laptop` for `laptop.example.ts.net`); a second one is `laptop 2`.
- Opening **Pair a device** starts one five-minute window, only on the local
  host and only when remote access is on. The sidebar borrows space for a
  complete QR code without changing its saved width. A short screen keeps
  **Copy link** and **Cancel**. Compare one device at a time; **Next device**
  switches the displayed proof and both decisions together. A new question
  starts on no button, so an Enter cannot answer it; Tab goes to
  **They match**. A question of a device that left goes away. A single watch follows the host
  revision. Expiry, approval and cancellation do not restart pairing.
- Closing the section or leaving Remotes allows two seconds to undo the
  collapse. After that Crude closes only the window this shell opened.
  A return during that interval preserves the request and original deadline.
  The core also releases the window when the owning session ends. Viewing a
  window opened in Settings or another shell never renews it or takes ownership.
  **Stop** explicitly closes the displayed window. Turning on remote access
  and choosing a network address always require a separate Settings decision.

The two forms share the panel, so opening one closes the other, and an opened
form takes the keyboard. Esc goes back to its header. **Open folder…** on another
computer browses that computer's folders in the shared folder picker, through
the manager's `Folders` port. The globe is fourth in the default rail,
immediately after Recent Workspaces. Refresh lives in the context menu, not a
dedicated list/footer control. It uses the same retained activity-list
ProgressRule and visible-only animation cadence as Workspaces: keep usable rows
during reads and failures, reject stale completions, and clear the refresh error
on the next attempt. Menu callbacks and form results are fenced to their manager,
form and workspace lifetime; they never start I/O on Update. A workspace switch
or shutdown cancels a pairing in progress, so the host's window never waits for
an answer that no screen can give.
Switching backends prepares the destination and applies existing dirty-editor,
pending-command and private-draft safeguards before replacing the old attachment.
Failure leaves the old backend usable; no peer work is stopped. Late results are
fenced by exact backend/form generation.

Connection metadata (name, HTTPS address, core fingerprint and recent folders)
lives in the shell client's private `remotes/connections.json`, not the
selected remote host's config (store version 3). The startup updater rewrites an
older catalog: web entries keep their address and pin, and SSH entries become
unpaired entries without an address that ask to pair again. A connection's
device identity seed uses the OS
keychain when available. Writing an unencrypted private 0600 credential file requires explicit
fallback consent and a persistent visible notice; owner-only permissions are not
encryption. Connection tests never use a saved device identity for a changed
address or core fingerprint merely because a display ID matches. Changed authority requires new
pairing. Pairing is never automatically retried. Removing a client entry removes
its client credential, not a substitute for host-side device revocation.

Both `Hello.Schema` and the full 64-hex source cohort `Hello.Build` must match
before application traffic. Different native images of that same cohort are
admitted; image hashes are installation identities, not authentication. See the
[identity and generation contract](core-client-protocol.md#wire-format-and-bounded-delivery).

A connection is one HTTPS address with its pinned core identity. The shell
selects a connection; it does not implement its transport. Both computers must
run the same Crude release; a different release is refused with guidance to
update, never adapted. See [core transport and trust](core-client-protocol.md#trust-secrets-and-platform-limits).

These ownership and trust rules are not evidence of native Windows, physically
distinct-host, complete install-process or resource acceptance. Those gates
are recorded separately by the active implementation/validation plans.
