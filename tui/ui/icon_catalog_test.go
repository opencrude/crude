package ui

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"

	"crude/tui/fileicons"
	"crude/tui/theme"
)

// A command and its other entry points use the same picture. A plain palette
// keeps its own fallback letters. The rail owns the two shapes of Errand.
func TestSharedIconCatalog(t *testing.T) {
	registry := DefaultRegistry()
	// Aliases are intentional: a notebook kernel and MCP both connect.
	const retired = "\ue725\uea68\uf0eb\uea61"
	forbidden := retired
	for _, entry := range []struct {
		icon     ActionIcon
		want     string
		commands []ActionID
	}{
		{AgentIcon, "\U000f06a9", nil},
		{AddIcon, AddIcon.Nerd, []ActionID{"agent.newSession"}},
		{PersonIcon, "\uf007", []ActionID{"agent.newWith", "settings.accounts"}},
		{HistoryIcon, "\uf1da", []ActionID{"agents.previous", "agent.restore", "prompt.history", "history.open"}},
		{SkillsIcon, "\uf0d0", []ActionID{"settings.skills", "capabilities.pick"}},
		{MCPIcon, "\uf1e6", []ActionID{"settings.mcp", "capabilities.pick.mcp"}},
		{ConnectIcon, "\uf1e6", nil},
		{MemoryIcon, "\uf02d", []ActionID{"memory.browse"}},
		{DatabaseIcon, "\uf1c0", nil},
		{JobsIcon, "\uf0ae", []ActionID{"view.jobs"}},
		{BranchIcon, "\uf418", []ActionID{"view.activity.git", "edit.blame"}},
		{CommitIcon, "\ueafc", []ActionID{"git.history"}},
		{MergeIcon, "\ueafe", []ActionID{"git.conflicts"}},
		{CopyIcon, "\U000f018f", []ActionID{"app.copyLastAssistant"}},
		{PerformanceIcon, "\uf21e", []ActionID{"performance.open"}},
		{LightbulbIcon, "\U000f0335", []ActionID{"lsp.codeActions"}},
		{OpenFileIcon, "\uf15c", []ActionID{"pane.open-file"}},
		{FileIcon, "\uf15b", []ActionID{"file.newBuffer"}},
		{FolderIcon, "\uf07b", nil},
		{OpenFolderIcon, "\uf07c", []ActionID{"view.activity.workspaces"}},
		{PlanIcon, "\U000f014e", []ActionID{"plan.review"}},
		{WorkspaceIcon, "\uf0b1", []ActionID{"status.overview"}},
		{StorageIcon, "\uf0a0", []ActionID{"workspace.storage"}},
		{UsageIcon, "\uf200", []ActionID{"workspace.cost"}},
		{ReasoningIcon, "\U000f09d1", nil},
		{CheckCircleIcon, "\uf058", nil},
		{MessagesIcon, "\U000f0369", nil},
		{ErrandIcon, theme.WithFontGlyphs(theme.DefaultGlyphs(), true).Errand, []ActionID{"ai.suggest"}},
	} {
		if entry.icon.Nerd != entry.want {
			t.Errorf("icon %q, want %q", entry.icon.Nerd, entry.want)
		}
		for _, id := range entry.commands {
			if cmd := registry.Get(id); cmd == nil || cmd.Icon.Nerd != entry.want {
				t.Errorf("%s: expected icon %q", id, entry.want)
			}
		}
		large := LargeIcon(entry.icon.Nerd, LargeIconMark)
		if glyph, ok := strings.CutSuffix(large, LargeIconMark); !ok || !IsIcon(glyph) {
			t.Errorf("no large icon for %q", entry.want)
		}
		// The idle star comes from the same theme table as the working star.
		if entry.icon != ErrandIcon {
			forbidden += entry.want
		}
	}
	// The stack of the chats is a logo of two cells in a terminal. A phone's tab
	// bar and its empty pages draw it as large as the icons beside it.
	if logo := fileicons.AgentLogo("chat"); !IsLargeIcon(logo) || LargeIcon(logo, LargeIconMark) != chatStackGlyph+LargeIconMark {
		t.Errorf("the chat icon %q has no large form", logo)
	}
	// Check both escaped and pasted glyphs, in strings as well as rune literals.
	tree := os.DirFS("..")
	err := fs.WalkDir(tree, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "fileicons" {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		switch path {
		case "ui/icon_button.go", "ui/action_registry.go", "ui/phone.go", "rendering/width.go": // icon owners and width calibration
			return nil
		}
		src, err := fs.ReadFile(tree, path)
		if err != nil {
			return err
		}
		file := token.NewFileSet().AddFile(path, -1, len(src))
		var scan scanner.Scanner
		scan.Init(file, src, nil, 0)
		for {
			pos, tok, lit := scan.Scan()
			if tok == token.EOF {
				return nil
			}
			if tok != token.STRING && tok != token.CHAR {
				continue
			}
			value, err := strconv.Unquote(lit)
			if err != nil {
				return err
			}
			if strings.ContainsAny(value, forbidden) || path != "theme/tokens.go" && strings.Contains(value, ErrandIcon.Nerd) {
				t.Errorf("%s: literal icon %q; use a named ui icon", file.Position(pos), value)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}
