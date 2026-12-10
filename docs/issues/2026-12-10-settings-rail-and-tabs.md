# Make Settings a rail destination with movable pages

> Status: ACTIVE HANDOFF — requested work. Settings still opens in a dedicated modal window.

## Outcome

IMG42 shows Settings rendering another navigation sidebar inside a floating
window, on top of the shell's sidebar and tabs. Make the gear work like the
other rail destinations: use the same active edge, put Settings search and
categories in the shell sidebar, and open the selected page in a normal
**Settings** tab. Do not retain the old window as an alternate entry point.

Preserve [capability mentions and Settings navigation](../reference/capabilities.md#composer-mentions)
when the page moves. Preserve the
[pending-change details and Save behavior](../reference/settings-design.md#page-anatomy)
when the page moves.

## Navigation and placement

- Keep the gear in the rail, and use the shared active state and focus rules.
  The sidebar holds search and grouped categories, with current-page,
  unsaved and workspace-override indicators from the Settings model.
  Search and category activation use the same navigation path. Selecting a
  category changes the working Settings tab instead of adding a tab for
  every category. Picking another rail destination does not close that tab
  or touch its draft. Going back to the gear restores the Settings view.
- A page is a real movable surface. Use the existing tab and panel actions
  to move it to a split, a pane window or the workspace deck and back.
  Move the same page, including its scope, inspected record, draft, filter,
  scroll and pending save. Do not close and recreate it to move it.
  Once moved out of the working slot, the page keeps its own target. A
  different sidebar choice uses the working Settings tab, not the moved
  page. When an exact destination is already open, reveal it without
  opening a second editor for it.
- Put **Application** / **Workspace** on the content surface, not only in
  the sidebar. Show the applicable workspace on a moved Workspace page.
  Keep the existing per-page title, breadcrumbs, field help, save or error
  state and actions. Use shared tab close and placement controls; don't add
  a separate set of window buttons to the page. At narrow sizes keep the
  scope, navigation, validation and Save reachable without restoring the
  old modal. The rail divider remains fixed; the sidebar's outer divider
  retains its normal resize behavior.
- Keep Settings available from the gear, palette, keyboard shortcuts,
  deep links and the existing semantic command. Route them to the same
  page identity. A link from a capability chip, Notice, language tool or
  repair action opens its exact scope, category and record where applicable.
  The session Settings entry keeps its existing session scope and owner.

## Ownership and cutover

Keep the Settings forms and validation in `tui/screens/settingspages`.
Separate the category/sidebar presentation from the page body. Feed both
from the same Settings navigation and draft facts. Use the existing
[main pane and floating group lifecycle](../reference/main-view-panes.md)
and shared workspace deck placement. Mount each page in one host at a time.
Do not tie a page's identity to its current window, pane, focus or position.

Keep the [settings write and inheritance contract](../reference/settings.md).
The shell keeps one edit authority for each settings draft and address.
Separately mounted pages do not create conflicting copies of the same draft.
Identify an editable page by its owning scope, exact workspace when
applicable, and category or detail target. Address save, progress, refresh,
validation and confirmation by the original owner and revision. A move
preserves that owner. Closing, replacing or switching workspace cannot
retarget a late result. Another shell's update must not overwrite
unrelated drafts or make them appear saved. Only confirmed persistence
settles a save.

Tab changes, rail changes and moves do not discard edits or raise a discard
prompt. Ask only before an action would abandon unsaved work. Use the same
pending-change facts for the page indicator, Save and the close decision;
canceling close must leave the page in place. Keep existing sign-in, trust,
reset and destructive-action confirmations and their exact targets.

Remove the dedicated Settings overlay, window wrapper and its special
geometry, focus and mouse paths. Today `tui/viewmodel/app.go`,
`tui/viewmodel/preferences_save.go` and `tui/viewmodel/settings_prompt.go`
use the Settings window to find the content or operation owner. Replace all
such lookups, including capability refresh, language tools, remote access,
onboarding, Notices and recovery. Confirmations remain shared dialogs;
ordinary settings browsing is not modal. Before a workspace is attached,
keep Application Settings and operational repair reachable without inventing
a workspace or opening a second attached-shell Settings implementation.

## End-to-end acceptance

- Click the gear and use keyboard and palette entry on a live shell. Verify
  the active edge, actual sidebar categories and a single working tab.
  Browse and search multiple categories, then return to the original chat
  without closing Settings or losing the chat draft. At 160×40 and 80×24,
  capture the real shell with the
  [repository visual workflow](../guides/validation.md#visual-capture).
- Move a dirty page among a split, window and workspace deck. In another
  pane, select a different Settings category. Check that the first page
  keeps its exact record, scope, field values, filter, scroll and pending
  save. Complete a delayed save after a move. Exercise failure, stale
  completion, scope inheritance, reset and another page still dirty.
- Close a clean page and cancel closing a dirty page from the tab strip,
  window and deck. Verify another workspace switch or shell close cannot
  silently discard or retarget edits. Restore the saved placement and page
  after reopening using the shared view-state contract. Do not persist
  secret drafts as layout data.
- Open exact deep links and semantic Settings commands from a connected
  shell, including when a target is already hoisted. Exercise account
  setup, capability details, language tools, and startup/network repair.
  Verify shared confirmations still work and ordinary navigation never
  creates the retired overlay. Preserve session Settings behavior.

Ship the cutover only when the connected journeys, affected package and
race checks, visual acceptance and repository gates pass. Update
[Settings design](../reference/settings-design.md),
[surface catalog](../reference/surface-catalog.md),
[pane placement](../reference/main-view-panes.md) and
[interaction](../reference/interaction-matrix.md) references, then remove
this issue.
