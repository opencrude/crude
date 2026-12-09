# Attachment captions and editor navigation disagree

> Status: Current — open user report (1), 2026-12-09.

## Evidence

After recalling an Ask Crude prompt, IMG26 shows `01_one_weight.py:1` in the
attachment header and `[Code4]` in the same draft. The user reports that the live
flow can show the useful caption and wants it to match for all attachments.
`Reference.Caption` and `Reference.DisplayName` can return different labels.
Prompt recall rewrites the spans to the imported `DisplayName`; it does not
reconcile that value with the chip caption. See
`agent/sessiondb/promptref.go` and `workspace/promptrefs/promptrefs.go`.

Before the fix, import could copy a file to a private path and treat that
copy as the original source. Opening sent references or opening directly
from Prompt History could also go straight to the generic preview.
The source location is now separate from captured media. Old records that
did not distinguish a source from a copy keep their captured content without
inventing a location. The remaining caption work is for other reference kinds.

## Acceptance

- Recall the prompt from IMG26. Show `01_one_weight.py:1` in the chip and in
  the inline reference (brackets may mark the inline token), not `Code4`.
  Check live, recalled and reopened prompts, file and line ranges, pasted
  images/text, user-renamed references and colliding captions. Prose with the
  same text stays prose. Send still binds each span to the exact attachment.
- Click either surface of a reference that opens in Crude. A source location
  opens in the integrated editor, not in a composer window or snapshot
  preview. If the file is already open in any pane, focus that exact tab and
  window and move its caret and viewport to the line and column. Keep unsaved
  edits and do not duplicate the tab. Check nested left and bottom panes,
  hidden tabs, several floating windows, a file with no open view, and
  Markdown Preview and Side by side. A file-only reference keeps the mode.
- Preserve explicit external-open/reveal actions. For content with no source
  location, use the appropriate integrated viewer or editor; do not invent a
  source file for a snapshot. A missing source or late recall must not open
  the wrong file, create an empty file or replace a newer draft.

Related: [text input and attachments](../reference/text-input.md) and
[main view panes](../reference/main-view-panes.md).
