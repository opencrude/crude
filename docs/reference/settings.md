# Settings layers

> Status: Current reference for the three-level settings model (app → workspace → session).

Crude has three settings layers. Each stores only its explicit choices. A value
not configured at that scope inherits from its parent. The last explicit write
to a field wins; ordinary settings saves have no configuration revision,
preimage or conflict gate. Users and agents use the same rule.
Workspace analysis Trust, prediction consent and project tool decisions are
explicit, independent exceptions: none inherits from the application or session
layer, and only the dedicated human flow can change its authority.

```
Application  (~/.crude/config.json)
    ↓ MergeAppWorkspace
Workspace    (workspace.db / workspace_settings)
    ↓ explicit agent choices and session flags
Session      (session DB / session_agent_settings + session_flags)
```

## Explicit choices and live inheritance

**Workspaces inherit live.** `WorkspaceOverrides` stores a partial JSON object
per category holding only the individual leaves the workspace changed. Every
field it does not name keeps following the application layer forever, so
turning something off at the application level reaches the workspace even
years later.
Analysis Trust instead resolves to **Ask when the folder opens** when absent or invalid.
Prediction consent resolves to **Off**, with no invented spending allowance.
Project tool decisions are workspace-only audit evidence; generic preference
edits and capability snapshots cannot grant or reset them. Installation authority
belongs to the native setup owner's consumed, live decision, not the saved row.
The dedicated workspace setup transaction is separate from ordinary settings.
An application config may contain an inert value for this field; it is never
published as application or inherited workspace authority. Unrelated application
saves retain that data without accepting a new or changed value.

**Git → Format before commit** is off by default. In a trusted workspace,
Crude formats the selected saved files with the same formatters as Format
Project. Open documents stay with the editor. Crude stops before staging if
it changes a file. Review the changes and select the lines to commit.

**Repositories → Repository actions → Exclude repository** stores one workspace mapping per worktree. **Include excluded repository…** clears that mapping. Exclusions do not inherit from the application and are not file access controls.

**General → Workspace → Ask before switching** is an application preference. It is
on by default. Check **Do not ask again** in the switch dialog, then select
**Open workspace** to turn it off. Cancel does not change it. Unsaved-work,
draft and trust checks still apply.

**General → Git → Ask before using Git LFS** works independently. It is on
by default. **Do not ask again** takes effect only after **Track file**. Turn the
confirmation back on here at any time.

**General → Conversations → When you change the model** is application-only.
**Ask first** is the default. Choose **Send a summary** for an Errand summary or **Send
the whole chat** to send the current context without a new summary. Checking **Do not
ask again** in the switch dialog saves the selected option; Cancel saves nothing.
Select **Ask first** to restore the prompt. If the new model cannot fit the kept
context, the run pauses rather than compacting it without permission.

On a project switch, the target workspace database is opened before the old
shell attachment is detached; peer work in that project is retained. Its effective theme is then applied before target-owned
editors, tree, and session projections are constructed, so no frame is built
with the previous workspace palette.

**Sessions also inherit.** A new session does not pin the parent's account,
model or thinking effort. Only an explicit session edit creates a local choice;
Reset removes it. Session metadata and historical request attribution do not
select a future account. Agent definitions and session overrides store account
IDs, not credentials or copied endpoints. Missing required configuration leaves
the connection unavailable and guides the user to configure it; Crude does not
choose another account, migrate a renamed field, or repair the configuration.

Forms compare their draft with its initial values to produce `SettingEdit`
entries: an exact path plus the new value, or removal to inherit. The storage
owner applies those entries to its latest file/row. Untouched siblings are not
replayed. An explicit `false`, zero, empty collection or parent-equal value stays
stored according to the field's declared semantics; it is not re-diffed away
against the parent. Arrays are one field, not separately merged items. Maps
merge by key, including the first entry. Creating a group or editing a
neighbor must not turn an absent map into an explicit empty one.
In **Appearance → File tree**, **Hidden files**, **File icons**, **Git status**,
and **Problems** are on by default. An explicit Off stays distinct from the default and from workspace
inheritance. The Git status and Problems switches hide marks in the file tree
without changing the Git or Problems panels.
**File icons** controls the file glyphs in the tree and file lists. If
**Nerd Font icons** is unset, Crude uses terminal detection. Set it explicitly
to control extended glyphs in the tree, file tabs, Git and Local History
reviews, and Problems. Turn it off if the terminal shows boxes instead of icons.

Each shell resolves its local font before it starts the UI (`fileicons.Warm`),
including shells connected to remote and paired cores. Explicit settings take
precedence, then `NERD_FONT`, `NERD_ICONS` or `NERDFONT` (`1` or `0`). Color
depth and the terminal program name do not establish glyph support.

- Windows: the window of the console tells which program draws it
  (`readConsoleHost`), not the environment: Windows Terminal gives `WT_SESSION`
  also to another terminal that starts from it. A new console that Windows opens
  in the default terminal (a double-click on `crude.exe`, a shell from the Start
  menu) has no `WT_SESSION`. Windows Terminal then uses the profile that starts
  the same program, or else only `profiles.defaults`. The classic console names
  its font itself; it draws all icons since Windows 11 24H2.
- Windows Terminal: `WT_PROFILE_ID` selects the session's profile. The profile's
  own face precedes `profiles.defaults`, fragments that update the profile, the
  defining fragment and finally Cascadia Mono. Both the installed profile and a
  new fragment without a local override work. Crude checks the primary family
  against the user and system font registrations, including installer filenames.
- Linux and macOS: Crude checks the private Ghostty window configuration or a
  directly configured Ghostty, kitty or Alacritty family. It uses Fontconfig on
  Linux and looks in user and machine font folders on macOS. A terminal on a
  Linux desktop draws the icons that its font lacks from the font that Fontconfig
  selects, so an installed Nerd Font is enough there.
- Visual Studio Code and the editors made from it, on all systems: the font list
  of the integrated terminal, or else that of the editor. One Nerd Font in the
  list is enough.
- Ghostty 1.2, kitty 0.36 and WezTerm 20230712 or later have the icons built in.
  Each terminal gives its own name and version (XTVERSION), also over SSH, and
  `fileicons.UseTerminalVersion` then turns the icons on. This is the only check
  that works when Crude runs on another computer than the terminal.
- In a direct `xterm-ghostty` session Crude knows the icons of Ghostty before
  the first frame, from `TERM_PROGRAM` and `TERM_PROGRAM_VERSION` as well as
  `TERM`. An unreadable profile, an included configuration or a custom font
  codepoint map can change these glyphs, so the icons then stay off.
- For installed fonts the file must name the selected family and Nerd Fonts
  version 3, the layout used by Crude's glyphs, or have the icons from its maker,
  as Cascadia Code NF. `JetBrainsMono NF` is the primary family in the installed
  profile. `Crude RTL` is a fallback, not an icon font. An unknown terminal
  without verified font support uses plain labels.
  Use the explicit switch for terminals that cannot report their font.
- The same probe reads whether the terminal draws Crude's own symbols, such
  as the logos of the agents and the round scrollbars. They need Crude RTL 9 or
  later as a fallback: in the Windows Terminal face list, a Ghostty
  `font-family` on macOS, or the face that Fontconfig selects for the symbols on
  Linux. A face that is newer than the running terminal does not count on Linux:
  the terminal draws it after it is opened again. It has no setting; it is not a preference. `CRUDE_FONT=1` or `0`
  overrides the probe for a terminal that cannot report its fallbacks.

Application commits patch the original config JSON under its existing lock;
workspace commits patch the sparse overlay in one SQLite transaction. Session
edits apply to the current explicit session layer under its existing owner lock.
Read/request snapshots and publication generations are detached projections, not
extra configuration authorities. Parent changes affect later requests without
relabeling old output or scanning and rewriting closed sessions.

The same model-switch rule applies to Session, Workspace, and Application
Settings. Only a change to the running agent's effective model or account
ends a provider retry wait. A session pin takes precedence over a
workspace choice, and a workspace choice takes precedence over the application
default. Reset removes the pin and can expose a different inherited model.
If the agent is waiting to retry a provider request, it ends that wait and
continues the same turn on the new connection. Requests already in flight
and their tool rounds are not interrupted, and the context-switch preference
still applies. Unrelated or masked edits do not interrupt a wait.

A connected preference save waits for the post-save settings publication to be
installed by its owning shell before reporting success or rebasing the form.
The core's derivation-generation fence prevents a reset from returning an older
snapshot while the committed replacement is still being encoded; identical
settings also complete this fence. A durable save whose display refresh fails
keeps the draft and explains that the settings were saved but not refreshed.
This is an observation boundary, never a configuration revision or conflict gate.

**Save as Workspace** patches only explicit eligible session role and named-agent
choices, including the Memory Agent model, delegation and the sub-agent limit. It preserves unrelated
workspace settings and the source session's choices. Session-only root identity,
Code Intelligence, the Memory switch, log preferences, invocation secrets and capability opt-outs
are not promoted. **Reset section** removes only that workspace section and
preserves unrelated unsaved preferences. Role Reset previews its corresponding
parent role; session Reset removes the session preference layer, not history,
work or separate capability opt-outs. All wait for persistence before success.

Turn logging is also an explicit session flag. It is saved with the other
session flags in one transaction, under `session_runtime_state` key
`settings.turn_logs/<sessionID>`. Reset removes it and updates the running
logger; no workspace log flag is written.

**Memory** in `/settings` controls workspace memory for that session. It is
on by default. Off stops automatic recall and learning, memory-backed history
search and memory tools, including feedback. It also stops copying new prompts
and their attachments into application history, including queued input and steering. It does not erase existing memory
or stop the ordinary conversation transcript. It applies at the next session
turn and cancels that session's outstanding memory jobs then. Other sessions
and the user's workspace Memory browser are not switched off. On restores
access subject to the workspace's automatic-memory and tool settings. Agents
can also use `settings.set` and `settings.reset` at session scope with the path
`memory_enabled`.

**Accounts own complete connections.** Application Settings → Accounts is the
single catalog for credentials and request configuration. There is no separate
Providers page, saved provider map, live template link, or override switch. Each
account has a stable ID, display name, complete `connection`, and its API key or
OAuth credentials. Provider attribution is retained for produced requests and
history; it does not resolve another configuration owner.

**Add account** is a two-step wizard. Step 1 offers **ChatGPT** (browser
sign-in) and **Custom** (your own server address) before the **Use an API key**
list. The embedded catalog supplies each lab and its key site: OpenRouter,
OpenAI, Anthropic, Google Gemini, DeepSeek, Mistral, Alibaba, Xiaomi MiMo,
Z.AI, xAI, MiniMax, Groq and Ollama Cloud. No sign-in action appears in step 1.
Use standard API keys. For subscription plans with a separate address, use
**Custom** and the address and API format for that plan.
Step 2 shows only what that choice needs: Sign in for ChatGPT, the key for a
lab, or the server address, API format and an optional key for Custom. A lab's
address stays under **Advanced → Server and authentication**; to use another server, add a Custom account.
**Check connection** lists the models that the draft reaches; a failed
check shows the reason and does not block Add. Back and Esc return to step 1
and keep the draft. Choosing another connection starts a new draft and never
carries credentials to it.

Open **Advanced** for server settings, authentication headers, API request
options, extra JSON, timeouts and retries. Folding it keeps your draft.
Set models and limits in Agents. When a model reports both a default context window and a
maximum, the picker shows both. A warning about a higher value does not change
your override. **Clone** copies the selected connection into a fresh ID,
never copying API-key or OAuth credentials. Account Save writes that identity's
explicit changes; unrelated preferences never replay the account map. Ordinary
account edits do not require a configuration revision. Credential rotation still
cannot revive a removed/reconnected account. Accounts remain application-only.

**OpenRouter routing.** In **Application Settings → Accounts**, edit the
OpenRouter account and choose **OpenRouter routing**. Choose **Account
defaults** or an exact model under **Rules for**. You can enter a model or
endpoint ID that is not in the suggestions. Select several providers in one
list. **Update account** applies all the rules. Back keeps the draft;
**Remove model rule** restores the account choices for just that model.

- The account lists providers from its own OpenRouter API. Selecting a model
  loads its endpoint tags instead. The picker shows listed input, output and
  cache-read prices in USD per million tokens, cache-write rates when supplied,
  and recent uptime when available. A blank rate is unknown. A base ID can
  match several endpoints with different prices. These figures are not a
  guarantee of eligibility, final charges or a cache hit.
- Discovery runs in the background. The workspace keeps recent lists in
  memory for the same connection and credentials. It checks again on use
  after ten minutes for providers or one minute for model endpoints.
  If a refresh fails, the picker identifies saved suggestions and hides old
  rates. Reopen the list to retry. You can still enter IDs and edit or remove
  existing choices, even with no previous list.
- **Allowed providers** is a hard limit. Choose a single provider to pin it.
  A base ID includes its variants. A regional ID such as
  `google-vertex/us-east5` selects just that endpoint. **Excluded providers**
  removes providers. Model rules can narrow account limits, not relax them.
- **Provider order** is a preference, not an allowlist. It takes precedence
  over [automatic cache routing](https://openrouter.ai/docs/guides/best-practices/prompt-caching).
  Leave the order empty for automatic routing. Crude sends a stable, opaque
  conversation ID to OpenRouter unless the account already specifies a
  session or cache key. It sends neither the local ID nor the folder name.
  A change of provider, a fallback or cache expiry can still increase costs.
- **Advanced** includes sorting, quantizations, required parameters, privacy,
  price limits, throughput and latency. Prices are maximum USD per million
  input or output tokens, per request or per image. Zero is a limit, not a
  blank field. A per-request cap does not cap token charges. Use **Group by
  model** with a sort order to group or rank endpoints together. Performance
  targets support P50 (median), P75, P90 and P99. A model's throughput or
  latency targets replace the account targets for that metric. OpenRouter
  prefers endpoints that meet all targets, but does not guarantee response
  times. These are [request-level
  controls](https://openrouter.ai/docs/guides/routing/provider-selection),
  not edits to OpenRouter's hosted account, billing plan or API keys.
- The OpenRouter preset (including a proxy) and the official public and
  regional API addresses support routing independently of the chat format.
  A routing edit checks the reviewed account again before writing. A stale
  editor cannot silently replace a newer rule. Do not mix a provider rule
  with model or provider overrides in Extra JSON. The same rules apply to
  agent requests and the selected OpenRouter search model. See [semantic
  control](control-contract.md#one-api-and-its-owners).

**Settings → Compaction** is how every agent makes a long chat short
(`setting.Compaction`, stored in `agents.compaction`; absent fields are the
defaults). **Written by** is **Native, then Errand** (default, called Auto in these
documents), **Native only** (Provider only) or **Errand only**. The other choices:

| Choice | Default | Effect |
|---|---|---|
| Errand writes /compact | On | Off: `/compact` follows **Written by** |
| Compact on its own | On | Off: only when asked, or when the context does not fit |
| When it is full to | Auto | A percentage instead of the cost rule |
| Prepare early | On | Off: the summary is written when it is due; the agent waits |
| Compact Errand after its work | On | Off: the workspace Errand keeps its chat |
| Keep word for word | Empty | Tokens of earlier user text that stay as they were |
| Add a work record | On | Off: no list of files, commands and Git changes |

An agent's own **Summarize a chat at** and **Keep word for word** win over this
page. In Workspace scope, a blank threshold or retention field explicitly
selects Auto (stored as `-1` for the percentage and `0` for retention) when
clearing a fixed choice. Reset the page to inherit the application values.
The writer can also be set by **Who writes summaries** of an account. That account field is
**As all accounts** (default) or one of the same three writers. All of these
apply to live agents before their next request.

Auto checks the selected wire and model at first need. It skips the provider
after a model change, because the new model does not have the conversation in
its cache. For any checkpoint the provider does not write, Errand writes it, or
the agent's own model does when Errand cannot run or is cheaper with its cache.
Provider only does not substitute another model. Errand only makes no native discovery
requests. The agent's **Summarize a chat at** help shows the selected model's
observed support. **Check for summaries again**, when offered, takes effect on
Save; Cancel changes nothing. The next eligible compaction discovers again.
Forgetting a check does not delete transcripts or force a cold replay of an existing checkpoint.

On supported Messages and Responses connections, a configured threshold edit
applies only at a Crude checkpoint boundary. It does not start an independent
schedule. A provider quota or retry veto never causes a second portable request
on the rejected account. Use a different writer in Auto, or repair the account.
See [native compaction](adaptive-context.md#native-compaction-on-custom-connections).

**Removing an account cleans up application settings.** Before you confirm, the
dialog shows which application settings change
(`setting.AccountUses`). Confirming removes the account and, in the same file
write, releases those settings (`setting.ReleaseAccount`): Researcher, Crafter,
Errand, named agents, Memory Agent and editor suggestions go back to their
parent's account and model; Main Agent has no account until you choose one;
Auto Review turns off if it uses the removed account;
search methods with the account are removed. The file owner checks that the
account and the preview still match before it saves the changes. Open
Settings continue on the cleaned values and keep unrelated unsaved edits. A
setting that still names a missing account (a workspace override, a session
choice) shows **Removed account**, never the ID, and cannot select it again.

Additional request headers use a native **key/value table**
(`ui.KeyValuesFieldState`): Header/Value captions, Add header, row removal, and normal
editing/navigation. There is no inherited read-only header view. Secret fields
stay masked and refuse Copy and Cut. To paste into **Server address** or
**API key** when the terminal takes Ctrl+V, right-click the field and choose **Paste**.

Header names are public and header values are write-only. The core sends a
connected shell each stored header's name (`AccountView.HeaderNames`), never
its value; the table shows the value masked like a stored API key. An
untouched masked row keeps its stored value by name (`SecretMap.KeepKeys`),
typed text replaces it, a removed row removes it, and renaming the row asks
for the value again. A kept name that the core no longer stores fails closed.
MCP connection environment, headers and secret references use the same
per-name rule. One validation rule (`provider.ExtraHeadersProblem`) names
each problem before Save: a missing name or value, a name or value that HTTP
cannot carry, a credential header (put credentials in API key), a header that
Crude sets itself, or a name entered twice. Saved accounts are checked only
for what a request cannot send, so a stricter editor rule never stops an
existing account.

Accounts and Agents catalogs share full-width search, single-line results, and
bottom-anchored actions; narrow screens stack actions below results. The retained
Settings frame never resizes or moves because an editor opened. Back/Esc handles
navigation and exact discard decisions; × and Close close the whole window.

### Window colors

**Appearance → Theme** changes the whole window when you choose a theme.
Moving through the open list does not change or save the theme. Esc closes
the list without a change. **Dusk** uses softer gray
text and subdued syntax on charcoal. **High contrast** keeps white text on
an almost black page. **Dark** is the default. The preset list is shared
with semantic settings control. Choose **Theme** for syntax colors to use
the window palette for code as well.

### Editor presentation

The Editor page's Tab size, Word wrap, Wrap at column, Line direction, Line
numbers, Syntax colors, Show whitespace, Indent guides and Minimap preferences
reach existing, linked and newly opened documents. A saved choice is
published to peer shells; Reset restores live inheritance. Source bytes, selected
characters, dirty state and Undo remain unchanged by presentation changes.
Wrap at column defaults to 0 (fit the pane). A positive column limits the
wrapped text width when Word wrap is on. A narrower pane wraps sooner. A
workspace can explicitly choose 0 even if the application has a positive limit.
Tab size is a 1–32-column inherited display width and fallback indent for
undetected content. Indent with (Detect, Spaces, Tabs) and Indent size (0 for
Detect, otherwise 1–32) are independent preferences. Workspace choices remain
sparse, including explicit Detect/zero; Reset restores the live parent.
Applicable EditorConfig and explicit per-file menu choices take priority.
The header exposes the effective policy and its menu identifies the source.
These choices do not rewrite existing indentation; Convert is a separate native
transaction. See [file policy](editor.md#indentation-and-block-only-comments).

**Syntax colors** starts with **Theme** (`theme`): source code then has
the colors of the theme of the window. Another choice keeps its own colors in
every theme. Only a value that a person chose is stored.

Syntax palettes affect source ink only. Line numbers are on unless explicitly
turned off; hiding them keeps diagnostic/change lanes. Whitespace markers never enter copied or saved text. See
[editor presentation](editor.md#display-preferences) for projection contracts.
Indent guides are on by default; Minimap is opt-in. Guides follow the effective indentation step;
the minimap uses the same scroll model and hides in narrow panes. Reset removes
only explicit choices and restores live inheritance. See
[orientation](editor.md#indentation-guides-and-minimap) for sampling and geometry
bounds. The remaining semantic work is tracked in [Complete editor experience](../plans/editor-parity.md).

### Stop confirmation

**Application settings → General → Conversations → Ask before stopping**
is on by default. Esc in an empty composer and **Stop agent** ask before
stopping the agent. **Stop** with **Do not ask again** stops that run and turns
off confirmation across workspaces. Turn the setting on to restore the question.

### Sessions of other programs

**General → Sessions of other agents** has **Show them in Crude**, and in
Application settings also **From** (the agents) and **More folders**.
`history.enabled` controls discovery of sessions from other programs. It is
on by default. A workspace can override the application switch. When off,
Browse and Folders are empty and Refresh does not scan or clear the shared
cache. This does not change Local History or delete saved Crude sessions.

Only the application sets `history.hidden_sources` (source IDs) and
`history.folders` (objects with `source` and absolute `path`). Both default
to empty lists. Paths are store roots, for example a Codex `sessions` folder,
not workspace filters. A hidden source stays hidden even for an extra folder.
Only a person may change these settings. `settings.get` can read them.
See [history import](acp.md#history-import).

### Session clear defaults

**Application settings → General → Clear session** sets what to keep when
using `/clear` or the saved-session row action. **Keep its prompts**,
**Keep what it learned**, and **Keep its Board messages** are off by default and
never inherited from a workspace. Clearing always requires a preview.
See [Clear a session](session-commands.md#clear-a-session-clear).

### Workspace entry defaults

Home, personal folders (including Desktop), and filesystem roots turn off
Local History and language servers by default. The core applies these defaults
after application preferences and before explicit workspace preferences. The
workspace stores nothing for automatic choices. Reset restores the folder
default. The **Local History** and **Code intelligence** switches explain it. Enabling
Local History requires a profile outside the folder being tracked; a history
store cannot contain itself. A child folder uses normal project settings.

When the first attachment opens one file, no language server starts, even if
workspace preferences enable it. Opening the parent as a project activates the
saved project settings on the same actor. An additional file shell does not
change settings or request a language-server view for the document; a project
shell can still analyze it. A file launch in a top-level folder also gets that
folder's Local History default. These rules do not grant project analysis Trust.

An explicit top-level entry with services off posts one unread workspace
notice. It names only the services that are off and offers **Open Workspace
Settings**. A file entry uses the same notice to name the file and folder and
explain how to show the tree. Reopening renews the notice instead of adding a
second unread row. It stays in **Notices** after the startup prompt closes.

In file mode the workspace **Code intelligence** switch is read-only. Choose
**Open folder as workspace** in the file notice, or open the same folder from
the picker or Recent Workspaces. Crude keeps the editor, unsaved text, undo
and composer draft in place. It applies the saved project settings without
saving the file or changing another shell's attachment.

### First-use profile choices and AI setup

The selected core owns two application-only choices under `onboarding`:

- `introduction_completed` records introduction completion.
- `ai_setup_reminder_hidden` suppresses proactive AI setup reminders.

Both choices use the existing sparse field-edit save path.
They have no workspace or session override, separate setup database, trust database, or configuration revision gate.
Local and remote cores keep their own choices and accounts.

Introduction eligibility uses committed profile metadata before startup writes.
A saved completion, saved account, or saved workspace directory identifies previous use.
An absent flag or an empty configuration object alone does not identify previous use.
The metadata check does not open workspace databases or inspect project trees.
Unreadable or malformed configuration remains a repair condition, not proof of first use.

A new profile launched without an explicit path shows one native introduction with four feature rows and **Let's go!**.
That button opens the shared native folder picker directly at the launch folder.
The picker confirms the current root unless the user highlights another folder.
The completion save runs off the UI thread and does not block folder selection.
A failed save remains visible and passes to the attached shell as an operational issue.
The introduction can appear again if persistence fails.

Esc before **Let's go!** quits without completion.
Picker cancellation returns to detached project selection, not an attached launch-folder workspace.
Project attachment precedes AI setup guidance.
Established project launches keep the current workspace home, controls, and services.
Existing in-project switch confirmation and dirty-work protection remain unchanged.
See [startup admission](core-client-protocol.md#startup-before-workspace-attachment) for launch paths, the chooser and request bounds.

After attachment, a shell can show **Set up AI** when no saved account exists.
It asks for an account and for two models: one for Main Agent and one for Errand.
It says why: Errand does the background work of every session (checkpoints,
code suggestions, memory and language-server checks), so a fast, low-cost model
keeps that work quick and cheap. Until the user selects one, Errand uses the
Main Agent model. A ChatGPT account needs no second choice: Errand uses its
background model (see [ChatGPT accounts](#chatgpt-accounts-set-up-the-background-agents)).
The text always shows in full; the frame grows instead.
The reminder reads committed state and appears at most once per shell launch.
It has exactly two buttons: **Do not show this again** and **Add account**.
**Add account** has initial focus and opens the native Add Account form directly.
Esc defers setup without suppression.
Suppression closes the reminder only after a successful application preference save.

Suppression hides proactive reminders only.
An explicit New Session action still receives typed missing-account or missing-model guidance and offers the matching setup action.
Missing accounts lead directly to Add Account, not the Accounts catalog.
A saved account without a Main Agent model leads to Main Agent settings.
Neither condition creates session artifacts.
Historical-session account repair and request attribution remain unchanged.

Only this setup route continues from successful account Save to the Main Agent model draft.
The draft offers the new account without saving a role choice.
Choosing a model applies the explicit Main Agent binding automatically.
Account or model errors retain the correct draft, and cancellation leaves project files available.
When a setup route's Settings Save first commits a Main Agent model, setup opens
Errand's **Model** tab, unless Errand already has its own model or uses a
ChatGPT account's background model. The field says
why a fast, low-cost model is a good choice. Opening the tab saves nothing; Errand
keeps using the Main Agent model until its own choice is applied and saved.
Setup neither creates a session nor starts inference or retries a failed action automatically.
Normal authentication and model-list requests retain their existing behavior.

### Durable startup and operational recovery

If Crude cannot write its profile or log because the folder is read-only,
startup names the data folder and asks the user to check its permissions.
The terminal keeps the failed operation and exact path in Details. Crude does
not switch to another profile or reset saved settings.

Invalid or missing selected accounts, invalid connections or credentials,
unreadable/malformed configuration, invalid network policy/certificate files, and
failed session resume/startup do not lock users out of the IDE. Crude opens its
usable shell and shows a native, movable/resizable **recovery dialog** with the
reason, helpful repair guidance, and an explicit Accounts/Main Agent/Network or
Edit config file action. Close/Esc dismisses without a retry, fallback account,
reset, or data loss. Long details remain complete, copyable and scrollable.

The same evidence is recorded independently in Notices.
Opening Notices is optional.
New Session with missing configuration opens the matching native setup form, as specified above.
Other New Session and Resume failures show the recovery dialog.
Neither path adds an error to the launcher button or requires Notices to find the reason.
The launcher remains intact beneath the modal.
Failed registration releases unstarted backend workers.
Saved conversations and pending inputs stay with their session owner.

**Chats** keeps a damaged session in the list with **Cannot open**.
A damaged subagent also prevents its parent and siblings from opening. The
core leaves those files in place. Other sessions can open. Rename and clear
cannot change the damaged session. Keep the original database and its journal
files together. Restore a known good backup in a separate profile with the
matching Crude version. Restart the core to check the files again. A damaged
shared workspace database still stops startup. See [saved data update](core-client-protocol.md#saved-data-update).

Configuration loading understands only current-schema fields. Unknown or
wrong-type ordinary leaves are ignored independently; valid neighbors remain
usable. This is not a legacy translator, automatic migration or repair write.
If a removed field was needed, the user must configure its current replacement.
Malformed files remain byte-exact and can
be opened in the native editor. Keep a copy of `config.json` before editing it.
Correct the JSON or restore your own backup of `config.json`, then restart Crude.
The database updater does not create a settings backup. Invalid
or unknown network policy blocks outbound requests until an explicitly validated
repair; keeping the UI accessible never bypasses a proxy or trust policy. Genuine
terminal initialization failure is distinct: a dialog cannot be painted when no
terminal is available.

### Skills, MCP, Sources, and Acquisition

These entries are last in the AI category group, before IDE. The category rail, filtering and keyboard navigation use the same grouped
order in both settings scopes.

Skills and MCP use a single store-style catalog, not administration tables or
separate Installed/Discover modes. Cards show names, publisher/source, descriptions,
setup state and a native Install/Manage action. The **Installed** chip is an
explicit local filter: it never starts an external search, process or provider
request. Typing searches enabled sources live after a short pause (Enter searches
at once) with the shared progress rule; Source and Sort open explicit choice
lists, not hidden cycles. See [Settings design language](settings-design.md). Source selection queries that exact source rather
than filtering an already capped all-source page. Inspect replaces only the right
pane; Back retains query, selection and scroll. Scope remains
Application/Workspace in the Settings sidebar. Source names, field labels/descriptions and
stable setting IDs participate in Settings search. Hidden catalog controls have
empty geometry and cannot paint or activate on other Settings pages.

Skills offers local Create/Add, instructions and contained file browsing,
and Automatic/Manual only/Disabled modes. `/skills` opens the simple activation
modal instead of inserting an ID-based invocation into the composer.
Managed artifacts are immutable; Make local copy creates a distinct authored
identity before native editor opening. Remove unregisters the selected binding,
not the authored directory or another workspace's selected artifact.

An installed skill is a standard `SKILL.md`. The bounded YAML parser validates
identity, text, duplicate keys, anchors/aliases and resource containment. Other
clients' extension fields (including hooks) remain inert: Crude neither executes
them nor rejects the instructions because it does not implement them. Tool
requests accept spaces, commas or YAML lists, retain parenthesized expressions,
and never grant permissions. Scalar metadata keeps its literal text; nested
host objects are uninterpreted. `compatibility` is human-readable source guidance,
not a list of executable names, and accompanies activated instructions.

Loading/installing verifies content, not this host's readiness. Explicit
`crude.os`, `crude.arch`, `crude.product`, `crude.requires`, `requires` and
`dependencies` metadata declarations are checked separately before activation.
Missing dependencies leave a durable, readable **Installed · setup required**
skill; repairing them permits activation without another install or approval.
Disabled skills stay disabled. Corrupt/unsafe packages still fail installation.

MCP registration is likewise separate from connecting or launching. Registry
fixed headers and declared-variable defaults are preserved; missing required
headers install as empty editable header rows with **setup required**, not as a
silently incomplete connection. Fill them or bind Secret references in the
existing connection editor. Stdio setup checks include the actual inherited host
environment, with explicit values taking precedence; shell-host checks run on
that shell. HTTP headers never inherit same-named environment values implicitly.
Only declared registry variables are substituted, never arbitrary brace text.
Unresolved command/endpoint variables require manual configuration; unsupported
transports remain explicit rather than being guessed or silently substituted.
No credentials, launch approvals or tool grants are inferred by installation.

Install and Update first show the exact source, revision/digest, target scope,
requirements, requested access and previous binding. Confirm rechecks that
preimage before publishing. Search sources again explicitly before reviewing an
updated source revision. Downloads share a bounded immutable artifact cache;
cancellation detaches one requester. Changed metadata/source/binding fails closed
and requires another preview. An installation is not execution approval.

Remote skill review treats the selected repository subtree as remote metadata,
never a directory on the core host. The pinned archive is validated before
registration. Connected capability failures retain the actionable reason with
private connection/source/proxy values redacted rather than reporting a generic
settings failure.
Ordinary capability registration edits have no whole-settings revision gate.
Immutable install/update reviews and tool grants retain their exact security
preconditions; changing an unrelated preference does not invalidate a toggle.
Workspace capability commits patch only their addressed registration fields;
unrelated agent, IDE and capability choices stay untouched. Redacted sparse read
projections preserve field presence, including explicit false and entity
deletions, without inventing zero-valued acquisition or connection settings.

Agent acquisitions publish through the same sparse registration maps as manual
installs, but the binding follows the target scope: **Application Settings** by
default (an install belongs to the user, not the project), or Workspace Settings
when `capability_activate` is called with `scope: "workspace"`. The writing layer
commits only the selected identity against its reviewed preimage, preserving
unrelated preferences and neighboring installs. There is no second runtime
installation registry. Application registrations are inherited by every
workspace; workspace registrations appear only in Workspace Settings. Live agent
changes refresh retained Settings, composer lists and Home through passive
observation without reconfiguring transports or reading skill files on the UI
thread. Observation does not depend on a launcher screen: an active agent may
remove that screen while Settings or the composer mention list remains visible. Open
inspected MCP tool details refresh their exact schema/grant in place, or clear
obsolete evidence when a tool disappears, without replacing focused filters or
editable drafts.

Cold retained-workspace creation initializes capability metadata off the actor
before shell attachment, without starting transports or downloading/executing
anything. Passive capability reads are independent of long-running settings
operations; editable policy reads still follow preceding saves. Explicit refresh
results are workspace- and sequence-fenced. Failed observation keeps usable named
resources visible with refresh-failed status, and invalid/setup/approval-required
MCP configuration cannot be hidden by an idle or cached transport state.

MCP details include Overview, Connection, Tools, Resources, Prompts, Access and
Activity. Connect/disconnect, detached Test, refresh, sign-in/out and Save
connection are explicit operations. Use **Tool access** to turn off a tool or classify it for a restricted role.
Unknown external effects require an unrestricted role; server annotations are not
permission. Each call uses the ordinary permission mode. Manual, Auto Review
and YOLO do not create separate sets of tools on each turn. A changed tool
cannot inherit its old effect classification. Scope labels are not sandboxes.
External writes do not participate in native undo.

**Installs → Limits** applies the skill archive size limit to its
transfer and selected extracted files. Zero sets no size or install deadline.
Package runners manage their own downloads. Tool count and total schema size
are optional request limits. Existing explicit settings are preserved. The
bounded reads of untrusted protocol messages and model inputs remain separate
from streamed on-disk skill assets.

OAuth credentials are application-owned and bound to connection ID and endpoint.
Sign in presents the authorization URL with an explicit Open browser action;
headless users may paste the exact loopback return URL. State/issuer mismatch,
expired credentials, cancellation and reauthentication have recoverable states.
Secrets and callback payloads are never tool output. Resources and prompt
templates support explicit text-only fetch/preview and source-attributed composer
attachments. Changed session, agent or draft rejects a late attachment. Nothing
is submitted automatically.

`/skills` and `/mcps` open separate **Skills** and **MCP servers** views of one
session capability modal (no tabs). It is quick, temporary per-session control,
not configuration: a padded heading naming the view and owning session (the
window border carries no title), local search and a single-column list of self-contained bordered cards: name,
compact facts (use mode, scope and source, or observed connection state and
transport), a switch with a square knob, and up to three description lines.
Clicking a card (or Enter / Right) expands it in place with the full description
and every fact (use mode, scope, version, path, source; or connection, transport,
endpoint and observed tools); clicking again (or Enter / Left) collapses it. The
switch (click or Space) turns that skill or MCP server off or on for the selected
session and every agent it runs (root and children), while they work or idle.
An empty view shows a framed guide explaining what skills or MCP servers are and
where to start, centred in the modal (Install & manage, adding your own in Settings, or asking an
agent); a search miss explains how to recover. One **Install & manage** button
opens the matching Settings page. Switches persist
in the session (`session_capabilities`), survive resume, and never change the
Application/Workspace registration, other sessions, the composer, MCP
transports or access grants. A registration turned off in Settings shows "Off in
Settings" and cannot be turned on per session; without a session switches are
read-only. Running agents observe a change at their next request or tool call:
an off MCP server's tools leave the request, and its calls, resource/prompt reads,
`capability_activate` are refused; skills cannot be activated
and search marks them off. Instructions already loaded stay in context. The
palette's **Session Skills** and **Session MCP Servers** actions open the same
views; the composer has no
**+ Capability** control and `/skill` and `/mcp` are removed. Toggle receipts are
session-owned explicit sets, without a configuration revision; refreshes are modal-lifetime/workspace-fenced and
preserve search, focus and scroll.

Sources supports local directories, commit-pinned repositories and registries.
Trust/disable and acquisition budgets are independent controls. Automatic
selection and new acquisition are separate preferences; new acquisition defaults
to Ask. Resume restores selection/context passively without downloads, updates,
server startup or tool replay. Unsupported protocol features are declared in MCP
Overview instead of drawn as working controls.

Application settings include **Anthropic Skills**, **Skills Directory**
(skills.sh community search), and **Official MCP Registry**. Community
skill review resolves GitHub HEAD to an exact commit before acquisition. The
Registry includes remote Streamable HTTP and version-pinned npm/PyPI stdio packages;
local packages stay unlaunched until their explicit setup and launch approval.
Unsupported transports/package requirements remain visible with a reason rather
than disappearing from search. All-source discovery interleaves source-ranked
results, preserves fuzzy API matches and displays usable results alongside partial
source failures. Results are bounded at 100 per search; the Registry reads up to
eight cursor pages. These sources do not cover every published skill or MCP server.
Built-ins are discovery presets, not permission:
they can be edited or disabled but not removed, and every acquisition still uses
the exact preview/grant flow.

Preference Save, entity Save and runtime operations have distinct transactions.
Cancel Settings does not undo a completed install/connect. Capability map removals
use explicit workspace deletion entries; Reset inherited restores application
definitions without changing them.

Agents → Tool Access groups built-ins, MCP tools and skill invocation modes.
`/skills` and `/mcps` own the per-session view and open the manual manager;
`capability_selection` in `session_agent_settings` persists
AllowedTools, DeniedTools and SkillModes; `root/<selected-agent>` overrides remain
separate. Selection cannot widen a category ceiling or create an execution grant.

Account IDs are stable; labels and provider-side OAuth account
IDs are not local identity. Removal requires confirmation and never reassigns
sessions. A missing account requires explicit selection, not silent failover.
OAuth refreshes are serialized per account and rotated tokens are persisted
before use. Model discovery, if offered in an agent/model picker, is scoped to
the selected account; stale auth and model results must not cross account
boundaries. Credentials remain application-only and do not enter workspace or
session data. Older or disconnected session history remains readable and asks
for an explicit account before sending another turn. A New Session action without
an account presents the explicit setup guidance described above. There is no automatic legacy credential
migration path; existing local credentials must be explicitly transferred or
re-entered.

The `/settings` session deck shows only configured account labels, without
provider-template groups or template names. Changing accounts clears the old
model choice. Model discovery resolves the selected account's endpoint and
protocol configuration, and its result belongs to the
requesting session deck and account generation even if another tab becomes
active. Changing account credentials or connection configuration invalidates that
account's cached models. Connection configuration remains application-owned.

### Server Storage

Accounts -> Edit account -> Protocol options exposes **Keep chats at the provider** for
protocols that support storage. On OpenAI Responses, On (including its default)
requests stored response IDs and exact-prefix delta uploads: the first request
sends the complete context, then compatible requests upload only new messages
and tool results. Each account owns its protocol policy directly. This control
cannot grant a capability the endpoint does not implement. If a gateway returns
`store:false` or omits every response ID, Crude keeps full local context, uses
full uploads and reports the reason in both the session log and a transient UI
notice.
Changing model/account/protocol or context starts a new chain rather than
guessing that another server context is equivalent.

A gateway can also accept the stored response ID, answer with success and drop
the conversation behind it. Then the model sees only the newest tool result.
Crude therefore sends whole conversations until a reply proves the connection.
It holds the first delta reply until its usage arrives. A reply that knows the
conversation reads at least as much input as the reply before it. A smaller
report means that the conversation is lost: Crude discards that reply before a
person sees it or a tool runs, sends the whole conversation, and does so for
that account and model for seven days. A proven connection is also remembered
for seven days and its replies are not held. Crude still checks them: if the
service starts to drop conversations, the next request is whole. A service
that reports no usage always gets whole conversations.

Responses protocol options also expose **Send refused images again**. It is
On by default and configurable on each account. Crude first uses the documented
stored-response delta. If the endpoint returns an exact pre-output invalid
Base64 `image_url` rejection while Crude's inherited local image is valid, the
safeguard retries once with the complete authoritative context. That exact
endpoint/account/model/request scope is remembered in `model-catalog.db` for
seven days, so later inline-image continuations avoid a request already proven
broken. Other connections still use deltas normally. Off disables both the
recovery and the learned full-upload route; it does not alter
**Keep chats at the provider**.

Off or **Zero data retention** keeps full uploads and never silently opts into
retention. Disabled continuation logs `disabled`, does not retain new response
references, and never treats `store:false` or a missing response ID as evidence
that the endpoint lacks delta support. The endpoint-limitation notice is emitted
only when the request enabled continuation. Codex requires storage off.
Automatic server truncation and custom
wire-context overrides also disable exact-prefix delta reuse. The endpoint must
support Responses stored-response continuation; this HTTP mechanism is separate
from connection-local WebSocket continuation. Prompt-computation caching may
still operate during full uploads and is not the Store switch. See
[Responses delta uploads](prompt-architecture.md#responses-delta-uploads) for
expiry recovery, durable resume and safety boundaries.

### Gemini accounts

The **Google Gemini** template connects to the Gemini API
(`https://generativelanguage.googleapis.com/v1beta`) with an AI Studio key, sent
only in the `x-goog-api-key` header. Two native protocols share the key, model
list, typed decisions and error handling:

- **Gemini** (`gemini`, the template default) streams
  `models/{model}:streamGenerateContent?alt=sse`. Each model turn is stored as
  the exact ordered parts Gemini returned, so thought signatures replay at their
  original positions; only consecutive unsigned text chunks of one part merge.
  Parallel tool results go back as one user turn of `functionResponse` parts in
  call order, answering each call with the ID Gemini gave it (none when Gemini
  sent none); failed tools answer under `error`, media under `parts`.
  Gemini has no terminal event: the chunk with the finish reason closes the
  turn, and Crude reads any late usage frame until the body ends; a body that
  ends before a finish reason is an interrupted stream.
- **Gemini Interactions** (`gemini-interactions`) uses `POST /interactions`
  (pinned with `Api-Revision: 2026-05-20`) with `store: false` and the full step
  history on every request, so Google keeps no interaction state; no extra
  request field can turn storage on or point at a stored interaction. Thought
  (with its signature), output and function-call steps replay in the input
  shape; a thought without a signature is not replayed. Tool arguments stream
  as they are generated.

A model turn that cannot be replayed exactly (another protocol produced it, or
its prefix changed through compaction or a model switch) is rebuilt from the
transcript, and its first function call carries Gemini's documented
`skip_thought_signature_validator` signature. Function schemas go out as native
JSON Schema (`parametersJsonSchema`); only `const` (sent as a one-value `enum`),
`$schema` and `required` names the schema does not declare change.

The model list shows models that generate content or answer typed decisions,
with their published input and output token limits. Usage includes thought
tokens in output. Crude shows Gemini cache reads when the connection reports
them. A missing count does not mean that no tokens came from cache.

### Account usage

Open a saved account in **Settings → Accounts** to see the usage and
balances that its service reports. The [account usage reference](account-usage.md)
lists the supported connections, units and sources. A balance can be zero or
negative. A missing amount is unknown. A program can report only the cost and
tokens of its current session. These are not its account balance. Only a
ChatGPT sign-in has the ChatGPT management link and reset actions.

### ChatGPT accounts

Choose **ChatGPT**, then **Sign in with ChatGPT**. Finish in your
browser. Crude then saves the account. You do not need an API key.
**Stop sign-in** cancels the pending request. To change the sign-in, edit the
account and choose **Reconnect**, or **Disconnect** and then **Update account**.
Reconnect also saves by itself. Other changes on the page stay there until you
choose **Update account**.
Disconnect clears the saved sign-in without deleting the account or changing
which agents use it. Sign in again before you run those agents. The core holds the sign-in
and uses the Codex protocol (`codex`) on `https://chatgpt.com/backend-api/codex`.

**Speed.** The signed-in account’s model list determines which speeds a model offers. Business accounts use their own listing; the plan name alone does not grant a tier. Fast sends `priority`, Flex sends `flex`, and Ultrafast sends `ultrafast`. **Standard** sends `default`; **Model default** sends no tier and can therefore run Fast. If a listing gives no tier information, Crude uses the protocol choices. A listed model with no additional tiers offers only explicit Standard.

**Plan usage.** Open a saved, signed-in account to see the plan and the time
of the last read. Crude distinguishes Pro 100, Pro 200, Pro 500, Business,
Enterprise and other Codex plans. Each bar and percentage show how much is
**left** in that window. Check the reset time beside the 5-hour, weekly or
model-specific limit. When the account reports them, you can also see credits,
the monthly spending limit, the amount left and any workspace restriction.
**Manage in ChatGPT** asks before opening ChatGPT in your browser.

**Refresh usage** checks the saved account. Save a new sign-in or endpoint
before you refresh. A failed read keeps the last values and shows the problem
on the Plan row. A successful read updates the line of the plan too.

The core shares readings across shells and workspaces for the same saved
sign-in. Crude checks the shown accounts every five minutes. It can
check sooner at a reported reset or expiry. Opening the Errand menu checks the
other accounts too, at most two at a time. The menu reuses readings for
30 seconds. Settings reuses them for five seconds and is the only view that
requests reset offers. A known zero count needs no offer request. A reset
invalidates the reading, and a new sign-in starts with no cached data.
Painting, animation and theme changes do not check usage.

**Usage resets** shows how many are available. **Reset to use** lists the
offers by expiry and selects the first one. You can choose another. **Use
usage reset** asks you to confirm that specific reset. Cancel is the default.
Changing the selection or refreshing invalidates an earlier confirmation.
Each confirmation sends one request with a new request
ID, which the backend uses so a repeated request spends nothing. The result is
shown as **Last reset** below the reset count and in a footer notice (also when
Settings was closed meanwhile), and the usage is read again. A usage read or reset does
not wait for Settings Save and changes no setting.

The routes are the Codex client's (openai/codex `backend-client`):
`GET wham/usage`, `GET wham/rate-limit-reset-credits` and
`POST wham/rate-limit-reset-credits/consume` beside `/backend-api/codex`
(`api/codex/...` for a base outside `/backend-api`). They take no inference
slot and never retry by themselves. A failed read is shared for at least
30 seconds. HTTP 429 pauses reads for at least a minute. Server hints use
the [shared cooldown limit](run-recovery.md#shared-cooldown-contract).
These are Crude's request limits, not a published OpenAI polling allowance.
The [Codex client implementation](https://github.com/openai/codex/blob/main/codex-rs/backend-client/src/client/rate_limit_resets.rs)
is not a public API contract for third-party clients. OpenAI documents a
[separate flow for open-source clients](https://developers.openai.com/siwc/token-sharing-open-source).

### Every value is loaded and used

`app.FileConfig` names each application group of `setting.App`. A group that is
missing there is saved by its edit path and never loaded.
`TestEveryApplicationSettingSavesReopensAndGoesBack` and its workspace twin change every field of every page in
both scopes over the real wire and file, opens the page again and goes back.
`TestEverySettingSurvivesARestart` starts the core again from disk.
`TestEverySettingHasAReader` fails for a saved value that no code uses. A new
field needs no new test; if the sweep cannot find a value that it accepts, add
one to `sweepText`.

`ui.sidebar_width` applies to the left sidebars. A bar that the person drags
keeps its own width until the setting changes again. The right
[Details panel](main-view-panes.md#details-panel) stores its open state and
width in the client's tool layout, not in application or workspace settings.
Resetting the tool layout returns its width to 36 columns.

### Voice

Application Settings → **Voice** holds `voice`: the conversation engine and
turns, reading replies aloud, what agents may do with voice by themselves,
whether an agent that can hear gets the recorded turn, the spoken language,
and the account, model, voice, style and speed of the live conversation,
speech and listening. Every row starts at Automatic. The model, voice and style rows follow the chosen
account and change when it changes; choosing another account drops the old
account's rows. Voice is application-owned: Workspace Settings shows a
read-only Application only row, and the workspace edit path refuses
`voice`. Model and voice lists accept custom IDs. Speed accepts exact values within the service range. See [voice](voice.md).

### Updates

Application Settings → **General → Updates** offers Automatically, Ask first and
Off beside the existing layout, attachment and text-direction preferences. There
is no separate Updates page. The choice is application-owned and sparse;
Workspace Settings shows a read-only Application only row. General uses the
automatic preference, page reset and semantic field contracts. Its
application Reset covers both interface preferences and update policy, but not
Notifications; a workspace Reset cannot change application update policy.
Development builds never check for releases or show update prompts. See
[release updates](updates.md) for installation, restart and retention ownership.

### Network

Application Settings has a dedicated **Network** group ordered last in the rail
after AI and IDE:
**Connection**, **Proxy**, **Certificates**, and **Remote access**. A workspace can
select its own proxy. Workspace scope displays the other values read-only, never a
project-controlled trust override. Connection reuse and HTTP/2, HTTP(S)/SOCKS routing, custom roots,
exact-host leaf-certificate exceptions and mTLS identities share one transport.
Certificate validation and preferences persistence run off the UI thread; failed
saves retain the exact busy/draft owner.

**Proxy** asks for parts that people know: type, address, user name and password.
**Address** also takes a complete URL and fills the other rows. The page shows only
the rows that the choice needs. A proxy without an address is not saved, and the
page says so. A workspace starts with **Same as application** and shows which proxy
that is. **Name lookup** appears for SOCKS only; its warning stays visible while
lookups run on this computer. **Test** tries the choice before or after it is saved.
An edit removes an old result. See
[one route for each workspace](network.md#one-route-for-each-workspace).

Remote access shows the switch, **Reachable from**, the live address and device
controls. Choose **Only this computer** for loopback or **Automatic** for a
local network. Select one or more named interfaces to follow their addresses.
The first online choice supplies the pairing link. **IP version** sets the
address family for all selected adapters. Auto picks one address. Both uses
each available family on each selected adapter. **All interfaces** includes
VPNs: IPv4 binds `0.0.0.0`, IPv6 binds `::`, and Both opens separate sockets.
A preset or a custom host and port replaces the selection.
**Refresh** reads the current host adapters and devices.
**Access** shows the address and host identity. **Advanced** holds the
public address and reconnect time. **Paired devices** supports search,
details, row menus and confirmed removal. **HTTPS** shows the selected
source and browses system identities. Review the host names, issuer, dates,
key and fingerprint before choosing **Use certificate**. **PEM files** uses
the shared file picker and keeps both paths as a draft until **Use files**.
**Automatic** clears the override. Direct LAN HTTPS works without a system
store. Network → Certificates uses the same file picker for custom CA and
client identity files. Clearing a choice does not delete the file.

Remote access is separate host admission, not outbound HTTP trust. Only an
immutable authenticated LocalHost attachment may edit the web endpoint opt-in,
listen address, public URL, certificate files or retained-session grace, open a
pairing window, decide a pairing request, or confirm device revocation. Workspace scope and remote/direct attachments remain
read-only even if named Local. A valid preference change prepares listeners before config persistence
and publishes admission only after durability. Administrative result generations
preserve scalar drafts and fence replacement/closed forms. A pairing window
admits one device, and only after the owner sees the same four pictures on both screens and
the host accepts. Paired devices are stored by public identity on the host and
revocation closes active device sessions. See
[browser shell](browser-shell.md#pairing). The Remote rail
owns shell-local connection metadata and credential storage, not this form. See
[remote access](network.md#remote-core-access).

See [network transport](network.md) for
defaults, supported protocols, security boundaries and explicit limitations.

### Connection Timeouts

Application Settings -> Accounts -> Edit -> Advanced includes **Timeouts and retries**.
There is no template inheritance or Override dialer switch. Unset values use the
shared transport defaults; explicit values belong only to that account.

| Control | Default | Enforced scope |
|---------|---------|----------------|
| Longest request | Unlimited | Entire chat request, including upload, streaming, retries and retry waits |
| Stop connecting after | As in Connection | An explicit provider value bounds its TCP connection and TLS handshake; unset inherits separate Network budgets |
| First reply within | 60 seconds | Silence before positive byte progress in each upload/header/download phase |
| Then wait at least | 45 seconds | Lower bound on adaptive silence after bytes start moving |
| Then wait at most | 300 seconds | Upper bound on adaptive silence after bytes start moving |
| Tries per request | 6 | Total tries, including the first, before accepted model output |
| Longest pause | 30 seconds | Local exponential retry cap; all cooldowns including server hints have an absolute five-minute ceiling |

Progress limits must satisfy **minimum <= initial <= maximum**. Invalid
combinations stay in the editor with field errors and cannot be saved. The
watchdog resets only on positive byte progress; a slow moving stream can exceed
the initial timeout without being terminated. Raising only **Longest request** does
not increase the progress watchdog. Unlimited disables the overall chat deadline,
not progress detection. For a model that stays silent for five minutes, set both
**First reply within** and **Then wait at least** to 300 seconds, with **Then
wait at most** at least 300 seconds.

Request deadlines apply to streaming and non-streaming calls even when their
caller has a deadline; the earlier deadline always wins. Model discovery honors
a configured **Longest request** and uses a 30-second fallback when it is Unlimited.
Saved transport edits reach later turns and new auxiliary clients; requests
already in flight retain the values captured when their client was constructed.
Request-attempt exhaustion does not permanently end an unfinished agent task;
the [run supervisor](run-recovery.md) recovers transient conditions or waits for
actionable configuration repair. The retry ceiling is separate from the progress
watchdog and from reviewer/background-job attempt budgets.
The fields persist under the account's `connection.dialer` in `config.json`: `request_timeout_seconds`,
`connect_timeout_seconds`, `progress_startup_timeout_seconds`,
`progress_timeout_floor_seconds`, `progress_timeout_ceiling_seconds`,
`max_attempts`, and `max_backoff_seconds`. An omitted/zero field uses its built-in
default; zero **Longest request** means Unlimited.

### Agents Catalog

Application Settings has one **Agents** catalog for the agents that do the user's
work: Main Agent, Researcher, Crafter and reusable named agents. Errand, Memory
Agent and Auto Review Agent work for Crude. Each has its own page in the AI group
(**Errand**, **Memory**, **Auto Review**) and is not in the catalog. Such a page is the
same agent editor for one fixed agent (`role_page.go`); the page's own settings
are its first tab. Links to `role/errand`, `role/memory` and `role/auto-review` open these pages. Built-in roles can
be edited and reset to shipped defaults but not removed; Main Agent stays
available as a fallback. Named agents can be added, cloned, edited, disabled,
re-enabled, reset when shipped, and removed. None of those actions cancels work
already running. Search matches names, roles, models and purposes.

Each editor uses the shared tab strip: **Model**, **Instructions**, and **Tool
Access**. Model/account selectors use configured connections and discovered
models. Named agents persist their own thinking effort, context/output caps,
modalities, sampling, instructions, file ownership, tool limits, account, model,
and availability; the role supplies unspecified values. Instructions are an
actual multiline editor, not encoded JSON. Tool access offers role defaults or
explicit checkboxes; role safety ceilings remain in force, unavailable tools
are disabled, and child reporting stays required.

Errand is the workspace helper. Its role name is its only display name;
its role ID is `errand`. It has the Main
Agent's full tool set: it can research,
install and configure workspace tools. It has no shipped allow-list, deny-list
or read-only policy. Explicit user tool choices still apply. Errand uses
the configured Auto Review or manual policy. Full Access for all chats includes
Errand ([access](session-commands.md#status-rows)).

**Instructions extend policy; they do not replace it.** `agent/prompt/` owns the
canonical model-neutral root/child policy and specialized background-job
contracts. User profile text is escaped as a lower-priority overlay; changing it
cannot remove core lifecycle/safety rules, grant tools, or select a vendor base
prompt. Memory and permission jobs keep their own no-tools contracts rather
than inheriting the coding-agent prompt. See
[model prompts and project guidance](prompt-architecture.md).

#### ChatGPT accounts set up the background agents

A ChatGPT (Codex) account brings the models that the Codex client uses for its
own background work. While Errand, Memory Agent or Auto Review Agent has no
model of its own and runs on a ChatGPT account (its own, else Errand's or Main
Agent's), it uses that model:

| Agent | Model | Codex uses it for |
|---|---|---|
| Errand | `gpt-6.1-terra` (Terra class) | memory consolidation |
| Memory Agent | follows Errand | memory consolidation |
| Auto Review Agent | `codex-auto-review` | reviewing actions before they run |

The editors name it **ChatGPT default**. A model the user
chooses always wins, and agents that do their own coding (Main Agent,
Researcher, Crafter) keep their models. When the account's model list is loaded
and does not offer the model (some plans do not), the ordinary inheritance
applies. Nothing is saved: the choice follows the account live, and first
setup stops after the Main Agent model. Turning Auto Review on stays the
user's choice. `provider.CodexAutoReviewModel` and
`provider.CodexBackgroundModel` hold the IDs; `TestCodexRoleModelsAreCurrent`
reads the current Codex sources (the approval review model and the newest
listed Terra model) and fails when OpenAI changes them.

Memory Agent uses no tools. Its account and model follow Errand unless the
user chooses an override. Session Settings shows the session's effective
Errand connection in both the Memory Agent row and its editor. Changing only
Thinking or Speed keeps that connection live. **Settings → Memory** has the recall
budget and extraction cadence on **Memories**, and the agent on **Model** and
**Instructions**. Disabling Memory Agent
stops its automatic jobs and recall without deleting stored memories.

**Memory → Model** sets the account and model that write, tidy and
choose memories. For each message Crude sends the list of memory titles and the
message to that model, and adds the memories that it names. A quick model is enough.
Under **Advanced**, **Memory recall** sets how memories follow an agent's work
(**Follow the agent's work**, **Choose again after**) and can give the choice its
own **Recall account**, **Recall model** and **Model type**. Empty follows the
Memory Agent. The account and model settings need your choice: an agent cannot
change where saved memories are sent. See
[choosing memories](adaptive-context.md#memory-jobs-and-shutdown).

**Model type** of the Auto Review Agent is **Automatic** (default), **Chat** or **Decision**. A decision model
answers typed questions with probabilities; a chat model replies in text.
Automatic uses the account's model list when its API marks decision models
(Ollama's `decision` capability), so an account made from the Ollama Cloud or
Ollama Local template needs no other setup. Every other model, and every API
whose list cannot mark one (OpenAI-compatible lists), uses chat with no extra
request; choose **Decision** for such a decision model. The model list marks
decision models with *decision model*. The protocol owns the decision path and
wire format (`provider.DecisionCodec`): Ollama serves System One at
`/v1/systemone` beside its native `/api` root (questions and answers keyed by
slot, `noul` probabilities), the Gemini API serves the Gemini Decisions API at
`decisions` under `/v1beta` (the same slot-keyed questions and answers, with a
shared `input` part list; list entries that support `createDecision`, such as
`gemini-decision-1`, are marked decision models), and OpenAI-compatible APIs use
the OpenAI Decisions API at `decisions` under their API base (shared `input`, named
`predicate` and `choice` questions, an `answers` array; OpenAI serves it with
`gpt-6-luna`). Protocols with no decision endpoint refuse Decision. Auto Review never falls back from one type to
the other when a request fails.

Auto Review Agent is a separate no-tools built-in. Its model options, enable
switch, restrictions, and policy live on the Model / Instructions / Review tabs
of **Settings → Auto Review**. Its account and model follow
Errand's configured workspace connection unless the user chooses an override.
On a ChatGPT account it uses Codex's review model. It never uses session
overrides or the Main Agent's model as a reviewer. Restrictions
can only narrow approvals and are limited to 1,024 bytes. Turning Auto Review on
is a separate choice. A tool confirmation offers an `Auto Review…` choice while the
agent is off; it opens this page instead of answering the request,
so the user turns on automatic review without hunting through Settings. It is
not YOLO: a block or an unsure answer never runs the action. Resetting the Auto Review page resets both the reviewer and its policy. Hard constraints are stated beside
the controls they constrain and in this reference; they are not exposed as
editable controls.
Configured restrictions also apply to native model-command aliases and cannot
be bypassed by a model-supplied delegation allow list.

Valid edits to an existing agent apply automatically. **Add agent** creates a
new named profile after validation. Closing an unfinished item editor asks first. Named profiles
round-trip through `setting.AgentProfile` and session configuration; the
orchestrator advertises their names/purposes, and delegation resolves their
role, model/account, instructions and restrictions.

The launch tool exposes `profile` as the exact reusable child-profile selector,
separate from the allocated personal name. Unknown/disabled profiles and category
mismatches fail explicitly before launch; root-only/background profiles are not
advertised as child choices. Profile-owned path lists are copied and rooted to
the workspace without mutating the settings catalog.

The existing Model dropdown remains the selector. Discovery refreshes both its
retained items and open-list geometry, so the first response paints every visible
row without reopening or moving the pointer. Discovered capabilities fill
inherited values, including an already-selected model, without replacing saved
or in-progress manual overrides. Use sub-agents remains a separate delegation
toggle in Main Agent and `/settings`; Main Agent has no redundant availability
toggle. The Instructions tab accepts native multiline edits for every built-in
role, including Memory.

#### Worktree cleanup

There is no worktree cleanup setting. A parent receives one short disposition
reminder when a child that ran in its own worktree stops; nothing repeats per turn
or per request. The earlier `agents.execution_hygiene` threshold settings were
removed with the per-request inventory reminder they controlled. A stored value
under that key is ignored. See
[managed executions](managed-executions.md#parent-ownership-and-workspace-hygiene).

Breadcrumb labels are individual navigation targets; separators are not.
Agents and Accounts return through the normal back/discard policy.
Session Settings and its role labels navigate to the corresponding level and
retain staged role edits. Their appearance and the Model / Instructions / Tool
Access tab layout are unchanged.

The shared tab or window **×**, bottom-panel Close, and **Ctrl+W** close the
specific page, regardless of its detail depth. Back and Esc navigate within it.
Closing a page waits for a valid preference write, without asking how to
save it. If an item editor contains uncommitted changes, closing asks about
that editor only. A changed or replaced editor invalidates its decision. Back
and Esc leave a detail without reverting preferences that already applied.

The shell sends choices immediately and typed values after a short pause. It
validates values first and keeps invalid text on its page with a correction
message. A confirmed write advances the page baseline without rebuilding its
controls. If the confirmed write cannot be refreshed, the page settles and
reports the refresh problem. Only the settings topic owns the live shell
projection. A failed write keeps the edited value and explains the failure.

The agent header and **Agent Controls** in the palette change the selected
agent, not application or workspace defaults. Choosing a different account
opens its searchable model list. No change is saved until a model is chosen.
Use **Enter model ID…** for an unlisted model. **Use default connection**
clears both account and model overrides. **Default** clears only the effort
choice. Root choices use the same session overrides as `/settings`. A running
child changes its own connection at the next request, not the parent's.
A completed child keeps its producing identity.

**Persistent** is a [session choice](session-commands.md#persistent-mode-persistent)
for the main agent, not a permission mode. It preserves the ordinary effort.

**Manual** asks the user when approval is required. **Auto Review** uses the
configured reviewer, restrictions and limits. **Full Access** requires the
standard warning confirmation from the header. `/yolo` asks in the session deck.
Both bypass ordinary approval only. These are
live choices for the whole session tree. They do not change another session.
**Use workspace setting** clears the session review choice. Turning off
`/yolo` restores the previous review choice. The Manual or Auto Review choice
is saved with the conversation, so a restart of Crude, such as an update
restart, keeps it (`TestSessionReviewChoiceSurvivesResume`). Full Access is
never saved: after a restart the session uses its review choice again.

The `/settings` root form offers **Default agent** for this session: built-in
roles and enabled named agents (but not background-only Memory Agent). Choosing
the shared navigation row opens the same filtered picker page as Account and
Model, with the shared navigation chevron, breadcrumb, and Back/Esc behavior;
it is not an inline dropdown. Selection updates the root model/account
immediately. Save persists the session-only identity. Selecting it does not copy
or pin its account/model; only explicitly edited role fields override its live
definition. Prior turns retain their original identity.
Root overrides remain separate for each choice; switching back to Main Agent
restores its settings. A disabled/removed selected profile reports an error and
cannot start another turn until replaced; it never silently falls back. Session
reset returns to Main Agent. Save as Workspace requires Main Agent because the
root selection is session-only.

Each admitted turn also snapshots the resolved provider, account, and model IDs from
the exact backend request. That identity is stored on every assistant,
thinking, and tool display snapshot and restored unchanged on resume. Session
settings choose only later turns; changing a model never relabels prior chat
rows. Rows from legacy sessions that predate attribution use the session's
current model as an explicit display fallback only.

**Model modalities are request contracts.** Image, PDF, audio, and video
toggles publish the complete per-role capability snapshot used by `read_file`
and by requests that replay earlier attachments. Turning all four off
selects text only. An unset selection is not the same as turning them off.
When Errand writes a checkpoint, its own selection applies to the summary
request, not to the main agent's retained files.
When a supported binary is read, its bytes are attached to that tool result in
the same agent turn; success never means "queued for a later prompt." The wire
encoder maps the neutral attachment to the resolved protocol: OpenAI-compatible
`image_url`, `file`, `input_audio`, or `video_url`; Responses/Codex
`input_image`, `input_file` or `input_audio` with a data URL for
WAV, MP3, M4A, Ogg and WebM; Responses `input_video_reference` with client-side
[`video_read`](https://developers.openai.com/api/docs/guides/tools-video-understanding); Anthropic `image` or `document`; Gemini
`inlineData` parts (inside `functionResponse.parts` for tool results);
Gemini Interactions `image`, `audio`, `video` or `document` content; and Ollama
`images`. Responses tool attachments that require user content follow all sibling
outputs as attributed evidence. Client reads use only bytes in the active
request, identified by SHA-256, never model-provided paths. Install FFmpeg and
ffprobe on the core host for metadata, cropped frames and soundtrack intervals.
Each read is limited to 120 seconds, 120 frames, 24 megapixels and 24 MiB of
encoded frames. Client reads do not upload the original to the Files API.
Account model lists can supply input and tool capabilities. Explicit
account evidence takes precedence over public model cards in the picker.
For a bare model ID shared by resellers, models.dev's OpenRouter section
can identify a unique publisher. Prefer that publisher's own input and
tool declarations when present, without changing price or window selection.
The picker also excludes inputs the selected protocol cannot carry or the
connection has rejected. A local preview or a separate hosted app does
not add native video support. This does not change saved role overrides.

Crude applies an account's explicit input exclusions when replaying
media, including Ollama's vision capability from `/api/tags`. On a direct
Codex sign-in, Crude can also check image and audio support on the first
media request. The model catalog retains listing evidence for six hours.
A missing declaration is unknown. A failed lookup does not stop the turn.
Changing accounts never reuses another account's
verdict. Switching back to a compatible model restores the original media
from the retained context without another file read.

If a gateway explicitly rejects the native video tool, reference or a
specific image, PDF, audio or video input type, Crude retries with a labeled projection of the retained bytes before
any model output. It does not rerun the tool or reopen the file. The model
catalog remembers the rejected feature for seven days on that route, account
and model. A video rejection does not turn off audio or change model settings.
With video and image inputs enabled, an interactive agent can still request
metadata, cropped frames at up to 120 fps, and supported audio intervals from
the original local recording. This includes intervals outside the preview.
Crude offers `video_read` as an ordinary function only on requests with
eligible retained video, and only if the name is free. The local decoder
uses the same limits as native reads. The function is not a native provider
tool. An attachment notice distinguishes local reads, preview only and
missing frames. A cached rejection still permits local reads.

**Codex Video Understanding.** With a direct **Sign in with ChatGPT**
connection, ask Crude to use *hosted Codex Video Understanding* on an MP4
or WebM. A normal `read_file` checks the account's apps when the recording
is available. A model name or subscription tier does not prove access.
Enable video, images and audio: even a silent frame request can upload
the whole recording, including sound. Local reads remain the default.

Choose **Upload to OpenAI** to allow one recording for the current turn.
OpenAI may retain the file. **Keep local** refuses that upload, not the
preview frames or audio already sent to the model. Auto Review and YOLO
cannot approve the upload. A proxy cannot borrow a ChatGPT sign-in.
See [Codex video delivery](codex-tools.md#codex-video-delivery).

For audio and video without a native route, Crude can generate
an explicitly labeled six-second preview with FFmpeg on the core host.
The video preview scans small frames every 20 ms, reports the largest
changes and selects up to 12 timed thumbnails for the contact sheet.
The scan samples the recording; it cannot rule out a brief change or
recover frames the source did not capture. With video and
audio enabled, the preview can include the matching soundtrack if the
connection accepts WAV audio. `read_file` with
`media_preview: true` also works for text-only routes and reports measurements,
not speech or a description of a scene. `start_ms` selects the interval.
The decoder receives bounded input through a pipe, with no network or file
protocol and no shell command. Raw media from MCP stays native-only.
Unsupported combinations, symlinks and oversize inputs fail
before a provider request with an explicit reason. Binary edit/write operations
remain forbidden regardless of read capability.

**Agents have persistent personal identities.** Root sessions receive names such
as Jeff, Tom, and Jake. Child identities include their parent: `Tom sub Jeff`.
Task/profile hints supplied to the delegation tool do not replace these names.
An app-wide transactional counter in `agent-names.db` allocates identities across
workspaces and processes. The catalog contains 544 given names and 528 surnames.
After the given names, meaningful full names such as `Jeff Anderson` extend the
namespace to 287,776 identities before compound family names are needed.
Arbitrary-precision surname tiers continue without numeric suffixes.
Names are retained in session metadata, tabs, agent lists, reports, and history;
resuming a named session does not allocate another name. Unnamed sessions obtain
their identity before becoming live. The guarantee assumes the allocator database
is retained, just as session identity assumes its session database is retained.

**Multi-agent mode is a live capability, not a startup-only setting.** A fresh
session creates no runner until its first permitted launch. The session owns the
runner; initialization binds its event sender and parent identity before any
child starts. Changing the switch does not replace that owner. Disabling blocks
new launches immediately, including calls from a model response already in
flight, while retaining running children, cancellation controls, and review
history. Already-running children finish normally unless explicitly cancelled.
The next parent model request receives a context-only settings notice, separate
from child failures; a refused stale launch returns `disabled_by_user` with
`user_disabled_multi_agent`, not an execution error. Re-enabling restores launch
tools on the next model request, including within an active turn. Toggling alone
does not start an idle model request. Persisted child history may instantiate a
runner on resume for review; this does not enable new launches.

**Sub-agents at once is a ceiling, not a queue.** Main Agent settings
(Application or Workspace) hold **Sub-agents at once** (`max_sub_agents`;
Auto = 4, maximum 32). A session may override it in Session Settings; the
override is persisted with the session (`max_sub_agents`) and, like every
session field, also settable through the control API. Changes apply live to the
session's runner: lowering the limit never cancels running children, it only
refuses new launches until enough finish. A refused launch names the running
children and the remedy (`agent_wait` / `agent_control`). Resetting the
workspace/app field to Auto restores the default, not the last explicit value.
Sub-agents start minimized in the shell; see
[main view panes](main-view-panes.md#new-chats-open-a-tab-immediately).

**Messages during work is one choice for every agent** (Main Agent,
`agents.work_messages`; Auto is stored as absent). **Auto** gives the `reply` tool
to the models that hide the text between their tool calls. **On** gives it to
every agent, for a new model that Crude does not know yet. **Off** removes it.
Running agents follow a change at their next request. See
[prompt architecture](prompt-architecture.md).

**One command shell runs every agent's commands.** Main Agent settings hold
**Command shell** (`agents.shell`): Auto (shown with the shell it resolves to)
or a shell detected on the core's machine. Auto is stored as absent. On
Windows it prefers Git Bash, then PowerShell 7, Windows PowerShell, and
Command Prompt. Select one of the installed shells to override Auto. A choice
from another machine stays
selected as `name (not installed)`. Role pages and Terminal settings do not
change it; terminals keep their own shell. See
[background commands](background-commands.md).

**Auto Review is on when Errand has a model of its own**: a chosen one, or the
background model of a ChatGPT account (`setting.ErrandReady`). The choice stays
absent in the file until a person turns it on or off, and an explicit Off
stays. Without an Errand model it is off; a Main Agent model alone never starts
it. Errand suggestions keep their own consent for each workspace, because they
send code while a person types.
Auto Review Agent can use Errand's configured workspace account and model.
Changing that binding is human-only. With no valid connection, the reviewer
cannot approve the request. Its Review tab owns thinking effort, response
format, denial handling, per-attempt timeout, initial and retry token budgets,
retry count/growth, and input bytes. There is no lifetime/per-turn review-count
cap. **Settings → Command Safety**
owns command severity and confirmation. Hard blocks, human-only permanent
grants, and uncertainty fallback remain enforced independently and are
described beside the relevant controls.
Application/workspace settings propagate live to existing sessions. The root
agent reviews eligible operations only when
a permission prompt would otherwise be required and YOLO is off. Children keep
their existing capability policies; this setting does not loosen those policies.

The session identifies the workspace Errand to the reviewer by role, never by
its display name or tool arguments. A background investigation need not have
a recent human message. Tool discovery, version checks and non-secret setup
probes are ordinary work. An automatic notice does not authorize a fix.

The reviewer sees the exact action and arguments, the command checker's
finding, the OS, shell and workspace path, the user's latest requests (up to
64 and 24 KB in total, so short replies such as "ok" do not push an earlier
permission out), the user's answers to this session's permission prompts
(allowed, always allowed or denied, latest 32) and the agent's latest 12 tool
calls (each clipped at both ends). The requests and answers show explicit
orders, standing permissions and limits: after you allow a `git push`, a
repeat of that push is authorized, and a denied action stays a limit. The tool
calls show where the agent's work is going, so the reviewer can catch an
action that drifted from the task deep in a long run. Answers last as long as
the session's "Always allow" answers. It does not get assistant text, tool
results, or a fresh read of files or environment variables, so neither the
agent nor a file it read can argue for an action. The chosen
provider receives this input. Crude replaces saved account credentials in
context excerpts and skips remote review if the action contains a saved
credential. The exact action is never cut to fit the input limit.

**The policy rates risk and authorization.** Crude's reviewer prompt uses the
method of the Codex approval reviewer: rate the risk of the exact action (low,
medium, high, critical), rate how far the user's requests authorize it (high,
medium, low, unknown), then derive the outcome. Low and medium risk run unless
they break a limit the user stated. High risk runs when the user authorized it
and it is narrowly scoped. Critical risk runs only on the user's explicit
order. An explicit order or standing permission is never blocked only because
it is risky.

**Ask me is the default** for both **When it blocks** and **When unsure**.
Absent or invalid choices ask the user. An explicit **Tell the agent** still
applies to the selected outcome: Crude rejects the operation and sends the
reason to the agent. The third consecutive block or twentieth block since
the user's last answer asks the user. An answer starts a new count.
**When unsure** covers low confidence and technical failures. Neither
outcome grants permission. An unconfigured reviewer leaves the decision
to the user.

When Auto Review leaves a request to the user, the prompt says why in its
**Auto Review** line: the agent kept running into blocks (with the last reason),
it recommends not running the action, it was not sure, it did not give a valid
answer, it has no model, or the request was outside the limits above. When the Auto Review settings change while requests wait—for
example the user turns it on from the `Auto Review…` choice—each waiting
request is reviewed again; a request it decides closes without an answer from
the user, and an answer the user gives first always wins. Other settings
changes do not trigger a review.

A decision model chooses whether to allow or block the action. Allow needs the
configured **How sure it must be** (80% by default in its Review tab); a less
certain result follows **When unsure**, and a confident block follows **When it
blocks**.
Thinking effort, response format and token budgets apply only
to chat models; timeout and retries apply to both.

A chat reviewer answers `{"risk_level", "user_authorization", "outcome",
"rationale"}`; `outcome` is `allow` or `deny`, and the parser takes the one JSON
object even inside a sentence or fence. An `allow` grants only this call. **When
unsure** also controls structural ineligibility and exhausted technical
recovery: Tell the agent rejects the exact operation so the agent continues
without widening authority, Ask me pauses for a person. Valid `allow` and
`deny` decisions are never retried. Timeout, truncation,
transport failure, unsupported
automatic structured output, and malformed output consume only the configured
technical retries. Each retry gets a fresh configured timeout and its output
budget follows the persisted fixed / 2x / 4x strategy up to the persisted
ceiling. Stale settings and turn cancellation always abandon the result. No
reviewer result creates an “Always allow” grant, and no unresolved mode can turn
failure or uncertainty into approval. Hard command blocks apply to synchronous
and asynchronous execution before review.

**Always allow** on a command prompt approves that command for the rest of the
session, in the same command shell program and working directory. Crude reads the line
with the bash parser and records each simple command that needs approval—its
program, arguments, redirects and here-document body—together with the line's
`cd`/`pushd`/`popd` commands, declarations and assignments. A later line runs
without a prompt when each of its commands is approved or safe, so approving
`cd repo && pyright --outputjson > out.json` also covers that command followed
by `| tail -5`, but not other arguments, another output file, another
directory, another shell (the command shell can change in Settings at any
time), or another script for the same interpreter. A line
whose risk comes from the whole line (a pipe into a shell, a configuration
write, a credential read, an obfuscated or unreadable command, a rule that
names the whole line) and every cmd or PowerShell line is approved only as that
exact text. Keystrokes sent to a running program are approved only as that
exact input to that process. Approvals live in memory and end with the session.

The command syntax is the syntax of the configured agent command shell for
each call, never the host OS: Git Bash on Windows reads a backslash as an
escape, as bash does, while cmd and PowerShell read it as a path separator.
A line the parser rejects always needs approval, whatever the confirmation
threshold, because the shell may still run the lines before the error.
Unknown-command, local-script and configured rules rate each command of a line;
a rule may also name the whole line. The checker reads the inner command in
supported launcher forms, such as `bash -c` and `wsl --`. It distinguishes
routine reads from known side effects and names the script or program when it
cannot check what the code does. Tools with many subcommands (Git, npm, pip,
Go, Cargo) list the subcommands they know; an unknown subcommand, alias or
plugin needs review, and publishing, history rewrites and settings outside the
project are never read-only. Reading a known credential store (SSH keys, Git,
cloud and registry credentials, private key files, Crude's and Codex's account
files) needs review even when the program only reads. Every check uses its
own working state, so agents can check commands at the same time. This check
is not a sandbox.

System-path classification protects the filesystem root itself and descendants
of named system directories such as `/etc` and `/usr`. An absolute path under
`/tmp` or a user's project is not a system path merely because it begins with
`/`; normal command classification and approval rules still apply.

Defaults: ask the user about denied and unresolved reviews, low thinking effort,
automatic response format, 15 seconds per
attempt, 256 initial output tokens, three total attempts, 4x retry growth, a
1,024-token retry ceiling and a 64 KiB complete-argument default (configurable
from 64 KiB to 1 MiB). Arguments are never truncated. Every exact non-hard-blocked
operation remains eligible for the whole turn, including unknown, network,
destructive and shell-composed commands; immutable hard blocks still run first,
while payloads with saved account credentials and oversized payloads stay local and fail closed. Roots and
children have independent reviewer instances. YOLO
bypasses review and confirmation for one owning session's complete agent tree;
another root/session keeps its own policy.
Each value is persisted and configurable within enforced bounds. Auto response
format uses the protocol's native schema on OpenAI Chat, Responses and
ChatGPT Codex. Other chat protocols and subsequent Auto attempts use the
prompt contract. Explicit JSON formats fail closed on incompatible protocols.
ChatGPT requires streaming and sets its own output-token limit. Crude reads
the completed response even when the server omits the stream media type.
An output item or delta alone never grants permission. Impossible combinations, such as
a growing retry budget whose ceiling is not above its initial value, stay in the
editor with a clear error. The chat verdict is capped at 16 KiB. The wire
body, including repeated events and encrypted reasoning, is capped at 1 MiB. Extra
restrictions are limited to 1,024 bytes. Usage is recorded per actual attempt as
`permission_review`, contributing to cost totals without replacing the root's
context measurement. Approved/denied tool rows carry a persisted reviewer label,
distinct from human permission tags. Choose a fast, inexpensive
instruction-following model; model judgment remains fallible, so keep
high-impact operations on the human path.

**Workspace root is execution truth.** Every workspace-created or resumed
backend session is bound to that workspace's `RootPath`. Relative file, glob,
grep, directory, synchronous command, async command, main-agent prompt, and
subagent prompt paths resolve against the bound root. Switching projects changes
only the shell attachment; retained old-project sessions continue for peers. New
sessions cannot inherit the process startup directory.

**Session operations are explicitly addressed.** Workspace creation/opening,
orchestrator startup, backend lookup and hydration name the session rather than
reading a globally selected one. The TUI owns its selected session, model display
alias and focus stack. Opening an already-live session reuses its runtime and
does not replay provider work. Normal CLI startup always attaches to the user core through `ConnectCore` and
`core/shellport/remote`; shell exit detaches rather than closing sessions. Remaining
release gates are in [core and shell separation](../plans/core-shell-separation.md).

Agent tab selection/visibility, focus and reasoning geometry are shell-local.
Core actors own semantic ingress, decisions and usage. Remote settings, sessions,
status and LSP are detached replicas installed only on Update; account reads are
redacted and unchanged stored-secret markers mean Keep, never credential replay.
Application defaults are republished to retained workspaces after core commit.
Connected preference forms retain their original draft values only to identify
which fields were edited. They require no configuration revision. Untouched
stored-secret markers mean Keep. Sparse workspace saves serialize with the
existing settings lane and publish
live session/LSP projections only on the core actor after off-actor persistence.

Preference Save, section/session Reset, Save as Workspace, theme/autosave and
session shortcuts await the typed durable result. There is no fire-and-forget
settings writer reporting admission as Save. Connected startup admits `--account`, `--model`,
`--provider`, `--key` and `--system` through immutable write-only invocation
selection on session create/open. All explicit selectors refuse already-live
sessions. Keys use ephemeral accounts, never application persistence; `--system`
adds profile instructions, not canonical policy replacement. Prefer configured
Accounts over keys in shell arguments. See [core client protocol](core-client-protocol.md).

Session form saves capture an exact backend operation and detached form on the
owner thread, run persistence off-thread, then install a revisioned snapshot on
the owner thread. Background work never reads mutable workspace session maps or
writes the frontend settings projection. The session lifetime fence rejects work
after closing begins and joins already-admitted saves before database teardown.
Snapshot revisions are process-local and meaningful only with the exact session
object and workspace generation. Connected saves additionally use typed core requests and durable mutation receipts;
the local snapshot revision alone is not a remote receipt.

The palette's sub-agents toggle is a single-field operation on the captured
session's current delegation policy. It does not replay the last session settings, role
overrides, root choice, model/account pins or tool restrictions. Repeating the
same prepared operation returns its prior result instead of toggling again;
late/out-of-order completions cannot replace another owner or newer projection.

Saves store only explicitly edited leaves, even when equal to the parent. The
stored overlay is loaded as is. **Reset section** returns that category to full
inheritance. New format alignment is manual outside product code, never an
automatic migration or guessed configuration repair.

Each preference page has exactly one reset, owned by `tui/screens/settingspages/page_reset.go`:
**Use Application settings** in Workspace scope (removes the page's stored
workspace leaves) and **Restore defaults** in Application scope. A reset removes
only the paths that page owns, with the agent of an Errand, Memory or Auto Review
page; pages sharing a stored section (Agents, Errand and Compaction, Command
Safety and Auto Review, Code Intelligence, Errand and Language Servers, Skills and
MCP) never clear each other. Collection pages (Accounts,
Agents in Application scope, Skills, MCP, Sources, Language Servers) and Network
have no page reset; their items are reset or removed individually. A reset
clears the page's staged model, so a reverted value cannot be saved back.

Editors have **Save** and **Back**. Back, Esc, x and Close discard unsaved
editor changes without a prompt; navigating to another page from an unsaved
editor still asks. Save keeps the window open, and an agent's settings control
cannot close the window over unsaved edits.

The selected account's `connection` supplies endpoint, authentication mode,
wire protocol, headers, request options and transport budgets directly. Embedded
presets only seed new drafts; editing them is not a runtime inheritance path.
The agent selects its Account and Model separately. There is no global active
provider selector, persisted Providers catalog, or compatibility reader.

`workspace.LoadAppSettings()` returns the **effective** snapshot (app +
workspace). Application defaults alone are `AppDefaults()`.


#### Pictures in a request

A conversation sends all its pictures again on every turn. One picture over a
provider's limit would therefore stop every later turn. `agent/provider`
(`picture_fit.go`, `pictures.go`) makes the pictures of the outgoing request
fit. The conversation keeps the original bytes, and nobody has to resize a
file.

| Provider | Published limit that Crude keeps |
|---|---|
| Claude, on any wire | [3000 px per side, 10 MB of base64, 600 pictures](https://platform.claude.com/docs/en/build-with-claude/vision). The API takes 8000 px in a request with up to 20 pictures. Crude uses the lower number from the first picture on, so an earlier turn never changes and its prompt cache stays valid. |
| OpenAI wires | [30,000 patches of 32 px and 1500 pictures](https://developers.openai.com/api/docs/guides/images-vision) |
| Gemini wires | [3600 pictures](https://ai.google.dev/gemini-api/docs/image-understanding) |

- **Size.** A larger picture is scaled and keeps its proportions. It stays PNG
  unless its bytes are over the limit; then it becomes a JPEG. A photo that a
  camera stored sideways is turned upright.
- **Long screenshots.** A picture more than three times as long as it is wide,
  and over the limit, is cut into at most eight sections of full width that
  overlap a little. A note numbers them for the model.
- **Format.** BMP and TIFF become PNG. HEIC, HEIF and AVIF become PNG with
  FFmpeg, unless the wire takes them. The bytes decide the format, not the
  name of the file.
- **Lower limits.** When a gateway refuses a request and states a smaller side,
  byte size or count, Crude fits the pictures to it, sends the request again
  and keeps the limit for seven days for that route, account and model.
- **Unreadable pictures.** When a refusal names one picture, or says that it
  cannot read a picture, only that one is replaced with a note. The rest of the
  turn goes on.
- **Too many pictures.** The oldest ones are replaced with a note, a fifth of
  the limit at a time, so the prefix does not change on each turn.

A picture file up to 128 MiB can be read or attached. Fitted pictures stay in a
128 MiB memory cache, so a long conversation does not scale them again.

## Who writes what

CLI `--list-sessions`, `--resume last` (or an exact ID), and `--delete-session`
resolve the selected workspace's current registry/store, never a global legacy
sessions folder. Offline deletion exclusively owns the core endpoint, refuses
active/foreign/unsafe identities, and retains the database, WAL/SHM, attachments
and registry preimage in the printed `.session-delete-*` recovery directory.
Failed registry commit restores staged files; a failed rollback keeps the recovery
copy and reports its location. Recovery is manual while the core is stopped; no
automatic format migration or silent transcript rewrite occurs.

| Action | Persistence | Must not write |
|--------|-------------|----------------|
| Application Settings → Save | scoped edits via `PreparePreferencesSave` → app-owned config transaction | `workspace.db`, API keys on agent profiles |
| Workspace Settings → Save | field-level `WorkspaceOverrides` in `workspace.db` key `workspace_settings` | `config.json`, API keys, untouched fields |
| Workspace Settings → Reset section | remove the addressed section via the same awaited scoped save | other categories, app config, unrelated draft edits |
| `/settings` dock | session agent connection/model/protocol/thinking **and multi-agent** | app/workspace IDE prefs, API keys |
| Theme cycle (`app.toggleTheme`) | application layer | workspace overlay |

Editor autosave is an application/workspace field-level setting and is **Off by
default**. Modes are After Delay (1,000 ms default, 250-60,000 ms), On Editor
Focus Change, and On Terminal Focus Loss. The last mode depends on terminal
focus reporting; Crude does not infer window blur from idle time. Workspace Off
is an explicit override of application On. The palette's Enable/Disable Auto
Save actions write only that workspace override.

**Open documents in** (`editor.markdown_view`: `preview`, `split` or
`source`) sets the initial view. Preview is the default. Markdown and Typst
are editable in Preview. Only a new or newly converted SVG opens Side by side
instead of Preview so typing reaches the source. Use the toolbar or Alt+V to
change one tab. See [file views](editor.md#markdown-typst-and-svg-files).

**Markdown headings** (`editor.markdown_headings`) changes live Markdown
without changing the file. The application and workspace dropdown offers
**Automatic** (default), **Large text** (`osc66`), **Pictures** (`graphics`) and **Normal text** (`text`). Automatic tries
OSC 66 first, then graphics. Explicit choices do not switch to a different
scaling method. **Normal text**, and a terminal that cannot show large
headings, puts the Markdown marks (`#` to `######`) before the heading. Each shell measures its own terminal.

**Document colors** (`editor.document_colors`: `theme` or `original`) chooses
how PDF pages and pictures made for white paper look on a dark theme. **Match
the theme** (default) adapts pages, drawings, plots, diagrams and Typst parts
to the theme's background and text color; photographs keep their colors. The
application and workspace scopes inherit as other editor fields do. A light
theme changes nothing. See [document colors](rich-content.md#document-colors).

**File languages** (`editor.file_languages`) is an application map from a file
key (an absolute path; Windows drive and UNC paths lowercased, forward
slashes) to one syntax choice: a catalog ID where available, a `lexer:` ID for
a lexer-only choice, or `plaintext`. A file without an entry uses the language
that its name selects. The shared language list in the editor or Files writes
one entry through the prepared settings save. **Automatic** removes it. There
is no Settings page for the map. See [file language](editor.md#file-language).

**New file encoding** (`editor.new_file_encoding`) is an application/workspace
preference for newly created unnamed files. Its UTF-8 default, explicit UTF-8
override and absence/inheritance are distinct. Other choices are UTF-8 BOM,
UTF-16 LE and UTF-16 BE. Save File can change that document's choice; changing
the preference never converts an existing file. The native field, semantic
`settings.fields`/`settings.set`/`settings.reset`, sparse save and live reset use
the same owner. See [file encoding](editor.md#file-encoding).

No autosave mode schedules, names or writes an unnamed file. The same document
becomes eligible only after its first explicit save.

All automatic modes persist the exact buffer snapshot: no formatting, import
organization, reload, cursor movement, selection change, or success toast.
Format on manual save applies only to explicit saves. Shared editor buffers own
live text and savepoint state in the retained core; the connected coordinator
retains optimistic private edits and shell-local scheduling, while core services
own revision-checked `document.save` and atomic disk commits. Ordinary connected
editors use Open/Sync/Edit/Close/Save/Format, not local source reads/watchers or
`document.snapshot_save` as text authority. Accepted unsaved text and author undo
are durable workspace state. Revision acknowledgements cannot
clear newer edits, filesystem watcher echoes are reconciled by content identity
rather than a time window, and a detected external change blocks writes until
the user compares or discards it.

Crude-owned writers share one cancellable mutation lease and editor commits
recheck before and after atomic replacement. No portable filesystem primitive
can compare-and-replace against an uncooperative external process atomically;
the final check-to-rename interval is therefore narrowed and post-verified, not
misrepresented as a universal race-free guarantee. Local History remains the
recovery boundary for external states it has observed.

Local History is an application/workspace IDE category with field-level live
inheritance. Defaults are enabled, `.gitignore` on, external capture on, 100 MB
per file, 750 ms debounce, 60 second reconciliation, 24 hourly snapshots, 30
daily snapshots, 500 total unprotected snapshots, and a 1 GiB budget. Safety
snapshots are mandatory and displayed read-only. Additional ignore patterns are
one Git-style pattern per line.

Terminal is an application/workspace IDE category with field-level live
inheritance (`TerminalSettings`, override key `terminal`), placed after
General. It holds the shell (Auto, a shell detected on the core's machine, or
Custom with a command), shell-style arguments, Login shell (Auto, On, Off),
extra environment variables, Open new terminals (Docked/Floating) and Scrollback
(1,000–10,000 lines, 10,000 default). Environment values may use VS Code's
`${env:NAME}` and `${workspaceFolder}` references, for example
`PATH=${workspaceFolder}/.venv/bin:${env:PATH}`. The workspace Errand may write
`terminal.environment` at workspace scope after the user agrees; every other
agent and every application-scope write stays human-only. A workspace may choose a different shell while still
inheriting every other terminal field. Auto order, detection and failure rules
are in [in-app terminals](in-app-terminals.md#shell-selection).

The Workspace panel's Storage page shows Local History's disk use and the command
palette provides `Create History Snapshot`, `Verify Local History`, `Prune Local
History`, and `Open Local History Folder`.

The workspace owner writes and reads only sparse `workspace_settings` overlays.
There is no `app_settings` reader; older rows are dead data.

## UI

By default the gear and **Ctrl+,** open Settings with category search in the shell sidebar
and a normal Settings tab in the main area. The palette and `settings.open`
select Application or Workspace scope. Workspace Settings requires an attached
workspace. Application Settings and setup/repair use the same page before
attachment. Session Settings stays on its session deck.

**Appearance → Layout → Open Settings in** (`ui.settings_window`) selects
**Tabs** (default) or **Window** for the next open. The window shows search
and categories on the left, Application / Workspace below search, and
the selected page on the right. Narrow windows show one side at a time.
A workspace inherits the application preference unless you change it.

The line below the Errand icon above Settings shows the lowest remaining percentage across the selected
account's reported limits. Open the icon to compare accounts in Settings
order. A filled pin marks the saved choice (`ui.usage_account`). An
outline pin lets you pin a different account. Without Nerd Font, the
menu uses **Pin** and **Unpin** instead. Removing a pin or losing that
account selects the first account in the usage list. Sign-ins without a usage
endpoint still appear as **Not reported**. No percentage means no line.
**Appearance → Bar at the right edge** (`ui.show_agent_rail`, application
only, on by default) shows the logos of the agent programs beside the main
panes, and of the accounts whose service reports a plan. A click on a program
starts an agent on it, or asks which one when several share the logo. A click on
an account shows its usage. The lower end has MCP servers, background jobs and
Notices; a click opens that page. The bar needs a window of 110 columns. Without
it the footer has the counts of these three pages.

**Appearance → Plan usage** (`ui.show_usage_ring`, application only, on by
default) shows what is left of each plan: as a line below each logo at the right
edge or, in a window without the logos, below the Errand icon. That icon
and its menu show no plan while the logos do. Off reads no usage at all: no
background reads and no reads when the Errand menu opens, which then has no
usage section. Opening a saved account and explicitly calling `accounts.usage`
are separate reads. Neither starts a polling loop.

While the Accounts page reads plan usage, every row stays visible with the
shared activity dot in front of its value. The first ChatGPT read shows Plan, Usage
limits, Credits and Usage resets as **Reading…** rows; a refresh keeps the
last values behind the dots until the new ones arrive.

The page holds its scope, inspected record, draft and controls. The sidebar is
a navigation projection, not another settings model. Settings routes, including
capability mentions and Notices, reveal the exact scope and record. See
[Settings design](settings-design.md) and [shared placement](main-view-panes.md#settings-pages).

**General → Attachments → Open attachments in** is an application/workspace
preference (`ui.attachment_open`). **Crude** (`crude`, default) opens editable
composer text in an editor tab. Images and read-only history use the native
viewer. For a file that Crude cannot show, Crude gives an error and starts no
other app; use **Open with default app** in the attachment menu. **System app**
(`system`) opens the OS-associated viewer/editor, and **File manager**
(`file-manager`) reveals the file. The preference applies to composer
chips, keyboard activation, posted/resumed chat links and prompt-history
attachments. Crude automatically selects native Kitty or Sixel graphics after
capability and cell-geometry negotiation. Kitty needs true-colour identity and
is preferred; Sixel supports Windows Terminal 1.22+ with a dithered 256-colour
palette. No graphics-protocol setting is needed. Unsupported terminals keep the low-resolution half-block
preview. Explicit context-menu destinations remain
available regardless of the preference. Captured attachments and remote files are opened as private
client-local copies, never passed to a local app as a foreign-core path. See
[attachment identity and opening](chat-activity.md#data-and-parity).

**Notifications** (IDE group, after Terminal) is an application/workspace page
for `ui.desktop_notifications`: a master **Desktop notifications** switch,
switches for **Questions and approvals**, **Work that stopped** and **Finished
work**, **Sound**, and **You are away after** (1 to 60 minutes, default 5). Every switch
is On unless stored Off. Notifications reach only an away user through the one
shell that the core elects; see [desktop notifications](desktop-notifications.md).
General and Notifications share the stored `ui` section; each page's Reset
removes only its own keys.

Session settings stay on the per-session Panel Deck (`/settings`). Titles are breadcrumbs: `Session Settings · Main Agent · Model`
for any depth. The root page is a compact agent table (model, then
account, aligned `·` columns). It lists built-in roles followed by the current
named-agent catalog in name order, including disabled profiles so their settings
remain inspectable. Adding, changing or removing a catalog profile publishes the
new catalog to existing sessions; reopening the deck shows it, including removal
of the last row. A deck already open retains its unsaved draft until closed.
Named rows and built-in rows open their own session overrides;
the default-agent picker separately selects the root profile. Enter on Account or Model opens a
filterable picker page. Filter inputs use `FilterSurface`
(`ColorPopupSubtleBg`), never the dock fill. On wide panes the forms are compact:
title + rule, one line per field, a shared value column — every
second-column value (nav columns, cycle controls, and single-line
editors such as `Summarize a chat at Auto`) paints in that one column.

On a phone, open **Menu → Session Settings** from an agent tab or use
`/settings`. The separate **Settings** destination still opens the shared
Application and Workspace navigator. Focused session settings use the whole
narrow agent pane, without replacing the session, chat or draft. Role names
sit above the model and account. A short **From** label names an inherited
source. Account, model and default-agent choices share the same picker.
Tap the filter to type. Scroll the form or results independently of the
buttons. **Apply** stages a role, **Save** saves the session, and **Cancel**
returns to the original draft. Reopening an already open panel must not
rebuild a half-edited form or replace its Cancel snapshot.

Enter **Auto** for **Summarize a chat at** to let Crude decide from cost and
capacity and prepare checkpoints in the background (see
[adaptive context handling](adaptive-context.md#when-to-compact-adaptive-policy-and-background-preparation)).
Clear the field to inherit the parent choice. If no layer sets it, Crude uses
Auto. Enter `0` to turn automatic compaction off. A saved change applies before
the next model request in the running turn. It does not start compaction by itself.
An explicit percentage is a provider-context trigger, not a local JSON-size
threshold. The effective trigger reserves the main model's response and safety
headroom; the Errand model budgets each extraction request against its own
capacity while preserving the configured reasoning effort. Each category's
explicit context window belongs to its own connection, not a global model
override. BTW and child-result notices count before the next request is admitted.
Crude extracts four plain-text continuation sections, then wraps them
deterministically. A source that fits uses the unchanged prefix; oversized
histories and individual tool outputs use chronological, attributed source
fragments read in chained parts instead of deleting history.
Provider-confirmed overflow retries only after reducing the request; extraction
limits adapt to reported usage and to context, output, body-size and
unexplained rejections, and the connection remembers them for later runs.
Checkpoints and verbatim human retention are sized for the continuation model.
A checkpoint summarizes recent tool rounds too. Each agent's **Keep older
input** setting bounds older verbatim human requests; blank (Auto) keeps them up
to the checkpoint's own size, and an explicit value is 1,000 to 200,000 estimated
tokens. Application values
flow into workspace defaults field by field, and a session inherits them unless
explicitly overridden, like its compaction threshold. The checkpoint, current runtime
handoff, tool/system envelope, and real continuation capacity remain hard bounds;
raising the preference cannot overflow them. Answered human requirements use the
same budget in their marked context-only history block. A child's latest assignment
may use all remaining continuation space rather than this recent-input cap.
Failure, truncated extraction, or cancellation installs no partial checkpoint.
Zero disables automatic compaction and overflow recovery; `/compact` uses the
same transaction.

Each agent's **Speed**, beside Account, Model and Thinking, chooses its processing
tier: the inherited connection/role, Standard, Fast, Ultrafast or Flex
(`service_tier`). Every Speed control (Application/Workspace Agents, the Auto
Review Agent, Errand suggestions and session agent settings) shows only the
speeds that the effective account's protocol can send, and updates when the
account changes; an unknown account shows every speed. Priority is the earlier
name of Fast (OpenAI renamed Priority processing to Fast mode) and is not
offered beside it; a saved Priority stays valid, sends wherever Fast does and
shows as **Priority (Fast)**. A saved speed that the account cannot send stays
visible as **(not offered)**, so a choice never changes silently. An account's
own **Speed** list uses the same names: OpenAI's `priority` and `fast`
show once as Fast, and Flex says it is slower and cheaper. OpenAI sends the tier as `service_tier` (Ultrafast only on the
Responses API); Anthropic sends Standard as `service_tier: standard_only` and Fast
as fast mode (`speed: "fast"`), and reports the served speed for pricing. Both
Gemini protocols send `standard`, `flex` or `priority` (Fast is `priority`) and
report the tier that served the request. ChatGPT accounts send Fast as
`priority` and Ultrafast as `ultrafast`, and send `default` for Standard (see
[ChatGPT accounts](#chatgpt-accounts)).
Application and workspace named profiles inherit their built-in role's tier until
explicitly set. Session agent rows inherit their workspace definition until edited;
named-agent session edits affect that profile in the current session, both when
selected as root and when used for delegation, and do not change its role or
other profiles. Root-only overrides remain separate. Picker navigation preserves
staged edits; Reset removes the exact session overrides. The Auto Review Agent
has its own independent account and speed on the application/workspace Auto
Review page. The tier applies only
where the connection's protocol offers it and is otherwise ignored, so a choice
never breaks a backend without tiers. Children use their named profile's tier
when set, otherwise their role's. `/fast`, `/ultrafast` and `/flex`
toggle that tier for the session's main agent as an ordinary explicit
session override. The focused main-agent header and composer guidance indicate
the configured next-request tier, including inherited account/role choices;
unsupported connections are labelled as such rather than presented at that
speed. Priority is shown as Fast because both names send the same speed.
The provider may still serve a different tier. Requests served at a premium tier
report their cost as unknown rather than at the standard rate. See
[session commands](session-commands.md#speed-fast-ultrafast-flex) and
[adaptive context handling](adaptive-context.md).
Leftover width is distributed as space after the label and before
inherited text (not filler periods). `·` is a column separator only.
Labels and values use `ColorFg`; inherited/meta use `ColorMuted`.
Up/Down cycle fields and the left-aligned Save/Cancel/Reset
row of the session deck; Esc closes or goes back. Agent rows keep a trailing `▸`
(`TreeCollapsed`). Never paint `❯`.

**Thinking** maps to each protocol's own control. Anthropic (API version
`2026-10-21`) sends adaptive thinking with `display: "summarized"` and
`output_config.effort` on Claude 4.6 and later, including Haiku 5.5; **None**
sends `disabled`, `between_tools` on Sonnet 5.5 and later, and the lowest effort
on models that always think (Opus 5.5 and later, Fable, Mythos). The sampling
fields (Temperature, Top P) are not sent to Anthropic, which rejects them.
Thinking blocks are replayed only while their exact prefix (system, tools and
earlier messages) is unchanged, which matches Anthropic's prefix check.

Gemini sends a thinking level: **None** is `MINIMAL` (Gemini 3 and later cannot
turn thinking off), Low, Medium and High map to their levels, and XHigh and Max
are `XHIGH`. Thought summaries are requested unless the account turns
**Show the thinking** off. Models accept different level subsets (Flash has no
`XHIGH`; newer Flash models have no `MINIMAL`; Gemma takes `MINIMAL` and `HIGH`)
and the model list does not publish them, so Crude learns from the API's own
rejection: when Gemini rejects a level, or reports that a model does not think,
the same request is re-encoded before any output with the nearest accepted level
(the lower one on a tie) or without thinking, and later requests to that
endpoint and model use what was learned for the life of the process.

Visual contracts for this window:

- Inherited top padding (`TokenSet.FormTitlePad`) so the body is not flush
  with the window title; the first form section header shares that row
  with Search
- Subsection labels indent one column from section titles (`FormIndent`)
  on both the left rail and the right-hand form
- Search magnifier is trailing (`SearchGlyphEnd` + `PromptEnd`)
- Full-height **resizable** vertical divider between rail and form (`ui.SplitDivider`)
- Every page shares the three-row header (title or breadcrumb, subtitle,
  breathing row); fields are one row and the focused field's help is wrapped
  below the body
- Group gap on the left rail (`ListItem.Spacer` between AI and IDE)
- Section gap on the right (`Form` field gap + separator rows)
- Focused form row uses one background for label and control
- The Application/Workspace background toggle shares the Save/Close footer
  row; one full-width separator is directly above the entire row
- Save/Close right-align behind the unsaved-changes status. Save is enabled
  only while work remains. The status details and close decision use the
  same preference and editor draft facts. Reset section sits just right of
  the vertical divider.
- `FieldSelect` is an overlay (z-order paint pass) with box-drawing chrome.
  Opening a dropdown does not grow form height or push later fields down;
  it flips above the field when there is no room below
- Left and right panels get an on-demand `ScrollbarControl` (`Needed()` is
  false while content fits)
- Form paint clips to the panel viewport. Scrolled fields must not overwrite
  the footer separator or Save/Close row
- Accounts is one searchable compact table with Add account/Edit/Clone/Remove.
  Errors/progress occupy its reserved status row, not the action row. Its editor
  replaces only the right pane; the frame title remains Application Settings or
  Workspace Settings, and the pane owns `Accounts ▸ Add account ▸ OpenAI` or
  `Accounts ▸ Personal` (the account's name).
- Remove, dirty editor Back/Esc, and dirty Settings close use separate stacked
  modal WindowFrames. They retain the exact parent/draft and immutable selected
  preimage; no optimistic removal or persistence before acknowledgement.
- Account authentication, connection and credentials are one entity transaction.
  Clone has no copied credentials. Changing authentication clears incompatible
  credential state; OAuth/model results remain account/generation-owned.

## LSP

Application and workspace settings share two pages. **Code Intelligence** holds
the master enable, auto-detect, start-on-open, per-feature gates (diagnostics,
completions, hover, definition, references, outline, rename and opt-in inlay hints), diagnostic display
(editor / tree / status + minimum severity) and resource limits. **Language
Tools** combines the server configurations and the installed-tool inventory.
Each tool opens a per-language editor: enable,
command, shell-style arguments, file extensions/language ID (custom servers),
project markers, environment table, and the JSON `settings`/`initializationOptions`
objects. The server list comes from the
[code-intelligence catalog](code-intelligence-catalog.md): every catalog
language that has a language server is configured on by default, using its first
catalog server. The table groups configurations with the same command and joins
them to installed artifacts only when identity evidence matches. Per-language
`Languages` entries hold only explicit choices: an
entry without a command follows the catalog, a command that matches another
catalog server of the language selects that server and its defaults, and any
other command runs as written. Custom languages need extensions, a language ID
and a command, and cannot claim an extension that the catalog owns. A saved
entry for a language the catalog does not have, with no extensions, matches no
file and is ignored. Restore default returns a row to the catalog.
`langserver.Manager` reads the **effective** `LSPSettings` and refuses to
start or request gated features. The tool inventory reads the selected core's
shared store; it is not another launch configuration or inherited preference
store.

**Check unopened files** (`lsp.project_check`) on Code Intelligence is **When
idle** (default), **Always** or **Off**. It is the one control for files that
are not open, whatever the server's diagnostic model. Crude uses workspace
diagnostics when offered. For other servers it requests supported disk reports
or checks eligible files in bounded batches while the user does not type.
Off stops these scheduled checks; the server may still send native project
problems. There is no setting for push or pull; see
[pull and push diagnostics](editor.md#pull-and-push-diagnostics). When idle also waits on battery power, while the
computer is busy and until a new server's memory hint is free. It does not
restart language servers. See
[project check](editor.md#project-check-of-closed-files).

**Automatic Errand work.** **Errand → Background work → What Errand does on its own**
has a switch for each kind of work and **Quiet in this project**. The Errand
menu has the same switches for the open project. `agents.errand_quiet` (default false) and
`agents.errand_project_offers` (default true) are sparse application and
workspace choices. Only a person can set or reset them. `settings.get` can
read the resolved booleans. A workspace without an override follows the
application value. The workspace projects one generation and three automatic
origins: `project_offers`, `investigation` (`lsp.ask_errand`) and
`suggestions` (`prediction.mode`). Each reports the underlying choice and
whether the automatic behavior is effective.

Quiet pauses automatic preload, setup offers, their notices, and new
investigation work. Already consented typing suggestions run only on request.
No setting, approval, decision, grant, trust or queued human request changes.
Explicit setup, replies, agent requests, analysis, language servers, memory,
compaction, recovery and Auto Review keep their own rules. A delayed automatic
operation carries its policy generation. A different generation cannot
publish the old review or consume it as a refusal.

**Look into tool problems** (`lsp.ask_errand`) is on by default. With it, a
language-server problem that Crude finds (a
server that used up its restart budget or failed to start, an error message
from a server, a server whose checked files have errors in at least one in
five) wakes the workspace Errand once per cause. For that last cause only files
that were never clean and did not change count: an error that the user or an
agent typed, or that an edit caused in a dependent file, is code and never
wakes Errand. Errand investigates and asks the
user before it changes anything. Only the user changes this field; no agent,
Errand included, may write it. See
[Crude asks Errand](main-view-panes.md#crude-asks-errand-for-help).

The **Suggestions** group on Code Intelligence contains:

- **Code suggestions** (`lsp.completions`): the completion feature gate.
- **Show as you type** (`lsp.auto_complete`): automatic function, variable and
  member suggestions. Off leaves explicit Ctrl+Space requests available.
- **Suggestion delay** (`lsp.completion_delay_ms`): milliseconds after typing,
  default 200. An explicit zero means immediate, not an inherited default.
- **Accept with** (`lsp.completion_accept`): Tab, Enter or Tab / Enter
  (default). The choice applies only while a suggestion list is open; normal
  indentation, newlines and snippet navigation keep their existing owners.

These are ordinary application/workspace preferences. Saves patch only edited
leaves; Reset inherits the current parent. Changing completion behavior does not
restart language servers or grant analysis trust.

**Help on hover** (`lsp.hover`, default on) shows a symbol's
documentation when the pointer rests on it. Off stops only the pointer path;
Alt+K at the caret still asks the server.

**Hints in the code** is the ordinary Boolean leaf `lsp.inlay_hints` and defaults
**Off**. Explicit false overrides remain distinct from an absent inherited value;
Reset inherits the latest parent value. This is a read-only inline-label display
gate, not execution Trust or permission to apply provider edits/commands.
Toggling it revokes old inlay evidence through a feature epoch without restarting
the language server. Per-view Show/Hide never persists a settings choice or
overrides the master/Trust gate. See [read-only inlay hints](editor.md#read-only-inlay-hints).

### Language tools inventory

The table shows the tool, its languages, and **Crude**, **Outside Crude**,
**Not installed** or **Not checked** under Installed by. **Not installed**
uses the current project's assembly evidence; a missing inventory match alone
is not proof that a tool is absent. External tools are the executables resolved
for the current project, not a complete scan of the computer. The **This
project**, **Installed** and **All** filters select the project snapshot,
observed installations or the full catalog. A project tool marked **Ready**
has a resolved executable; this is not a claim that its server is running.
A running count lists only connected instances for this workspace and exact
installation or configured command. The tool page shows each resolved root and
program. A server waiting for a slot is not running. The Problems footer
counts connected instances across the whole workspace.

Right-click a tool, or select it and press **Shift+F10**. The menu and the
tool page offer the same actions: **Start** or **Stop** by the live state and
**Restart** act only on that tool's servers; **Enable** and **Disable** change
the saved configuration and apply automatically; **Remove** deletes a server
that you added, or turns off a catalog suggestion that has no program and
takes it out of **This project** (choose **All**, then **Enable**, to use it
again); **Delete…** opens the exact removal review of a Crude-installed
program. The menu also has **Edit configuration** and **Open
details**. Select several rows, or all results, to get the same actions for
the whole selection; each acts only on the tools it applies to, so a mixed
selection still offers Remove and Delete…. Each action reports its
result in the shell's feedback line, for example "gopls is off for this
workspace." or "Crude is restarting 3 tools.". After a saved Enable or
Disable, **This project** follows the project check without a manual
Refresh.

A stopped server waits for an explicit Start; background checks do not start
it again. When the open file's server is stopped, Problems and the editor
status offer **Start** for that server only; other stopped servers stay
stopped. These actions never affect another workspace. The command palette
opens this page with **Manage Language Servers**; **Restart Language Servers**
there restarts every server of the workspace. The tool page lists the configurations
that share a tool. Deleting a server that you added does not delete its
program. Only Crude-installed programs offer **Delete…**; Crude cannot delete
programs installed outside Crude.

In Workspace scope, the table shows **Start priority** (**Priority** on
narrow screens). Edit it on the tool page. It controls which eligible server starts when a slot
opens. Zero starts first; the default is 1000. At an equal rank, open editor
work comes first when choosing new starts;
already queued requests keep their order. A priority change does not interrupt
live work or move a workspace ahead of another workspace in the core queue.
The process quota is **Tools at once** in Code Intelligence.

Installed tools show their source on the tool page, including on narrow screens.
Managed tools also have Files and exact, copyable installation provenance.
The store retains its audit history; Language Tools does not show it.
External programs cannot be deleted by Crude.

**Set up servers with Errand** opens the project-wide native setup review.
The same action on a missing tool's detail reviews only that tool, using the
current project generation. If different packages share the same command, use
the project-wide review to choose between them. A stale project requires refresh.

**Delete…** and **Review unused tools** prepare an exact review of managed folders,
their files and measured bytes before showing a native confirmation with Cancel
focused. Unused means no recorded workspace use, not permission to delete a live
process. The core binds the one-shot review to the authenticated shell and
workspace, expires it after ten minutes, and rechecks workspace references and
the store's tree/usage preimage. Store-owned executable leases block removal
until every exact process joins `Stop`. Generic control cannot confirm removal.
An error refreshes observed inventory rather than repeating a possibly committed
deletion. See [tool-store removal](tool-store.md#removal).

Inventory, file enumeration, preview and removal run off Update.
Settings-model/request generations and cancellation fence page, scope, close,
workspace-switch and reopened-window results. Changing the Settings scope does
not create a second shared store or copy its accounting into preferences.
Agents can read the same inventory through the semantic read-only
`code_tools.inventory` command.

### Project tool setup

Setup is separate from analysis Trust and the Language Tools inventory. Trust
permits project execution, not downloads. After trusted discovery, the native
**Set up servers with Errand** shows the project's tool candidates and their
source, version, program and available metadata. Every uniquely identified tool
is selectable, including tools without a direct catalog download.

**Set up** sends the selected tools as a task to the retained workspace
Errand. The screen does not install them. Errand uses its normal tools and the
session's permission mode; questions and confirmations use the existing modal
prompt. A task acknowledgement is not a claim that installation succeeded.
Its installation and LSP configuration are checked through the same workspace
language-server path as other changes. Tools installed outside the managed store
remain external inventory.

**Not now** records a refusal. Drag by the title bar to move the window. X
and Escape close without making a decision and return focus to the origin.
The native owner records the answered review so it
is not repeatedly offered. Later missing-tool sets produce one lasting Notices
entry with **Set up tools**, keyed by the tool identities rather than a changing
review token. Reading or dismissing it does not cause another offer after each
edit. Explicit setup from Language Tools requests a fresh review for the exact
project or selected tool; stale owners and changed settings invalidate it.

The separate direct managed-install API retains owner-bound, consumed native
previews, staged protocol evaluation, joined process teardown, transactional
publication and usage checks. Neither its saved audit record nor a review hash
recreates authority. The setup screen does not pass its selected list to that
installer. See [tool store](tool-store.md) for that API's rules and
[remaining setup work](../plans/code-intelligence-setup.md) for package-manager,
runtime and native-platform acceptance gaps.

### Workspace prediction consent

**Errand → Background work → Errand suggestions** edits the workspace-owned
`prediction` category, independently of analysis Trust and session Code
Intelligence:

- **Errand suggestions**: Off / When I ask / As I type. Off is the default.
- **Hourly limit**: exact whole tokens, up to 1099511627776. The form offers
  200,000 tokens when first turning on; the offered value alone does not store
  a choice while Off. Enabled modes require a positive limit.

To turn suggestions on, open an editor and select the **Errand** icon above Settings.
Choose **When I ask** or **As I type**. If suggestions are off, Crude opens the shared confirmation
dialog: “Turn on suggestions in this workspace?” The dialog says where the
code goes and that requests count toward the hourly limit. **Cancel** has
focus. Choose **Turn on** to save the mode or **Cancel** to leave it off.
Turning suggestions off does not ask for confirmation. When the enabled
settings change, the shell reads readiness and the hourly meter from the core.

Application scope shows two read-only **Workspace only** rows. Switching scope
rebases from the effective workspace projection, not blocked raw overrides.
Invalid drafts remain visible and cannot become consent through Save.
Errand Reset removes the prediction choices. Code Intelligence Reset removes the
analysis choices and keeps the language-server inventory.

The **Errand → Suggestions** tab sets the application-level connection
and limits for suggestions. Choose **Errand's account** or **Errand's model**
to use that part of Errand's binding. Crude sets thinking to none. Chat uses
the normal provider client. Fill-in-the-middle uses the selected format and
endpoint path.

- **Model** lists models from the selected Suggestions account, or from Errand's
  account on the **Model** tab when no Suggestions account is selected. Crude
  updates the list when either account changes. It fetches a list if the
  resolved account has no models in the shell cache.
- **Speed** offers **Account default** and the tiers supported by the resolved
  account's protocol. A saved speed that the account does not support stays
  visible as **(not offered)**. Choose a supported speed or **Account default**
  before saving.
- **Timeout** accepts whole numbers from 1 to 60 seconds. **Output limit**
  accepts whole numbers from 16 to 2048 tokens. An invalid entry shows
  “Enter a whole number from X to Y.” with the field's limits.

The existing workspace preference transaction binds an enabled choice to a
stable native root, exact configured Errand connection and a newly generated grant
identity. The reserved `prediction_root_identity`,
`prediction_connection_identity` and `prediction_grant_id` fields cannot be
supplied through edits. Application/session, entity-snapshot and generic agent
controls cannot mint consent; Save/Reset remain human-only with off-page
authority drafts. Unrelated saves preserve invalid inner authority bytes rather
than repairing ambiguous JSON. Duplicate or case-aliased outer authority members
fail decoding; repair of such corrupted stored rows is not an automatic upgrade.
Off/reset remains possible without a working provider connection.

Saving a choice itself does not probe an endpoint or start a model session.
On reopening, Crude restores the saved choice after verifying the same folder.
Once enabled, an explicit suggestion request or automatic typing trigger can
send the selected context. A consent grant is bound to its connection identity;
changing the destination requires a new explicit choice.

### Workspace analysis Trust

Workspace scope adds **Trust** at the top of Code Intelligence with three choices:
**Ask when the folder opens**, **Restricted**, and **Trusted**. Application scope has no
editable Trust control. This workspace-only, human-owned choice does not inherit
from an application setting, session flag, agent profile, recipe or permission
reviewer. Application writes are rejected, including container writes and Reset.
Code Intelligence Reset removes the explicit workspace choice; Language Servers
Reset does not change it. The first choice removes the stored decision. When a
folder opens without a decision, Crude names the folder and explains that trust
lets project tools run code. **Open in restricted mode** is focused by default; Esc defers the decision without
storing it. A stored Restricted decision does not prompt on the next open.
The prompt waits for attachment and other dialogs to finish. Each shell asks once
per workspace opening; a decision saved in another shell closes its open prompt.
If AI setup is configured or its reminder has been hidden, a newly started
shell can ask on its first sized workspace frame. Resize alone does not
start this check.
Saving runs off the UI thread and disables both choices while it is in progress.
On failure, the prompt retains its error and enables the choices for retry.
If Crude cannot verify the folder, the prompt offers restricted mode or a
local copy. The log retains the technical cause.
Source editing and local syntax remain usable in restricted mode, but no external language server is constructed or started by editor
opens, explicit Start/Retry or session-agent probes.

The workspace preference transaction binds an explicit execution grant to the
root's native directory identity. Its `analysis_root_identity` metadata is
owner-generated, not an editable preference or repository marker. Grant and
binding commit or roll back with the other addressed preferences in the same
transaction. Unrelated preference/entity saves never rebind a grant. Reopening a
different directory at the same pathname resolves to an undecided choice and asks
again without an error or notice. An unanswered folder check is not a changed
identity: if metadata cannot be read, Crude blocks launches without asking for
a new choice. Use **Retry** in Problems to check the saved identity again.
Applying defaults before the first check does not publish a folder failure.
An unchanged, verified folder reopens with its saved choice and no prompt.
Typed settings reads, pushed shell settings and
semantic field observations use this same bound effective projection; they never
re-merge the old stored choice into execution authority.
Native identity is rechecked on the manager worker before
root discovery and every new launch; replacement or unavailable identity blocks
execution, invalidates dependent facts and exposes repair guidance.

Linux requires a native statx birth identity and a persistent filesystem handle
to distinguish recycled inodes on coarse clocks. Darwin uses native birth
identity, and Windows uses native volume/file identity plus creation time.
Windows keeps the full 128-bit `FileIdInfo` result, including on NTFS and ReFS.
Only when the query is unsupported and the handle identifies FAT, FAT32 or
exFAT does Crude use the volume serial and 64-bit directory entry ID. Only
the volume root can have entry ID zero. A rename that moves an entry may
require trusting the folder again. A new folder can reuse an entry and its
10 ms creation time. The worker keeps the handle open until that interval
ends, then checks the path again. A clock that has not advanced after three
short waits, or a future creation time, blocks the grant. These checks do
not defend against deliberate timestamp changes or cloned volumes.

Some WSL bridges omit required metadata. For example, Windows can see a
zero volume serial on a Linux share, and Linux can see no birth time or
persistent handle on a Windows mount. Use Crude on the side that owns the
files for project tools. Restricted editing does not require this metadata.
Native identity checks do not require permission to list a directory to pin
its identity or to check a reachable descendant.
Missing native identity, unsafe path components, symlinks/reparse points or
unsupported platforms fail closed. These metadata checks detect observed
replacement, not every adversarial path race, and are not a filesystem sandbox. Native
Windows/macOS runtime acceptance remains separate from cross-build evidence.

Revoking Trust stops admission immediately, cancels queued/starting work and
retires live producers through their existing joined lifecycle owner. The final
transport launch-epoch check is memory-only. A constructor admitted before
concurrent revocation stays owned until verified teardown; cancellation is not
proof that a subprocess was never created. Late callbacks and request results
cannot revive the revoked context. Trust is an execution ceiling for this LSP
fleet, not an acquisition, network or tool-effect grant.

With Trust granted and **Start only when needed** enabled, opening a supported source file
starts its configured server. Saving enable also starts services for already-open
source buffers without reopening or discarding their unsaved text. Separately,
bounded assembly discovery can activate catalog-declared project producers with
no source open. When no applicable producer is active, Problems / Workspace health
can show **Waiting for source file** with the next step. Disabled, paused,
manual-start, unsupported-file and document-limit states have distinct owner-derived
explanations; actual startup failures remain failures with their original reason.
**Choose by file type** selects configured commands by file type; it does not itself
approve installation. Assembly can resolve an executable in the shared store or
on the core host's allowed path. Missing installable tools use the separate native
setup flow, never an implicit grant from detection.

The environment table supplies explicit choices over the analyzer's positive
OS/toolchain inheritance policy, not over every variable in the core's process.
Arbitrary ambient credentials, agent sockets and executable flag variables are
withheld. The workspace's [proxy](network.md#one-route-for-each-workspace) is
added, unless programs connect directly. An explicit PATH must contain only bounded absolute
native directories; an empty/relative PATH is rejected. Ambient workspace and
relative PATH entries are omitted, not silently searched. Executable lookup
uses the prepared table at each start, so an explicit PATH controls Retry too.
See the [analyzer environment contract](editor.md#language-server-transport)
for ownership and limits. This is not a filesystem/network sandbox: a trusted
tool may read home/configuration files, and explicitly configured values may
deliberately expose sensitive data. MCP and terminal environment contracts are
unchanged.

The default subprocess transport is `lsp/lspclient/`, independent of the editor/TUI.
The workspace supplies it by default; merely constructing a manager launches no
server. Test transports may override that factory. Connected LSP has typed worker requests, replicated diagnostics/health and
per-client diagnostic consumers; rename returns `*protocol.WorkspaceEdit`. Shell
detach releases only its document views, not shared LSP servers. Universal
connected editors use the core live-text authority and per-client open/close
views; final native and distinct-host runtime acceptance remains separate.

Resource fields default to six servers, a 300-second idle timeout and a 2 MiB
document limit, edited on Code Intelligence (the document limit in MB). A single
core-owned governor admits all retained workspaces' LSP processes. Its global
ceiling is 32 (`setting.MaxLanguageServers`), matching the maximum workspace
quota permitted by Settings, with at most
256 queued lifetimes. The ceiling is a backstop against a runaway process count,
not CPU containment: a language server is idle between requests, and a small
machine must still run one server for each language of an ordinary project.
(The earlier ceiling of one quarter of the CPUs allowed one server in total
below eight CPUs.) Each workspace's Tools at once limit is an additional quota
across its retained generations, not a separate global pool.
Quota reductions do not evict running work. An unstarted reservation can be
cancelled; a begun lease is released only after positively verified teardown.
Failed cleanup retains its occupied slot and visible failure even across
workspace reopen or core shutdown. A waiting slot is not a clean analysis result.
An active file queued for capacity says **Waiting to start** and names the
limit that is in the way. At the workspace quota, the next step is to stop
unused servers or raise **Tools at once**. At the maximum workspace quota or
behind the shared ceiling, the next step is to stop unused language servers in
a workspace, and no settings action is offered because raising that setting
cannot help. Project-scoped producers need not stop merely because files close. It is not
reported as a failed server or an oversized file. Actual file-size refusal is
derived from the active source bytes and configured limit, not from any nonempty
status explanation.
This governor bounds process admission, not CPU/RSS, escaped descendants or
heavy-project containment. Provider thread and memory fields remain hints;
pressure controls and other analysis work classes remain planned. Remaining
acceptance work is tracked in [LSP acceptance](../plans/lsp-acceptance.md).

**Agent code intelligence is a separate, session-bound switch.** Session
Settings → **Code Intelligence** (`code_intelligence`, persisted per session and
settable through the control API) gives that session's agents the `lsp` tool
(diagnostics, definition, references, hover, document symbols) and a post-edit
diagnostics notice for files an agent changed. It is independent of the editor
master enable: with workspace execution Trust granted and editor LSP off, an
agent's probe may still start the configured server for the files it asks about;
with the session switch off, agents never start a server and the editor keeps its
own behavior. Restricted mode or a user stop (paused server) blocks both.
Probes only use servers configured and enabled
under Language Servers and are bounded by the same resource limits; they never
install, download or guess a server. Agent-owned documents are refcounted
separately from editor views, so closing an editor never closes a document an
agent probe holds (and vice versa). Diagnostics settle on the server's progress
reports, not a fixed sleep. Server launch and resource settings (command,
arguments, environment, settings, initialization options, limits) are
human-owned: an agent may toggle `lsp.languages.<id>.enabled` through the
control API but cannot change what runs. The workspace's Errand, which sets up
language servers for the user, is the one agent that may write these fields.
It can create a new language entry by setting its exact leaf paths, not just
edit entries that already exist. Control writes use the same sparse settings-edit
owner as the Settings form.

## Semantic settings control and authority

The [control API](control-contract.md) discovers redacted settings, exact field
paths/types and observation revisions; ordinary set/reset operations use the
authoritative app/workspace/session owner with last explicit write wins. No
expected configuration revision is required. Generic native form Save resolves
the effect of all edits the originating page would write, not merely the
currently visible ordinary field. Other Settings pages keep their own drafts. Open epochs and edit
generations reject close/reopen and edit/undo ABA; modal decision policy is not
bypassed by semantic controls. Credentials, grants, consent and privilege changes
stay human-owned and cannot approve themselves through generic buttons/keys.

Capability acquisitions and exact stdio launch are eligible for Manual/Auto
Review/YOLO within explicit denials, source trust, host and effect ceilings. Human
tool classifications persist at the connection binding; an automatic decision approves the call, not permanent access. Authentication/consent remain user actions.
Core is the default execution host; shell-host stdio requires an explicit absolute
local directory and exact attachment epoch. Full manual shell-host configuration
UI remains a limitation, not a promised automatic host selection.

## Agent settings and session root selection

- Accounts and Agents catalogs share a full-width search and
  bottom-anchored actions; narrow screens stack action rows below results.
  Main Agent remains available as a fallback. Built-in roles, Memory Agent,
  and Auto Review Agent
  can be edited or reset; named agents can be cloned, enabled/disabled, or
  removed. Memory's background jobs are no-tools completions: its account,
  model, instructions and enable flag live in Agents, while job cadence and
  recall limits stay on the Memory page.
- **Accounts own complete connections.** There is no Providers page or persisted
  provider-template map. `provider.Account.Connection` owns endpoint, auth,
  headers, wire protocol/options, dialer and extra body directly. The Add
  account wizard copies an embedded preset into a new draft only; Clone creates a new ID with
  detached connection bytes and no credentials. Never reintroduce override
  toggles or live template inheritance. Account IDs, model pins and provenance
  survive explicit development-data alignment outside product code.
- **Operational startup failures never lock out repair.** Missing/invalid account,
  config, network or session startup opens a usable shell plus a native recovery
  dialog with exact reason, guidance and explicit repair. Invalid network policy
  stays fail-closed; no default account/direct connection/reset is inferred.
  Notices are independently recorded but optional. Failed New Session/Resume
  must not paint error text under the launcher action or instruct users to check
  Notices for the reason. Close/Esc dismisses without replay or draft loss.
- Auto Review Agent is the bounded, no-tools permission reviewer. Every root and
  child gets an independent reviewer instance, per-agent-turn budget and audit
  attribution while sharing the persisted application/workspace policy. The
  owning session's live YOLO state bypasses review and confirmation for that
  root's complete descendant tree without affecting another root/session. Its
  enable switch, explicitly pinned account/model, extra restrictions and
  complete runtime policy live on the Model / Instructions / Review tabs of
  Settings → Auto Review, the only configuration owner. Thinking effort,
  response format, timeout, initial/retry token budgets, attempt count/growth,
  input bytes and denial behavior must never become hidden runtime constants.
  There is no lifetime or per-turn review-count cap: every exact non-hard-blocked
  operation remains eligible throughout a multi-day turn. Technical retries
  alone consume the configured attempt/token budget; valid
  allow/deny decisions are never retried. A block or an unresolved review goes
  to the user by default. **Tell the agent** is an explicit choice; neither
  choice can approve uncertainty, secret/oversized input or exhausted recovery. Unknown,
  network, destructive and shell-composed operations are reviewer evidence, not
  structural exclusions; immutable hard blocks still run before review. Command
  Safety is a separate page. Never add toggles for hard blocks, human-owned
  authority changes, or mandatory restore safeguards; explain those constraints beside the
  controls they govern. A rejected reviewer result never becomes an Always
  allow grant.
- `ui.FormField` paints multiline labels (textarea and key/value grid) on the
  containing surface even on hover/focus. Single-line labels may use the row
  highlight; multiline editor bodies retain their own fill and interaction.
- Agent model discovery must refresh retained dropdown items AND geometry on
  the first result, without rebuilding the draft or closing its open selector.
  Fill inherited capabilities without replacing manual overrides. Preserve the
  Model / Instructions / Tool Access presentation and Main Agent's Use sub-agents
  delegation toggle; do not replace the model selector with a free-text redesign.
- Breadcrumb labels are separate navigation targets measured with shared
  terminal widths. Settings parents use existing back/discard ownership,
  session parents preserve staged edits, and file-tree parents reveal their
  row. Separators never navigate.
- `/settings` persists a session-only `SessionMainAgent`. A named profile or
  built-in role resolves the root connection/model/instructions at the next
  request boundary; explicit root edits live under a distinct `root/<choice>`
  session override. Selection alone never pins an account. Never collapse those
  overrides into workspace Main Agent
  or silently fall back if a selected agent is removed or disabled. The root
  selector excludes Memory. Save as Workspace must not promote this session-only
  choice into workspace defaults.
  Default agent uses the same compact navigation row and filtered picker page
  as Account/Model, never an inline dropdown or a different chevron dialect.

## Tests

Layer coverage lives next to the code:

- `types/setting/settings_test.go` — field-level merge/diff, inheriting untouched
  fields, explicit `false` overrides, round-trip stability, credential
  stripping, LSP language/severity
- `workspace/settings_test.go` — overlay persistence vs app defaults, live
  inheritance of untouched fields and explicit autosave Off
- `types/setting/settings_edits_test.go` — addressed writes, last-write-wins and inert
  wrong-type stored leaves
- `app/settings_layers_acceptance_test.go` and `app/settings_mixed_journey_test.go`
  — real file owner, framed core RPC, SQLite, interleaved session/agent/delegation/
  proxy/MCP/IDE preferences, restart, scope isolation and invalid trust rejection
- `tui/screens/settingspages/explicit_layers_test.go` — one-field collectors across page
  families, quiet marker at desktop/constrained sizes and parent-relative reset
- `tui/viewmodel/save_workspace_test.go`, `agent/session/explicit_layers_test.go` and
  `agent/sessiondb/flags_test.go` — promotion with retained draft, reset/removal,
  live parent changes, stored-leaf tolerance and atomic session flags
- `tui/screens/settingspages/autosave_test.go` and `tui/viewmodel/editor_save_test.go` —
  autosave defaults/round-trip, stale revisions, formatting separation,
  conflicts, disable, discard, watcher reconciliation, and committed save
  acknowledgements that must survive a mid-flight rename
- `tui/viewmodel/dirty_prompt_test.go` — cancel close re-arms After Delay
  scheduling, and bulk close (Close others / Close to the right) prompts for
  dirty buffers instead of discarding them
- `workspace/langserver/manager_test.go` — feature gates and diagnostic filtering
- `tui/ui/form_select_test.go` — overlay height and paint/hit-testing
- `tui/ui/scrollbar_paint_test.go` — on-demand scrollbar
- `tui/screens/settingspages/settings_scope_test.go` — workspace save payload and overflow scrollbars
- `tui/screens/settingspages/account_connections_test.go` — unified account connection, presets, clone and protocol isolation
- `tui/screens/settingspages/dialer_test.go`, `agent/provider/client_test.go`, and
  `agent/provider/stall_test.go` cover shared provider/account controls, invalid limits,
  real HTTP header/body stalls, streaming request deadlines, and timer cleanup.
- `agent/session/account_routing_test.go` and `app/config_test.go` cover live transport
  edits, account override isolation, persistence, and resumed account routing.
- `tui/screens/settingspages/layered_prompt_test.go` and `accounts_regression_test.go` —
  owner-bound prompts, explicit discard/removal decisions, retained painted
  settings tables/editors at desktop and constrained terminal sizes
- `tui/screens/sessionsettings/session_settings_test.go` — account selection and multi-agent toggle
- `agent/session/model_attribution_test.go`, `workspace/message_view_test.go`, and
  `tui/chatprojection/model_attribution_test.go` — request-time model switching,
  durable resume attribution, and immutable per-row chat headers
- `agent/session/workspace_media_e2e_test.go`,
  `agent/session/protocol_media_matrix_test.go`, and
  `workspace/tool_root_e2e_test.go` — same-turn multimodal tool delivery,
  protocol schemas, persistence/resume, capability and safety gates, and
  workspace-switch execution roots
