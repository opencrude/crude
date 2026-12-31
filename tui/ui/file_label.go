package ui

import (
	"net/url"
	"strings"

	"crude/internal/filelink"
	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// FileIcon resolves the icon for a known file, not a quoted path or prose.
// The shell's token set retains only a bounded working set of basenames.
func (ts *TokenSet) FileIcon(path string) (string, cell.Color) {
	if ts == nil || !ts.showFileIcons || path == "" {
		return "", cell.NoColor
	}
	name := fileicons.Base(path)
	if name == "" {
		return "", cell.NoColor
	}
	glyph, ok := ts.fileIcons[name]
	if !ok {
		glyph = fileicons.Glyph(name)
		const capacity = 512
		if ts.fileIcons == nil {
			ts.fileIcons = make(map[string]string)
		} else if len(ts.fileIcons) == capacity {
			clear(ts.fileIcons)
		}
		ts.fileIcons[strings.Clone(name)] = glyph
	}
	return glyph, ts.fileIconInk
}

// FileIconWidth includes the gap only when the glyph will be painted.
func (ts *TokenSet) FileIconWidth(path string) int {
	if glyph, _ := ts.FileIcon(path); glyph != "" {
		return rendering.VisibleWidth(glyph) + rendering.VisibleWidth(iconGap(ts))
	}
	return 0
}

// PaintFileIcon paints a whole icon and its gap. It leaves space for at least
// one label cell and returns the number of cells used. On selected fills the
// caller can supply contrast ink instead of the default icon color.
func (ts *TokenSet) PaintFileIcon(buf *surface.CellBuffer, x, y, width int, path string, ink, bg cell.Color) int {
	glyph, iconInk := ts.FileIcon(path)
	if glyph == "" {
		return 0
	}
	advance := ts.FileIconWidth(path)
	if advance >= width {
		return 0
	}
	if ink.IsDefault() {
		ink = iconInk
	}
	buf.WriteString(x, y, glyph, ink, bg, 0)
	return advance
}

// FileLabels binds a workspace's display paths to one renderer's icon cache.
// Targets, editor identities and the underlying source never use these labels.
type FileLabels struct {
	Paths  *rendering.ProjectPaths
	Tokens *TokenSet
}

// fileIconGap is the gap of an icon in a sentence. It keeps the icon with the
// first word of the path, in plain text and in Markdown.
func fileIconGap(icon string) string { return strings.ReplaceAll(IconSpace(icon), " ", "\u00a0") }

// File returns the path of a known file with its optional type glyph.
func (f FileLabels) File(path string) string {
	label := f.Paths.Relative(path)
	if icon, _ := f.Tokens.FileIcon(path); icon != "" {
		return icon + fileIconGap(icon) + label
	}
	return label
}

// LinkLabel supplies layout decoration separately from the copyable text.
// The link destination retains the full path and source coordinates.
func (f FileLabels) LinkLabel(target string) (prefix, label string) {
	ref, ok := filelink.Parse(target)
	if !ok {
		return "", target
	}
	label = f.Paths.Relative(target)
	if strings.Contains(target, "%") {
		// Check containment against the same decoded path the opener uses.
		// An encoded parent traversal must not look like a local file.
		label = target
		if f.Paths.Relative(ref.Path) != ref.Path {
			raw, fragment, hasFragment := strings.Cut(target, "#")
			if decoded, err := url.PathUnescape(raw); err == nil {
				label = f.Paths.Relative(decoded)
				if hasFragment {
					label += "#" + fragment
				}
			}
		}
	}
	if glyph, _ := f.Tokens.FileIcon(ref.Path); glyph != "" {
		prefix = glyph + fileIconGap(glyph)
	}
	return prefix, label
}

// TextLinks lays out the recognized links of read-only prose. Link ranges
// refer to the displayed text; their targets always refer to the input.
func (f FileLabels) TextLinks(text string) (string, []rendering.TextLink) {
	links := rendering.TextLinks(text)
	if len(links) == 0 || f.Paths == nil {
		return text, links
	}
	var out strings.Builder
	start := 0
	out.Grow(len(text))
	for i, l := range links {
		out.WriteString(text[start:l.Start])
		prefix, label := f.LinkLabel(l.Link.Target())
		out.WriteString(prefix)
		links[i].OriginalEnd = l.End
		links[i].Start = out.Len()
		out.WriteString(label)
		links[i].End = out.Len()
		start = l.End
	}
	out.WriteString(text[start:])
	return out.String(), links
}
