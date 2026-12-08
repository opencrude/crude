package langserver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace/docsave"
)

// Freshness journeys against the installed servers of the major ecosystems.
// Opt in with CRUDE_TEST_LSP_FRESHNESS=1; CRUDE_TEST_LSP_FRESHNESS_ONLY=go,c
// limits the run. Each journey prints its measured times and fails on a
// result that comes back after a fix, a restart caused by Refresh, or a file
// that does not end with a current result. See docs/guides/validation.md.
type freshnessJourney struct {
	name, server       string
	files              map[string]string
	main, lib          string // relative paths
	mainError          string // full text of main with an error
	mainFixed          string // full text of main without an error
	savedError         string // error only a save shows (a build check); empty: mainError
	libBroken          string // lib text that breaks main (empty: no cross-file)
	libFixed           string
	init               time.Duration
	saveOnly           bool   // compiler finding, not available in unsaved editor analysis
	sparseCode         string // warning from a provider that reports only changed problem lists
	mayPushUnversioned bool   // this provider can report without source-version evidence
}

func freshnessJourneys() []freshnessJourney {
	return []freshnessJourney{
		{name: "go", server: "gopls", files: map[string]string{"go.mod": "module probe\n\ngo 1.22\n", "lib.go": "package probe\n\nfunc Answer() int { return 42 }\n", "main.go": "package probe\n\nvar X = Answer() + 1\n", "other.go": "package probe\n\nvar Y = Answer()\n"},
			main: "main.go", lib: "lib.go", mainError: "package probe\n\nvar X = Answer() + missing\n", mainFixed: "package probe\n\nvar X = Answer() + 1\n",
			libBroken: "package probe\n\nfunc Answer(n int) int { return n }\n", libFixed: "package probe\n\nfunc Answer() int { return 42 }\n", init: 30 * time.Second},
		// A src layout with tests beside it, as most packages have: the test
		// imports the package through pyright's automatic src search path.
		{name: "python", server: "pyright-langserver", files: map[string]string{"pyproject.toml": "[project]\nname='probe'\n", "src/probe/__init__.py": "", "src/probe/lib.py": "def answer() -> int:\n    return 42\n", "tests/test_main.py": "from probe.lib import answer\n\nx: int = answer() + 1\n"},
			main: "tests/test_main.py", lib: "src/probe/lib.py", mainError: "from probe.lib import answer\n\nx: int = answer() + missing\n", mainFixed: "from probe.lib import answer\n\nx: int = answer() + 1\n",
			libBroken: "def answer(n: int) -> int:\n    return n\n", libFixed: "def answer() -> int:\n    return 42\n", init: 30 * time.Second},
		{name: "typescript", server: "typescript-language-server", files: map[string]string{"tsconfig.json": "{\"compilerOptions\":{\"strict\":true,\"noEmit\":true}}\n", "package.json": "{\"name\":\"probe\",\"type\":\"module\"}\n", "lib.ts": "export function answer(): number { return 42; }\n", "main.ts": "import { answer } from \"./lib\";\nexport const x: number = answer() + 1;\n"},
			main: "main.ts", lib: "lib.ts", mainError: "import { answer } from \"./lib\";\nexport const x: number = answer() + missing;\n", mainFixed: "import { answer } from \"./lib\";\nexport const x: number = answer() + 1;\n",
			libBroken: "export function answer(n: number): number { return n; }\n", libFixed: "export function answer(): number { return 42; }\n", init: 30 * time.Second},
		{name: "bun-ts", server: "typescript-language-server", files: map[string]string{"bunfig.toml": "", "package.json": "{\"name\":\"probe\",\"module\":\"index.ts\",\"type\":\"module\"}\n", "tsconfig.json": "{\"compilerOptions\":{\"strict\":true,\"noEmit\":true,\"module\":\"Preserve\",\"moduleResolution\":\"bundler\",\"allowImportingTsExtensions\":true}}\n", "lib.ts": "export const answer = (): number => 42;\n", "index.ts": "import { answer } from \"./lib.ts\";\nexport const x: number = answer() + 1;\n"},
			main: "index.ts", lib: "lib.ts", mainError: "import { answer } from \"./lib.ts\";\nexport const x: number = answer() + missing;\n", mainFixed: "import { answer } from \"./lib.ts\";\nexport const x: number = answer() + 1;\n",
			libBroken: "export const answer = (n: number): number => n;\n", libFixed: "export const answer = (): number => 42;\n", init: 30 * time.Second},
		{name: "node-js", server: "typescript-language-server", files: map[string]string{"package.json": "{\"name\":\"probe\",\"type\":\"module\"}\n", "lib.js": "// @ts-check\n/** @returns {number} */\nexport function answer() { return 42; }\n", "main.js": "// @ts-check\nimport { answer } from \"./lib.js\";\n/** @type {number} */\nexport const x = answer() + 1;\n"},
			main: "main.js", lib: "lib.js", mainError: "// @ts-check\nimport { answer } from \"./lib.js\";\n/** @type {number} */\nexport const x = answer() + missing;\n", mainFixed: "// @ts-check\nimport { answer } from \"./lib.js\";\n/** @type {number} */\nexport const x = answer() + 1;\n",
			libBroken: "// @ts-check\n/** @param {number} n @returns {number} */\nexport function answer(n) { return n; }\n", libFixed: "// @ts-check\n/** @returns {number} */\nexport function answer() { return 42; }\n", init: 30 * time.Second},
		// The audit's layout: a crate deep inside a polyglot monorepo, and a
		// field error (E0609) rather than an undefined name.
		{name: "rust-nested", server: "rust-analyzer", saveOnly: true, files: map[string]string{"package.json": "{\"name\": \"atlas\", \"private\": true}\n", "README.md": "# Atlas\n",
			"engine/rust/ranker/Cargo.toml": "[package]\nname = \"ranker\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\n",
			"engine/rust/ranker/src/lib.rs": "pub mod model;\n", "engine/rust/ranker/src/model.rs": "pub struct Candidate {\n    pub clicks: u32,\n    pub views: u32,\n}\n\nimpl Candidate {\n    pub fn ctr(&self) -> f64 {\n        if self.views == 0 {\n            0.0\n        } else {\n            f64::from(self.clicks) / f64::from(self.views)\n        }\n    }\n}\n"},
			main: "engine/rust/ranker/src/model.rs", mainError: "pub struct Candidate {\n    pub clicks: u32,\n    pub views: u32,\n}\n\nimpl Candidate {\n    pub fn ctr(&self) -> f64 {\n        if self.views == 0 {\n            0.0\n        } else {\n            f64::from(self.clicks) / f64::from(self.view)\n        }\n    }\n}\n", mainFixed: "pub struct Candidate {\n    pub clicks: u32,\n    pub views: u32,\n}\n\nimpl Candidate {\n    pub fn ctr(&self) -> f64 {\n        if self.views == 0 {\n            0.0\n        } else {\n            f64::from(self.clicks) / f64::from(self.views)\n        }\n    }\n}\n", init: 90 * time.Second},
		{name: "rust", server: "rust-analyzer", files: map[string]string{"Cargo.toml": "[package]\nname = \"probe\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\n", "src/lib2.rs": "pub fn answer() -> i32 { 42 }\n", "src/main.rs": "mod lib2;\nfn main() { let x: i32 = lib2::answer() + 1; println!(\"{x}\"); }\n"},
			main: "src/main.rs", lib: "src/lib2.rs", mainError: "mod lib2;\nfn main() { let x: i32 = lib2::answer() + ; println!(\"{x}\"); }\n",
			savedError: "mod lib2;\nfn main() { let x: i32 = lib2::answer() + missing; println!(\"{x}\"); }\n", mainFixed: "mod lib2;\nfn main() { let x: i32 = lib2::answer() + 1; println!(\"{x}\"); }\n",
			libBroken: "pub fn answer(n: i32) -> i32 { n }\n", libFixed: "pub fn answer() -> i32 { 42 }\n", init: 90 * time.Second},
		{name: "c", server: "clangd", files: map[string]string{"compile_flags.txt": "-std=c11\n", "lib.h": "static inline int answer(void) { return 42; }\n", "main.c": "#include \"lib.h\"\nint main(void) { return answer() + 1; }\n"},
			main: "main.c", lib: "lib.h", mainError: "#include \"lib.h\"\nint main(void) { return answer() + missing; }\n", mainFixed: "#include \"lib.h\"\nint main(void) { return answer() + 1; }\n",
			libBroken: "static inline int answer(int n) { return n; }\n", libFixed: "static inline int answer(void) { return 42; }\n", init: 30 * time.Second},
		{name: "csharp", server: "csharp-ls", files: map[string]string{"probe.csproj": "<Project Sdk=\"Microsoft.NET.Sdk\">\n  <PropertyGroup>\n    <OutputType>Exe</OutputType>\n    <TargetFramework>{{dotnet}}</TargetFramework>\n  </PropertyGroup>\n</Project>\n", "Lib.cs": "static class Lib { public static int Answer() => 42; }\n", "Program.cs": "class Program { static int Main() => Lib.Answer() + 1; }\n"},
			main: "Program.cs", lib: "Lib.cs", mainError: "class Program { static int Main() => Lib.Answer() + missing; }\n", mainFixed: "class Program { static int Main() => Lib.Answer() + 1; }\n",
			libBroken: "static class Lib { public static int Answer(int n) => n; }\n", libFixed: "static class Lib { public static int Answer() => 42; }\n", init: 120 * time.Second},
		{name: "zig", server: "zls", mayPushUnversioned: true, files: map[string]string{"main.zig": "pub fn main() void {\n    const x: i32 = 1;\n    _ = x;\n}\n"},
			main: "main.zig", mainError: "pub fn main() void {\n    const x: i32 = 1\n    _ = x;\n}\n", mainFixed: "pub fn main() void {\n    const x: i32 = 1;\n    _ = x;\n}\n", init: 30 * time.Second},
		{name: "json", server: "vscode-json-language-server", files: map[string]string{"a.json": "{ \"a\": 1 }\n"},
			main: "a.json", mainError: "{ \"a\": 1,, }\n", mainFixed: "{ \"a\": 1 }\n", init: 30 * time.Second},
		{name: "yaml", server: "yaml-language-server", mayPushUnversioned: true, files: map[string]string{"a.yaml": "a: 1\n"},
			main: "a.yaml", mainError: "a: [1\n", mainFixed: "a: 1\n", init: 30 * time.Second},
		{name: "bash", server: "bash-language-server", files: map[string]string{"a.sh": "#!/bin/bash\necho ok\n"},
			main: "a.sh", mainError: "#!/bin/bash\nif then\n", mainFixed: "#!/bin/bash\necho ok\n", init: 30 * time.Second},
		{name: "html", server: "vscode-html-language-server", files: map[string]string{"a.html": "<style>a { color: red; }</style>\n"},
			main: "a.html", mainError: "<style>a { color: ; }</style>\n", mainFixed: "<style>a { color: red; }</style>\n", init: 30 * time.Second},
		{name: "css", server: "vscode-css-language-server", files: map[string]string{"a.css": "a { color: red; }\n"},
			main: "a.css", mainError: "a { color: red;\n", mainFixed: "a { color: red; }\n", init: 30 * time.Second},
		{name: "markdown", server: "marksman", sparseCode: "2", mayPushUnversioned: true, files: map[string]string{".marksman.toml": "", "a.md": "# A\n\nSee [b](#a).\n"},
			main: "a.md", mainError: "# A\n\nSee [b](missing.md).\n", mainFixed: "# A\n\nSee [b](#a).\n", init: 30 * time.Second},
	}
}

type journeyResult struct {
	fresh                insight.Freshness
	state                insight.State
	n, findings          int
	exact, project, have bool
	wire                 int
	id                   string
}

func observeJourney(m *Manager, path, warningCode string) journeyResult {
	d, ok := m.FileDiagnostics(path)
	o := journeyResult{have: ok && d.ID != "", fresh: d.Freshness, state: d.State, n: len(d.Diagnostics), exact: d.HasExactSource(), project: d.FromProjectCheck(), wire: d.WireVersion, id: d.ID}
	for _, x := range d.Diagnostics {
		if x.Severity == insight.DiagError || x.Severity == 0 ||
			warningCode != "" && x.Severity == insight.DiagWarning && x.Code == warningCode {
			o.findings++
		}
	}
	return o
}

func (o journeyResult) String() string {
	if !o.have {
		return fmt.Sprintf("none(%s)", o.state)
	}
	tag := "unversioned"
	if o.exact {
		tag = "exact"
	} else if o.project {
		tag = "project"
	}
	return fmt.Sprintf("%s(%s/%s) findings=%d n=%d", o.fresh, o.state, tag, o.findings, o.n)
}

func (o journeyResult) current() bool { return o.have && o.fresh == insight.FreshCurrent }

func TestFreshnessAcrossInstalledServers(t *testing.T) {
	if os.Getenv("CRUDE_TEST_LSP_FRESHNESS") != "1" {
		t.Skip("starts the installed language servers; set CRUDE_TEST_LSP_FRESHNESS=1")
	}
	only := os.Getenv("CRUDE_TEST_LSP_FRESHNESS_ONLY")
	var report []string
	var mu sync.Mutex
	for _, fx := range freshnessJourneys() {
		if only != "" && !strings.Contains(","+only+",", ","+fx.name+",") {
			continue
		}
		if _, err := exec.LookPath(fx.server); err != nil {
			report = append(report, fmt.Sprintf("%-10s SKIP (%s not installed)", fx.name, fx.server))
			continue
		}
		t.Run(fx.name, func(t *testing.T) {
			lines := runFreshnessJourney(t, fx)
			mu.Lock()
			report = append(report, lines...)
			mu.Unlock()
		})
	}
	sort.Strings(report)
	fmt.Println("==== FRESHNESS REPORT ====")
	for _, line := range report {
		fmt.Println(line)
	}
}

func runFreshnessJourney(t *testing.T, fx freshnessJourney) []string {
	root := t.TempDir()
	for name, text := range fx.files {
		text = strings.ReplaceAll(text, "{{dotnet}}", installedDotnetFramework())
		path := filepath.Join(root, name)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	main := filepath.Join(root, fx.main)
	lib := ""
	if fx.lib != "" {
		lib = filepath.Join(root, fx.lib)
	}
	m := New(nil)
	t.Cleanup(m.Close)
	src := probeSources(t, m, root)
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	cfg := setting.DefaultLSP()
	cfg.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(cfg)
	m.StartForWorkspace(root)
	m.RefreshAssembly()
	var out []string
	note := func(format string, args ...any) {
		line := fmt.Sprintf("%-10s %s", fx.name, fmt.Sprintf(format, args...))
		t.Log(line)
		out = append(out, line)
	}
	// Timeline recorder for resurrection detection.
	type event struct {
		at   time.Duration
		path string
		obs  journeyResult
	}
	var (
		recMu  sync.Mutex
		events []event
	)
	start := time.Now()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		last := map[string]string{}
		for {
			_, ch := m.Changed()
			for _, p := range []string{main, lib} {
				if p == "" {
					continue
				}
				o := observeJourney(m, p, fx.sparseCode)
				if s := o.String(); s != last[p] {
					last[p] = s
					recMu.Lock()
					events = append(events, event{time.Since(start), filepath.Base(p), o})
					recMu.Unlock()
				}
			}
			select {
			case <-ch:
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	defer func() { close(stop); <-done }()
	waitFor := func(limit time.Duration, cond func() bool) (time.Duration, bool) {
		began := time.Now()
		for time.Since(began) < limit {
			if cond() {
				return time.Since(began), true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return time.Since(began), cond()
	}
	ms := func(d time.Duration, ok bool) string {
		if !ok {
			return "NEVER"
		}
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	var libDoc, mainDoc string
	// writeClosed is another program writing a file whose editor view is
	// closed: the document service reloads a clean retained document from
	// disk (livedoc does), and the file watcher reports the change.
	writeClosed := func(path, docID, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if docID != "" {
			src.Edit(docID, text)
		}
	}
	if lib != "" {
		libDoc = src.Open(lib).ID
	}
	mainDoc = src.Open(main).ID
	observed := func(o journeyResult) bool {
		return o.current() || fx.mayPushUnversioned && o.have && o.fresh == insight.FreshUnverified
	}
	m.SetActiveFile(main)
	d, ok := waitFor(fx.init, func() bool { return observed(observeJourney(m, main, fx.sparseCode)) })
	note("A initial report after %s: %s", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	if !ok && observeJourney(m, main, fx.sparseCode).have {
		note("A health %+v", m.ServerHealthSnapshots())
		t.Errorf("%s: the first result never met the provider's evidence contract", fx.name)
		return out
	}
	if !ok {
		if fx.sparseCode == "" {
			t.Errorf("%s: the first result did not arrive", fx.name)
		}
		note("A no report for the initial source")
	}
	time.Sleep(1500 * time.Millisecond) // let initial analysis settle
	baseline := observeJourney(m, main, fx.sparseCode).findings
	if baseline != 0 {
		// A clean file with errors is a false problem in Problems.
		note("A clean main reports findings=%d", baseline)
		t.Errorf("%s: the server reported %d unexpected findings in a clean file", fx.name, baseline)
	}

	// B: introduce an error in the active file.
	src.Edit(mainDoc, fx.mainError)
	showFinding := func() bool {
		o := observeJourney(m, main, fx.sparseCode)
		return observed(o) && o.findings > baseline
	}
	if !fx.saveOnly {
		d, ok = waitFor(20*time.Second, showFinding)
		note("B finding appears in active file: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
		if !ok {
			t.Errorf("%s: the expected unsaved finding did not arrive", fx.name)
		}
	}
	if lib != "" {
		d, ok = waitFor(10*time.Second, func() bool { return observed(observeJourney(m, lib, fx.sparseCode)) })
		note("B other open file current again after edit: %s (%s)", ms(d, ok), observeJourney(m, lib, fx.sparseCode))
	}
	time.Sleep(1 * time.Second)
	// C: fix the error; it must clear and never come back.
	src.Edit(mainDoc, fx.mainFixed)
	fixAt := time.Since(start)
	d, ok = waitFor(20*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings <= baseline })
	note("C error clears in active file: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	if !ok && fx.sparseCode == "" {
		t.Errorf("%s: the repaired active file did not receive a current result", fx.name)
	}
	time.Sleep(3 * time.Second)
	recMu.Lock()
	resurrected := false
	for _, e := range events {
		if e.at > fixAt+d+10*time.Millisecond && e.path == filepath.Base(main) && e.obs.findings > baseline {
			resurrected = true
			note("C RESURRECTION at %dms: %s", e.at.Milliseconds(), e.obs)
			t.Errorf("%s: a fixed error came back", fx.name)
		}
	}
	recMu.Unlock()
	if !resurrected {
		note("C no resurrection over 3s")
	}
	// D: cross-file change in another open file.
	if lib != "" && fx.libBroken != "" {
		// Some servers (clangd) read a dependency from disk, so its unsaved
		// change reaches dependents only when it is saved; the product sends
		// the save and the watcher's change notice.
		saveLib := func(text string) {
			m.NotifyFileSave(t.Context(), lib, text, docsave.Manual, true)
			if err := os.WriteFile(lib, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			m.NotifyFileSave(t.Context(), lib, text, docsave.Manual, false)
			m.NotifyWatchedFilesChanged(t.Context(), lib, 2)
		}
		m.SetActiveFile(lib)
		src.Edit(libDoc, fx.libBroken)
		d, ok = waitFor(10*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings > baseline })
		note("D dependent open file shows error: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
		if !ok {
			saveLib(fx.libBroken)
			d, ok = waitFor(20*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings > baseline })
			note("D dependent open file shows error after saving the dependency: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
			if !ok {
				t.Errorf("%s: a dependent open file never showed the error of a saved dependency", fx.name)
			}
		}
		// clangd compares a dependency by size and whole-second modification
		// time, so a same-size fix saved in the same second as the break looks
		// unchanged to it. A person or agent saves a fix later than that.
		time.Sleep(1100 * time.Millisecond)
		src.Edit(libDoc, fx.libFixed)
		saveLib(fx.libFixed)
		d, ok = waitFor(20*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings <= baseline })
		note("D dependent open file clears: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
		if !ok {
			t.Errorf("%s: a dependent open file kept an error after its dependency was fixed", fx.name)
		}
		m.SetActiveFile(main)
	}
	// I: another program (an agent, git) writes an error into the open file
	// and the editor loads it. Servers that check on a save (rust-analyzer's
	// cargo check) must hear of it as a save.
	{
		written := fx.savedError
		if written == "" {
			written = fx.mainError
		}
		src.Edit(mainDoc, written)
		if err := os.WriteFile(main, []byte(written), 0o644); err != nil {
			t.Fatal(err)
		}
		m.NotifyWatchedFilesChanged(t.Context(), main, 2)
		m.NotifyFileSave(t.Context(), main, written, docsave.Manual, false)
		d, ok = waitFor(30*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings > baseline })
		note("I error written to the open file shows: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
		if !ok {
			t.Errorf("%s: an error that another program wrote into an open file never showed", fx.name)
		}
		src.Edit(mainDoc, fx.mainFixed)
		if err := os.WriteFile(main, []byte(fx.mainFixed), 0o644); err != nil {
			t.Fatal(err)
		}
		m.NotifyWatchedFilesChanged(t.Context(), main, 2)
		m.NotifyFileSave(t.Context(), main, fx.mainFixed, docsave.Manual, false)
		d, ok = waitFor(30*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings <= baseline })
		note("I fix written to the open file clears: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
		if !ok {
			t.Errorf("%s: a fix that another program wrote into an open file left the error", fx.name)
		}
	}
	// E: save an error, close its editor, then fix the file on disk. Some
	// servers report part of their problems only after a save (a build
	// check); the save goes through the same notices as the product.
	saved := fx.savedError
	if saved == "" {
		saved = fx.mainError
	}
	src.Edit(mainDoc, saved)
	m.NotifyFileSave(t.Context(), main, saved, docsave.Manual, true)
	if err := os.WriteFile(main, []byte(saved), 0o644); err != nil {
		t.Fatal(err)
	}
	m.NotifyFileSave(t.Context(), main, saved, docsave.Manual, false)
	d, ok = waitFor(60*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings > baseline })
	note("E saved finding visible: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	if !ok {
		t.Errorf("%s: the expected saved finding did not arrive", fx.name)
	}
	src.CloseView(main)
	time.Sleep(500 * time.Millisecond)
	note("E after closing the editor: %s", observeJourney(m, main, fx.sparseCode))
	writeClosed(main, mainDoc, fx.mainFixed)
	m.NotifyWatchedFilesChanged(t.Context(), main, 2)
	d, ok = waitFor(15*time.Second, func() bool {
		o := observeJourney(m, main, fx.sparseCode)
		return !o.have || observed(o) && o.findings <= baseline
	})
	note("E closed file fixed on disk clears: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	if !ok {
		t.Errorf("%s: a closed file fixed on disk kept its old error", fx.name)
	}
	if !ok {
		note("E stale row detail: %+v", func() string { b, _ := m.FileDiagnostics(main); return b.Detail }())
	}
	// G: another tool writes an error into the closed file. Problems must
	// show it although nobody opens the file: the lurking error.
	lurking := fx.savedError
	if lurking == "" {
		lurking = fx.mainError
	}
	writeClosed(main, mainDoc, lurking)
	m.NotifyWatchedFilesChanged(t.Context(), main, 2)
	d, ok = waitFor(30*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings > baseline })
	note("G error written to the closed file appears: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	if !ok {
		t.Errorf("%s: an error written to a closed file never showed", fx.name)
	}
	writeClosed(main, mainDoc, fx.mainFixed)
	m.NotifyWatchedFilesChanged(t.Context(), main, 2)
	d, ok = waitFor(30*time.Second, func() bool {
		o := observeJourney(m, main, fx.sparseCode)
		return !o.have || observed(o) && o.findings <= baseline
	})
	note("G closed file fixed again clears: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	if !ok {
		t.Errorf("%s: a closed file fixed on disk kept its error", fx.name)
	}
	// H: another tool breaks a closed dependency of the closed file. Problems
	// must show the error in the file that uses it, which nobody opens.
	if lib != "" && fx.libBroken != "" {
		src.CloseView(lib)
		time.Sleep(1100 * time.Millisecond) // see the clangd note in D
		writeClosed(lib, libDoc, fx.libBroken)
		m.NotifyWatchedFilesChanged(t.Context(), lib, 2)
		d, ok = waitFor(30*time.Second, func() bool { o := observeJourney(m, main, fx.sparseCode); return observed(o) && o.findings > baseline })
		note("H closed dependency breaks the closed file that uses it: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
		if !ok && fx.sparseCode == "" {
			t.Errorf("%s: a closed dependency broke a closed file and Problems never showed it", fx.name)
		}
		time.Sleep(1100 * time.Millisecond)
		writeClosed(lib, libDoc, fx.libFixed)
		m.NotifyWatchedFilesChanged(t.Context(), lib, 2)
		d, ok = waitFor(30*time.Second, func() bool {
			o := observeJourney(m, main, fx.sparseCode)
			return !o.have || observed(o) && o.findings <= baseline
		})
		note("H closed dependency fixed clears the closed file: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
		if !ok {
			t.Errorf("%s: a fixed closed dependency left its user's error", fx.name)
		}
		src.Open(lib)
	}
	// F: Refresh rechecks without restarting the servers.
	instances := map[string]string{}
	for _, h := range m.ServerHealthSnapshots() {
		instances[h.ID] = h.InstanceID
	}
	src.Open(main)
	m.SetActiveFile(main)
	d, ok = waitFor(15*time.Second, func() bool { return observed(observeJourney(m, main, fx.sparseCode)) })
	note("F reopened report: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	m.Recheck()
	note("F right after Refresh: %s", observeJourney(m, main, fx.sparseCode))
	d, ok = waitFor(15*time.Second, func() bool { return observed(observeJourney(m, main, fx.sparseCode)) })
	note("F report after Refresh: %s (%s)", ms(d, ok), observeJourney(m, main, fx.sparseCode))
	if !ok {
		if fx.mayPushUnversioned && !observeJourney(m, main, fx.sparseCode).current() {
			note("F the provider gave no confirmed answer; do not mark the file checked")
		} else {
			t.Errorf("%s: the file did not have a new report after Refresh", fx.name)
		}
	}
	restarted := 0
	for _, h := range m.ServerHealthSnapshots() {
		if old, ok := instances[h.ID]; ok && old != "" && old != h.InstanceID {
			restarted++
		}
	}
	note("F servers restarted by Refresh: %d", restarted)
	if restarted != 0 {
		t.Errorf("%s: Refresh restarted %d working servers", fx.name, restarted)
	}
	if lib != "" {
		d, ok = waitFor(15*time.Second, func() bool { return observed(observeJourney(m, lib, fx.sparseCode)) })
		note("F other open file report after Refresh: %s (%s)", ms(d, ok), observeJourney(m, lib, fx.sparseCode))
		if !ok {
			t.Errorf("%s: the other open file did not end current after Refresh", fx.name)
		}
	}
	return out
}

// installedDotnetFramework is the target framework of the newest installed
// .NET SDK, so that the C# journey compiles against reference assemblies
// that exist on this computer.
func installedDotnetFramework() string {
	out, err := exec.Command("dotnet", "--version").Output()
	if err != nil {
		return "net8.0"
	}
	major, _, _ := strings.Cut(strings.TrimSpace(string(out)), ".")
	return "net" + major + ".0"
}
