// This file implements the icon system with NerdFont file-type icons
// and Unicode fallback auto-detection. The IconResolver detects
// whether the terminal supports NerdFont glyphs and selects the
// appropriate icon set.

package filetree

import (
	"crude/tui/fileicons"
	"image/color"

	"crude/tui/theme"
)

// ---------------------------------------------------------------------------
// IconResult
// ---------------------------------------------------------------------------

// IconResult holds the resolved icon string and its suggested color.
// The Color is an image/color.Color (typically from lipgloss.Color("…"))
// that callers can pass to lipgloss.NewStyle().Foreground(icon.Color).
type IconResult struct {
	// Icon is the icon character(s): either a NerdFont glyph or
	// a Unicode/ASCII fallback.
	Icon string

	// Color is the suggested color for the icon.
	// It may be nil, in which case the caller should use a default.
	Color color.Color
}

// ---------------------------------------------------------------------------
// IconResolver
// ---------------------------------------------------------------------------

// IconResolver resolves file and directory names to icon strings.
// It supports NerdFont ("nf") icons and a Unicode/ASCII fallback set.
//
// NerdFont detection is automatic by default and can be overridden
// via the UseNerdFont field.
type IconResolver struct {
	// UseNerdFont controls whether NerdFont codepoints are emitted.
	// When false, the Unicode fallback set is used instead.
	UseNerdFont bool

	// Glyphs is the expand/collapse glyph table used by the non-NerdFont
	// directory fallback. Defaults to theme.DefaultGlyphs(); themes may
	// override via SetGlyphs.
	Glyphs theme.Glyphs

	// DirColor is the color for directory icons.
	// Defaults to iconColorDir if nil/not set.
	DirColor color.Color

	// FileColor is the color for file icons.
	// Defaults to iconColorFile if nil/not set.
	FileColor color.Color

	// SymlinkColor is the color for symlink icons.
	// Defaults to iconColorSymlink if nil/not set.
	SymlinkColor color.Color
}

// NewIconResolver creates an IconResolver with auto-detection.
// NerdFont support is detected from the terminal environment;
// callers can override by setting r.UseNerdFont after construction.
func NewIconResolver() *IconResolver {
	return &IconResolver{
		UseNerdFont:  fileicons.NerdFont(nil),
		Glyphs:       theme.DefaultGlyphs(),
		DirColor:     iconColorDir,
		FileColor:    iconColorFile,
		SymlinkColor: iconColorSymlink,
	}
}

// SetGlyphs overrides the expand/collapse glyph tokens used by the
// non-NerdFont directory fallback. An empty value restores the defaults.
func (r *IconResolver) SetGlyphs(g theme.Glyphs) {
	r.Glyphs = g
}

// expandedGlyph returns the expand/collapse glyph for a directory state.
func (r *IconResolver) expandedGlyph(expanded bool) string {
	g := r.Glyphs
	if g.TreeExpanded == "" {
		g.TreeExpanded = "▾"
	}
	if g.TreeCollapsed == "" {
		g.TreeCollapsed = "▸"
	}
	if expanded {
		return g.TreeExpanded
	}
	return g.TreeCollapsed
}

// ApplyTheme applies the active theme's icon colors and Nerd Font preference.
// An explicit preference wins; otherwise terminal auto-detection remains the
// authority so one workspace setting does not invent platform-specific policy.
func (r *IconResolver) ApplyTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	colors := &th.Tree.Colors
	if colors.IconDir != nil {
		r.DirColor = colors.IconDir
	}
	if colors.IconFile != nil {
		r.FileColor = colors.IconFile
	}
	if colors.IconSymlink != nil {
		r.SymlinkColor = colors.IconSymlink
	}
	r.UseNerdFont = fileicons.NerdFont(th.Tree.Config.UseNerdFont)
}

// ResolveIcon returns the IconResult for the given file entry.
//
//	name:      the file or directory name (e.g. "main.go", "Dockerfile")
//	isDir:     true if the entry is a directory
//	isSymlink: true if the entry is a symbolic link
//	isExpanded: for directories, true if the directory is expanded/open
func (r *IconResolver) ResolveIcon(name string, isDir, isSymlink, isExpanded bool) IconResult {
	if isDir {
		return r.dirIcon(isExpanded)
	}
	if isSymlink {
		return r.symlinkIcon()
	}
	return r.fileIcon(name)
}

// dirIcon returns the icon for a directory entry.
func (r *IconResolver) dirIcon(expanded bool) IconResult {
	if r.UseNerdFont {
		if expanded {
			// nf-fa-folder_open
			return IconResult{Icon: fileicons.OpenFolder, Color: r.DirColor}
		}
		// nf-fa-folder
		return IconResult{Icon: fileicons.Folder, Color: r.DirColor}
	}
	if expanded {
		return IconResult{Icon: r.expandedGlyph(true), Color: r.DirColor}
	}
	return IconResult{Icon: r.expandedGlyph(false), Color: r.DirColor}
}

// symlinkIcon returns the icon for a symbolic link.
func (r *IconResolver) symlinkIcon() IconResult {
	if r.UseNerdFont {
		// nf-oct-file_symlink_file
		return IconResult{Icon: "\uf481", Color: r.SymlinkColor}
	}
	return IconResult{Icon: "@", Color: r.SymlinkColor}
}

func (r *IconResolver) fileIcon(name string) IconResult {
	glyph := ""
	if r.UseNerdFont {
		glyph = fileicons.Glyph(name)
	}
	return IconResult{Icon: glyph, Color: r.FileColor}
}

// ---------------------------------------------------------------------------
// Icon color constants
// ---------------------------------------------------------------------------

var (
	// iconColorDir is the suggested color for directory icons.
	// Defaults from theme.DefaultDark().Tree; ApplyTheme overrides at runtime.
	iconColorDir color.Color = theme.DefaultDark().Tree.Colors.IconDir

	// iconColorFile is the suggested color for regular file icons.
	iconColorFile color.Color = theme.DefaultDark().Tree.Colors.IconFile

	// iconColorSymlink is the suggested color for symlink icons.
	iconColorSymlink color.Color = theme.DefaultDark().Tree.Colors.IconSymlink
)
