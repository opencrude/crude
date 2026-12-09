# Settings can stay marked unsaved after Save

> Status: Current — open user report (4), 2026-12-09.

## Evidence

In Workspace Settings, the user changed **Code Intelligence > Server limit**
and reports that the new value saved while the footer still showed **Unsaved
changes**. IMG28/29 show the footer but do not identify which draft is dirty
or establish when the frame painted relative to the save. The user suspects
that this is not limited to one field. The cause has not been reproduced.

`TestConnectedWorkspaceServerLimitSaveClearsTheFooter` changes the workspace
limit from 2 to 3 through the mounted form and clicks Save through a real
connected core. The saved value applied and the footer cleared in that clean
fixture on Windows. The report still needs the circumstances that leave a
draft pending or the status stale; do not special-case the numeric field.

The footer combines ordinary preferences, account edits, agent drafts and
capability drafts into one boolean. Ordinary preferences also track pending
resets and invalid input, not just serialized values. Connected Save matches
the original draft and workspace, then rebuilds from applied settings. This
leaves several different cases to distinguish: an acknowledged edit still
counted as pending, a different draft still open, or a stale footer. See
`tui/screens/settingspages/settings.go`, `tui/screens/settingspages/surface.go`
and `tui/viewmodel/preferences_save.go`.

## Acceptance

- Change Server limit, save, confirm the applied revision and reopen. A
  successfully saved change no longer contributes to **Unsaved changes**.
  Reproduce in Application and Workspace scopes and with another field,
  inheritance, reset and a separate draft still pending.
- Hover **Unsaved changes** to see the actual categories and fields or drafts
  that still need attention. Make the same information reachable by keyboard.
  Include changes on other pages and any invalid field, with no passwords,
  tokens or raw configuration values. The footer, Save/Close decisions and
  explanation use the same pending-change facts.
- A failed, stale or partial save neither clears real edits nor invents dirty
  ones. Exercise delayed saves and publication, scope switches, resets,
  validation failures and a newer settings update. Do not fix this by hiding
  the warning, clearing all baselines, or special-casing Server limit.

Related: [settings layers](../reference/settings.md) and
[Settings design](../reference/settings-design.md).
