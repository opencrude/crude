package filelink

import "testing"

func TestParseSourceReferences(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  Reference
	}{
		{"src/main.go", Reference{Path: "src/main.go"}},
		{"src/main.go:12", Reference{Path: "src/main.go", Line: 12}},
		{"src/main.go:12:3", Reference{Path: "src/main.go", Line: 12, Column: 3}},
		{"main.go:12:3", Reference{Path: "main.go", Line: 12, Column: 3}},
		{"src/main.go#L12-L20", Reference{Path: "src/main.go", Line: 12}},
		{"src/main.go#L12C3", Reference{Path: "src/main.go", Line: 12, Column: 3}},
		{"src/a%20b.go#L2", Reference{Path: "src/a b.go", Line: 2}},
		{"../README.md#intro", Reference{Path: "../README.md"}},
		{`C:\repo\main.go:12:3`, Reference{Path: `C:\repo\main.go`, Line: 12, Column: 3}},
		{"C:/repo/main.go#L12", Reference{Path: "C:/repo/main.go", Line: 12}},
		{"/tmp/سلام.go:2", Reference{Path: "/tmp/سلام.go", Line: 2}},
		{"Makefile", Reference{Path: "Makefile"}},
	} {
		got, ok := Parse(tc.input)
		if !ok || got != tc.want {
			t.Errorf("%q = %+v, %v; want %+v", tc.input, got, ok, tc.want)
		}
	}
	for _, input := range []string{
		"", "#anchor", "https://example.test/a", "mailto:x@example.test", "javascript:alert(1)",
		"file:///etc/passwd", "command:open", "//server/share", `\\server\share`,
		"src/a.go?run=1", "src/a.go:0", "src/a.go:-1", "src/a%0ab.go", "src/\x1bgo",
		"src/a\u202ego", "src/*.go", "src/a%zz.go", " src/a.go ",
	} {
		if got, ok := Parse(input); ok {
			t.Errorf("unsafe/non-file %q accepted as %+v", input, got)
		}
	}
}

func TestCandidatesDoNotLinkCommandsVersionsOrGlobs(t *testing.T) {
	for _, value := range []string{"x.go", "x.c", "a.py:2", "README.md", ".gitignore", "./go.mod", "src/main.go", "src/سلام.go:2", ".github/workflows/tui.yml", "src/a b.go", "src/Makefile", "./configure", "@types/node/index.d.ts", "app/(auth)/page.tsx", "src/a[b].go", "config.json", "main.go:12", "styles.css", "Dockerfile.dev", "docs/notes.txt", "docs/tools.parameters"} {
		if !Candidate(value) {
			t.Errorf("missed file %q", value)
		}
	}
	for _, value := range []string{"word", "v1.2.3", "a@b.com", "src/*.go", "a=b/c", "https://example.test/a", "and/or", "go test ./...", "go run ./src/main.go", "./app.py --check", "Ctrl+F/Ctrl+H",
		// Dotted code and prose are not files without a directory.
		"tools[10].parameters", "fmt.Println", "obj.method", "response.output_text", "i.e", "e.g", "self.name", "ui.FormatShortcut"} {
		if Candidate(value) {
			t.Errorf("non-file candidate %q", value)
		}
	}
}

func TestSlashProseNeedsFileEvidence(t *testing.T) {
	for _, s := range []string{"RTL/LTR", "Kitty/Sixel", "Linux/Windows/macOS", "Yes/No", "CI/CD", "HTTP/2", "a/B", "12/31/2026", "1/2.5", "Ctrl+C/Ctrl+V", "example.com/src/main.go", "--config=docs/a.go", `\alpha`, "foo=bar.go", "go test ./foo.go"} {
		if Candidate(s) {
			t.Errorf("inferred a file from %q", s)
		}
	}
	for _, s := range []string{"src/Makefile", "src/Dockerfile", "./Build", "../bin/run", "tools/run:5", "/etc/hosts", `C:\work\LICENSE`, "app/(auth)/page.tsx", ".github/workflows/test.yml", "src/README.md", "docs/v1.0/example.xyz"} {
		if !Candidate(s) {
			t.Errorf("lost %q", s)
		}
	}
	if _, ok := Parse("Kitty/Sixel"); !ok {
		t.Fatal("an explicitly authored link is not a guess")
	}
}

func TestAbsolutePathsNeedFileEvidence(t *testing.T) {
	for _, path := range []string{"/mnt/c", "/mnt/Z", "/media/usb", "/Volumes/Backup", "/usr/local/bin", "/home/user", `C:\work`, `D:\projects\src`, "/c", "/mnt/%63"} {
		if Candidate(path) {
			t.Errorf("inferred a file from %q", path)
		}
		if _, ok := Parse(path); !ok {
			t.Errorf("lost authored destination %q", path)
		}
	}
	for _, path := range []string{"/mnt/c/work/main.c", "/mnt/d/Makefile", "/etc/hosts", "/opt/tool:9", `D:\projects\LICENSE`, `C:\repo\run#L3`} {
		if !Candidate(path) {
			t.Errorf("lost file %q", path)
		}
	}
}

func BenchmarkParseSourceReference(b *testing.B) {
	for b.Loop() {
		Parse("tui/rendering/markdown.go:120:4")
	}
}
