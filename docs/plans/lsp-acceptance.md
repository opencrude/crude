# LSP Acceptance

> Status: IN PROGRESS — remaining native-process and installed-provider acceptance.

Current behavior is specified in [editor](../reference/editor.md#language-server-transport),
[settings](../reference/settings.md#lsp) and
[code-intelligence setup](code-intelligence-setup.md). This plan contains only
remaining acceptance, not a record of completed fixes.

## Remaining

1. **Native process-tree ownership.** Exercise owned group/Job stop and reap,
   neighbor isolation, cancellation, natural exit and partial startup cleanup on
   supported native platforms. Keep uncertain reservations until joined; process
   groups do not establish sandbox containment. Follow
   [background commands](../reference/background-commands.md).
2. **Installed-server workflows.** With real providers, verify errors appear and
   clear, completion/navigation/rename/actions work, configured resource limits
   hold, and shutdown leaves no owned processes. Include cold start, restart,
   unopened files, source changes and denied/offline setup without overwhelming
   the host. The full project/task matrix belongs to
   [workflow acceptance](ide-workflow-acceptance.md).
3. **Locations across clients.** Verify exactly-once UTF-16/source-byte conversion
   on real installed-provider and carrier paths: tabs, CJK, combining text, emoji,
   unsaved edits, linked views, first-error/F8 and cross-file navigation. Preserve
   focused peers and reject stale results. Deterministic fixtures and cross-builds
   do not replace native behavior checks.

Use existing core/workspace/LSP owners and the
[validation workflow](../guides/validation.md), with desktop/constrained captures
and explicit native-platform limits. Move accepted contracts to their references
and remove each completed item; delete this plan when none remain.
