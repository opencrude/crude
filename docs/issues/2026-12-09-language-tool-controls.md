# Language Tools gives unclear counts and controls

> Status: Current — open user reports (6 and 7), 2026-12-09.

## Instance ownership and service controls (6)

IMG30 shows `gopls` as **2 running** under **This project**. It does not name
the roots or prove a duplicate process. A read-only Crude workspace
diagnostic on 2026-12-09 showed one connected `gopls` instance and two separate
project-check records: one active in the root, one waiting in
`tools/providerfixtures`. A waiting check is not a second server. That later
snapshot did not reproduce IMG30 or establish whether a process then belonged
to another workspace.

The UI matches health records to tool rows by executable or command and
counts connected instances, not project-check records. The row-menu builder
accepts an exact tool ID but mixes row actions with **Restart all servers**
and **Server limit**. Details already expose part of the service lifecycle.
See `tui/screens/settingspages/language_tools_projection.go`,
`tui/screens/settingspages/language_tool_actions.go` and
`tui/screens/settingspages/language_server_catalog.go`.

### Acceptance

- Reproduce with the reported server limit, a second Go root and another
  workspace. Match each counted instance to the exact owning workspace,
  resolved root, launch configuration and instance ID. Do not count unowned
  processes, waiting checks, stopped servers or another workspace's server.
  If two instances are legitimate, show what each serves in Details. If this
  is a duplicate, correct launch ownership rather than hiding one row.
- Right click a nonselected tool, including after scrolling. Show that
  tool's actions first and target only its instances. Provide **Start**,
  **Stop** and **Restart** as appropriate, with equivalent keyboard access in
  Details. Show workspace-wide **Start all**, **Stop all** and **Restart all**
  separately from row actions. They affect only this workspace.
- Stopped means stopped: background demand must not undo an explicit Stop.
  Start and Restart use the existing admission and trust checks; show when
  a server waits for a slot or fails. Keep runtime commands distinct from
  saved Enable/Disable. Remove **Server limit** from row menus. The reported
  black background on the list shortcut must not survive as a mismatched
  control; if the shortcut is kept outside row menus, use the page tokens.

## Workspace slot order and action bar (7)

IMG31 shows **Set up tools**, **Add server**, **Actions** and **History**.
The user reports that History is always empty and Actions is a second,
reduced route to the row menu. The manager already separates interactive
launches from background checks; there is no user-set workspace priority in
the reported workflow. See `workspace/langserver/lifecycle.go`.

### Acceptance

- Put a saved workspace priority index on each server. `0` is highest;
  larger values wait behind it. When a slot is free, the highest-priority
  eligible waiter takes it. Use a predictable tie-break and verify live
  updates of the priority, limit, eligibility and stop/start state.
  Do not idle a slot for a blocked server or preempt a working one just
  because a rank changed. Preserve the existing trust and resource limits.
- Use **Set up servers with Errand** and **Add server manually**. Remove the
  user-facing **History** view and redundant **Actions** button from Language
  Tools. Keep installation provenance, managed removal review and any audit
  data the tool store needs. Every supported row action is reachable with
  the keyboard in the server's details; it must not require a synthetic
  context-menu gesture.

Related: [settings](../reference/settings.md),
[code-intelligence catalog](../reference/code-intelligence-catalog.md) and
[tool store](../reference/tool-store.md).
