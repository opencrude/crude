package webpage

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The page draws the shell with its own font, which has only the icons that
// scripts/webfont.sh found. An icon that came later shows as an empty box.
func TestTerminalFontHasEveryIconOfTheShell(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "crude-mono-icons.txt"))
	if err != nil {
		t.Fatal(err)
	}
	drawn := make(map[rune]bool)
	for line := range strings.Lines(string(data)) {
		code, err := strconv.ParseUint(strings.TrimSpace(line), 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		drawn[rune(code)] = true
	}
	escape := regexp.MustCompile(`\\u([0-9a-fA-F]{4})|\\U([0-9a-fA-F]{8})`)
	missing := make(map[rune]string)
	note := func(code rune, file string) {
		// The browser terminal draws the shapes from U+10F000 itself.
		private := code >= 0xE000 && code <= 0xF8FF || code >= 0xF0000 && code < 0x10F000
		if private && !drawn[code] {
			missing[code] = file
		}
	}
	root := filepath.Join("..", "..", "..", "tui")
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, r := range string(source) {
			note(r, path)
		}
		for _, match := range escape.FindAllStringSubmatch(string(source), -1) {
			code, err := strconv.ParseUint(match[1]+match[2], 16, 32)
			if err != nil {
				return err
			}
			note(rune(code), path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for code, file := range missing {
		lines = append(lines, "U+"+strings.ToUpper(strconv.FormatInt(int64(code), 16))+" in "+file)
	}
	if slices.Sort(lines); len(lines) > 0 {
		t.Fatalf("the font of the page lacks %d icons. Run scripts/webfont.sh:\n%s", len(lines), strings.Join(lines, "\n"))
	}
}
