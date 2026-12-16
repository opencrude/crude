# Collapse and reopen panes from their dividers

> Status: Current open user request. The app-wide change is not implemented.

## What to compare

Open a Markdown file. The small triangle at the top of the tool strip's
divider hides the strip and stays available to reopen it. Git's Changes
and History panes can each collapse. Now split the main view, open the
sidebar and bottom dock, and compare their separators. The same gesture
is not available at every boundary.

## Required outcome

Use the same small, directional triangles on every pane separator, horizontal
or vertical, in the main view, docks, floating windows and nested splits.
Inventory all pane owners, including sidebars, terminals, chat and reasoning,
source and preview, comparisons, pickers, Settings and dialogs. Start with
the [split inventory](../reference/control-usage.md#splits) and the
[pane ownership contract](../reference/main-view-panes.md).

- Show one triangle for each side that can collapse. Point toward the pane
  to hide and reverse the direction to restore it. Keep the restore target
  visible. Never hide both sides or add buttons to purely decorative rules.
- Use `ui.SplitDivider` and the owning layout's `ui.SplitModel`. Keep
  resize dragging separate from activation. Do not add a second size or
  visibility flag per screen.
- Collapse hides content, not the underlying tab or session. Preserve the
  last usable size, selection, scroll position, edits and running work.
  Move focus out of hidden content and release its pointer capture.
  Respect minimum sizes and recover the preferred split after a resize.

## Acceptance tests

1. Cover each boundary in the inventory. Test click, tap without hover,
   keyboard activation and the shared semantic action. Give each control
   an accessible name that says which pane it hides or shows.
2. Collapse either side of nested horizontal and vertical splits. Reopen
   them in a different order. Check that the right content returns, that
   drag still resizes and that a drag across a triangle does not toggle it.
3. Repeat after changing tabs, floating and docking the view, and resizing
   from desktop to a short phone grid and back. Check focus, hit targets,
   terminal input, dirty editors and any existing saved layout preferences.
4. Capture both sizes with the [visual workflow](../guides/validation.md#visual-capture).
   Verify that controls stay visible, do not overlap content or scrollbars,
   and work with and without icon fonts.
