# Code-Intelligence Setup

> Status: IN PROGRESS — remaining setup acceptance and managed acquisition work.

## Current behavior

The setup screen selects work for the permanent workspace Errand. It does not
install the selected tools itself. Errand uses normal tools and permissions to
research, install and configure them; questions use the existing modal prompt.
The merged Language Tools page shows configuration and managed/external inventory.
See [project tool setup](../reference/settings.md#project-tool-setup) and
[tool storage](../reference/tool-store.md) for the current contracts.

The catalog downloader supports GitHub release assets, not package-manager
installation. That limits **store-owned acquisition**, not what Errand can install.
It is not a reason to disable setup choices or block unrelated development.

## Decisions

- Use the existing workspace Errand, settings, capability and process owners.
  No new installer service, approval ledger or agent-specific UI.
- Keep workspace trust separate from downloading and executing tools. Selecting
  a setup task is not blanket permission for its later commands or new sources.
- Every uniquely identified tool is selectable; Errand can research tools without
  a direct catalog download. Details explain the actual source and prerequisites.
  The offer and Errand work order put tools that serve more discovered files
  first. Ranking does not change an installation identity or a saved decision.
- X and Escape close without a decision; Not now records a refusal. Reopening is
  an explicit new review, not replay of an old approval. Preserve the user's draft.
- Show a lasting, deduplicated notice for later missing-tool sets, not a transient
  message after each edit. Errand remains reachable from the star above Settings.
- Keep Code Intelligence preferences separate from the combined Language Tools
  inventory. Remove only managed tools through the existing exact review.
- No disk cap or automatic tool deletion. Retain source, version, digest, license,
  size, installation history and workspace use in the store's existing records.

## Remaining work

| Work | Exit check |
|---|---|
| Complete setup acceptance | Real mixed projects at desktop and constrained sizes: select/deselect, read full details, X/Escape/Not now, reopen, task Errand, answer its question, install and obtain useful diagnostics. Cover supported native platforms; never infer installation acceptance from an already-installed server. |
| Broader Errand installation | Exercise npm, PyPI, Go and Cargo routes and missing runtimes; refusal, offline, cancellation, failure and explicit retry. Verify the launched tool, project results and owned cleanup, not merely package-manager exit. |
| Managed package methods | If using the store rather than Errand's external installs, connect catalog source identities and prerequisites to its prepared-tree/evaluation/publication path. Preserve extras, repository qualifiers, program forms and dependency leases. No tool-named Go branches. |
| Private runtimes | Reuse compatible installed runtimes first. Managed runtimes need exact source/digest and dependency-aware removal. Python environments and generated launchers must still work after staging is renamed. |
| Acquisition-policy integration | Use the existing acquisition/effect owners for any direct managed package route; do not turn preview history, Auto Review or YOLO into a reusable human grant. Verify transitive sources, inherited package-manager configuration and build scripts. |
| Updates and recovery | Test compatible staged replacement, offline use, interrupted acquisition and unverified teardown. A working tool remains available until a checked replacement publishes. |

Errand installation and managed-store acquisition have separate acceptance.
Success in one does not verify the other.

## Sources and constraints

Use pinned mason/aqua acquisition metadata, declarative launch configurations and
Open VSX language/settings metadata. Do not run editor plugin code as configuration
or acquire through the Visual Studio Marketplace. Native executable artifacts and
new sources retain their exact trust/effect checks. Catalog entries without
published checksums must say when the digest is first recorded; an index signature
is needed only if runtime catalog updates are introduced.

Package managers must use owned processes, private staging and the configured
network policy. Account for transitive downloads and build hooks; do not permit
direct checksum/download fallback around a configured proxy. Respect cancellation
and keep uncertain process/staging ownership until it is reconciled.

## Acceptance

Extend the existing mounted setup, Errand, Settings and store tests. Validate
ordinary pointer/keyboard paths, exact choices, focus/draft retention, workspace
changes, stale reviews and no automatic repeat offers. Exercise installed results
through Crude's language-server path. Run the affected ordinary/race and repository
gates, plus sequential native captures under the
[validation workflow](../guides/validation.md).
