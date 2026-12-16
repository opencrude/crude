// Package markdownlive is the Live view of a Markdown document: rendered
// Markdown that the user edits in place. Headings, lists, tasks, quotes,
// alerts, tables, code, images, math and Mermaid diagrams show as they will
// look; the source of the line under the caret shows as written, so every
// character stays reachable and editable. The editor owns the text, the
// caret, undo and saving; the view lays the text out block by block, parses
// again only what an edit touched, and paints only the rows on the screen.
// See docs/reference/rich-content.md.
package markdownlive
