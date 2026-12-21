package ui

import "crude/tui/cell"

// Every link that Crude shows in text looks the same and runs one of these
// actions, whatever surface shows it: the chat, a document preview, an editor
// popover or a read-only text control. The shell handles them, so a click
// reaches one owner: a file opens through the document owner at its line and
// column; a web address opens only after the user confirms it. See
// docs/reference/rich-content.md.
const (
	// FileLinkActionID opens a file reference. Its payload is the target
	// ("path", "path:line" or "path:line:column"), or a value that also names
	// the checkout the reference belongs to.
	FileLinkActionID = "link.file"
	// WebLinkActionID asks before Crude opens a web address in the browser.
	// Its payload is the address.
	WebLinkActionID = "link.web"
	// ImageLinkActionID opens a rendered image in Crude's image viewer.
	ImageLinkActionID = "link.image"
)

// ImageLink keeps the original image source separate from an enclosing link.
// Embedded bytes must never become terminal hyperlink metadata.
type ImageLink struct {
	Destination string
	Document    string
}

// LinkRole and LinkAttr are how a link in text looks, as in rendered
// Markdown.
const (
	LinkRole = ColorAccent2
	LinkAttr = cell.AttrUnderline
)

// LinkAction returns what a click on link does, or nil when link names
// nothing to open.
func LinkAction(link *cell.Link) *Action {
	switch {
	case link == nil:
		return nil
	case link.File():
		return &Action{ID: FileLinkActionID, Payload: link.Target()}
	case link.Target() != "":
		return &Action{ID: WebLinkActionID, Payload: link.Target()}
	}
	return nil
}
