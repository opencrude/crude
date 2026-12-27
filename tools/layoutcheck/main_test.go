package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRepositoryFollowsTheLayoutRules(t *testing.T) {
	findings, err := run(filepath.Join("..", ".."), allowData)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) > 0 {
		var out bytes.Buffer
		report(&out, findings)
		t.Fatalf("the repository breaks the layout rules:\n%s", out.String())
	}
}

// rules returns "RULE place" for each finding, in order.
func rules(c *checker) []string {
	var out []string
	for _, f := range c.findings {
		out = append(out, f.rule+" "+f.place)
	}
	return out
}

func TestTreeRulesReportTheFileAndTheRule(t *testing.T) {
	c := newChecker(".")
	c.files = []string{
		"main.go",
		"widgets/widget.go",                     // not a top-level entry
		"agent/helper.go",                       // file in a group folder
		"core/internal/worker.go",               // private packages also need a named owner
		"tui/desktopnotify/toast.go.5086887",    // editor copy
		"tui/ui/findReplace.go",                 // mixedCaps file name
		"third_party/upstream/CRUDE.md",         // fine
		"third_party/upstream/LICENSE",          // fine
		"third_party/fork/LICENSE",              // no CRUDE.md
		"third_party/fork/CRUDE_FORK.md",        // wrong note name
		"tui/ui/testdata/ignoredName_Here.go",   // fixtures are exempt
		"internal/logger/logger.go",             // fine
		"third_party/upstream/someFile_Name.go", // vendored code is exempt
		"agent/turnloop/util.go",                // catch-all name
		"agent/toolstore/helpers_test.go",       // test fixtures may share a file
	}
	c.checkTree()
	c.checkThirdParty()
	got := strings.Join(rules(c), "\n")
	for _, want := range []string{
		"LAYOUT-TOP widgets",
		"LAYOUT-GROUP agent/helper.go",
		"LAYOUT-GROUP core/internal/worker.go",
		"FILE-STRAY tui/desktopnotify/toast.go.5086887",
		"FILE-NAME tui/ui/findReplace.go",
		"THIRD-PARTY third_party/fork",
		"THIRD-PARTY third_party/fork/CRUDE_FORK.md",
		"FILE-NAME agent/turnloop/util.go",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"testdata", "third_party/upstream", "internal/logger", "helpers_test.go"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("reported %q:\n%s", unwanted, got)
		}
	}
	for _, f := range c.findings {
		if f.rule == "FILE-NAME" && f.place == "tui/ui/findReplace.go" && !strings.Contains(f.fix, "find_replace.go") {
			t.Errorf("FILE-NAME fix does not suggest the new name: %q", f.fix)
		}
	}
}

func TestPlatformFilesNameTheirPlatform(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		bad       bool
	}{
		{"backend_linux.go", "//go:build linux\n\npackage p\n", false},
		{"backend_other.go", "//go:build !linux && !windows\n\npackage p\n", false},
		{"engine_nocgo.go", "//go:build !cgo\n\npackage p\n", false},
		{"darwin.go", "//go:build darwin\n\npackage p\n", true},        // no underscore: no constraint
		{"unsupported.go", "//go:build !windows\n\npackage p\n", true}, // says nothing about the platform
		{"icon.go", "package p\n", false},                              // not platform code
		{"cancel_e2e_test.go", "//go:build linux\n\npackage p\n", false},
	} {
		c := newChecker(".")
		c.checkPlatform("pkg/"+tc.name, tc.name, []byte(tc.src))
		if got := len(c.findings) > 0; got != tc.bad {
			t.Errorf("%s: reported=%v, want %v (%v)", tc.name, got, tc.bad, rules(c))
		}
	}
}

func TestExportedNamesDoNotRepeatThePackage(t *testing.T) {
	src := `package plan

import "crude/types/setting"

type Plan struct{}         // the package's own type: allowed (ring.Ring)
type PlanStatus string     // repeats
type Planner interface{}   // a different word: allowed
func NewPlan() *Plan       { return nil }
func PlanTitle() string    { return "" } // repeats
func (p *Plan) GetOwner() string { return "" } // getter
func GetDefault() int      { return 0 }       // getter
func Getaway() int         { return 0 }       // not a getter
type Store = setting.Store // alias
var PlanLimit = 3          // repeats
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "agent/plan/model.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := newChecker(".")
	c.checkDecls(fset, f, "agent/plan/model.go", "plan")
	var got []string
	for _, f := range c.findings {
		got = append(got, f.rule+" "+f.name)
	}
	want := "NAME-REPEAT PlanStatus\nNAME-REPEAT PlanTitle\nNAME-GETTER Plan.GetOwner\nNAME-GETTER GetDefault\nNAME-ALIAS Store\nNAME-REPEAT PlanLimit"
	if strings.Join(got, "\n") != want {
		t.Fatalf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}
	if fix := c.findings[0].fix; !strings.Contains(fix, "Rename it to Status") {
		t.Fatalf("NAME-REPEAT fix = %q", fix)
	}
}

func TestPackageRules(t *testing.T) {
	c := newChecker(".")
	c.checkName(&pkg{ImportPath: "crude/lsp/client", Name: "lspclient"}, "lsp/client", "client")
	c.checkName(&pkg{ImportPath: "crude/types", Name: "types"}, "types", "types")
	c.checkName(&pkg{ImportPath: "crude/text/tab_writer", Name: "tab_writer"}, "text/tab_writer", "tab_writer")
	c.checkName(&pkg{ImportPath: "crude/cmd/tool", Name: "main"}, "cmd/tool", "tool")
	got := strings.Join(rules(c), "\n")
	want := "NAME-FOLDER lsp/client\nNAME-MEANING types\nNAME-PACKAGE text/tab_writer"
	if got != want {
		t.Fatalf("findings:\n%s\nwant:\n%s", got, want)
	}
}

func TestChildPackagesBelongToTheirParent(t *testing.T) {
	c := newChecker(".")
	for _, p := range []*pkg{
		{ImportPath: "crude/core", Name: "core", Imports: []string{"crude/core/wire"}},
		{ImportPath: "crude/core/wire", Name: "wire"},                                           // part: the parent imports it
		{ImportPath: "crude/core/client", Name: "client", Imports: []string{"crude/core/wire"}}, // extension: builds on a part
		{ImportPath: "crude/core/wiretest", Name: "wiretest", Imports: []string{"crude/core"}},  // extension: builds on the parent
		{ImportPath: "crude/core/memory", Name: "memory"},                                       // unrelated
	} {
		c.pkgs[p.ImportPath] = p
	}
	c.checkChildren(c.pkgs["crude/core"], "core")
	if got := strings.Join(rules(c), "\n"); got != "LAYOUT-CHILD core/memory" {
		t.Fatalf("findings:\n%s", got)
	}
}

func TestDependencyDirectionIncludesInactivePlatformFiles(t *testing.T) {
	for _, tt := range []struct {
		path, dep, rule string
	}{
		{"internal/retry", "internal/logger", ""},
		{"internal/bad", "core/corewire", "LAYOUT-INTERNAL"},
		{"app/internal/releaseupdate", "core/coreprotocol", ""},
		{"app/internal/releaseupdate", "core", "LAYOUT-OWNER"},
		{"app/internal/releaseupdate", "workspace/fileio", "LAYOUT-OWNER"},
		{"app/internal/webclient", "core/remotelink", ""},
		{"app/internal/pagebridge", "core/remotelink", ""},
		{"app/internal/pagebridge", "core/shellport/remote", "LAYOUT-OWNER"},
		{"app/deviceshell", "core/shellport/remote", ""},
		{"app/internal/webclient", "core/shellport/remote", "LAYOUT-OWNER"},
		{"app/internal/webclient", "lsp/lspclient/lspclienttest", "LAYOUT-OWNER"},
		{"core/internal/filewatch", "workspace/fileio", ""},
		{"core/internal/filewatch", "workspace", "LAYOUT-OWNER"},
		{"core/internal/receipts", "core/shellport", "LAYOUT-OWNER"},
		{"core/internal/gitservice", "workspace/gitrepo", ""},
		{"core/internal/gitservice", "workspace", "LAYOUT-OWNER"},
		{"core/internal/rpccall", "core/corewire", ""},
		{"core/internal/rpccall", "core", "LAYOUT-OWNER"},
		{"core", "tui/viewmodel", "LAYOUT-OWNER"},
		{"workspace/terminalruntime", "workspace/commandrun", ""},
		{"workspace/terminalruntime", "tui/screens/shellterm", "LAYOUT-OWNER"},
		{"workspace/commandrun", "core/coreprotocol", "LAYOUT-OWNER"},
		{"workspace/gitrepo", "workspace/fileio", ""},
		{"workspace/gitrepo", "workspace", "LAYOUT-OWNER"},
		{"workspace/gitrepo", "agent/session", "LAYOUT-OWNER"},
		{"workspace/docsave", "workspace/fileio", ""},
		{"workspace/docsave", "workspace", "LAYOUT-OWNER"},
		{"workspace/docsave", "agent/session", "LAYOUT-OWNER"},
		{"workspace/transcript", "agent/tools", ""},
		{"workspace/transcript", "agent/session", "LAYOUT-OWNER"},
		{"workspace/transcript", "workspace", "LAYOUT-OWNER"},
		{"workspace/historyruntime", "workspace/localhistory", ""},
		{"workspace/historyruntime", "agent/session", "LAYOUT-OWNER"},
		{"workspace/projectcontext", "workspace", "LAYOUT-OWNER"},
		{"workspace/projectstore", "workspace/fileio", ""},
		{"workspace/projectstore", "workspace", "LAYOUT-OWNER"},
		{"workspace/workstatus", "workspace/commandrun", ""},
		{"workspace/workstatus", "workspace", "LAYOUT-OWNER"},
		{"core/remoteaccess", "core/corewire", ""},
		{"core/remoteaccess", "core", "LAYOUT-OWNER"},
		{"tui/viewstate", "tui/viewmodel", "LAYOUT-OWNER"},
		{"tui/placenav", "tui/window", ""},
		{"tui/placenav", "core/coreclient", "LAYOUT-OWNER"},
		{"agent/planevidence", "agent/worktree", ""},
		{"agent/planevidence", "agent/session", "LAYOUT-OWNER"},
		{"workspace/langserver", "lsp/lspclient", ""},
		{"workspace/langserver", "workspace", "LAYOUT-OWNER"},
		{"workspace/langserver", "agent/session", "LAYOUT-OWNER"},
		{"workspace/langserver", "app", "LAYOUT-OWNER"},
		{"workspace/promptrefs", "agent/sessiondb", ""},
		{"workspace/promptrefs", "workspace", "LAYOUT-OWNER"},
		{"workspace/promptrefs", "agent/session", "LAYOUT-OWNER"},
		{"workspace/langserver", "lsp/lspclient/lspclienttest", "LAYOUT-OWNER"},
		{"lsp/lspclient/lspclienttest", "lsp/lspclient", ""},
		{"lsp/lspclient/lspclienttest", "workspace/langserver", "LAYOUT-OWNER"},
		{"tui/agentnav", "workspace", ""},
		{"tui/agentnav", "core/shellport", "LAYOUT-OWNER"},
	} {
		t.Run(tt.path+"→"+tt.dep, func(t *testing.T) {
			dir := t.TempDir()
			name := path.Base(tt.path)
			// A GoFiles/Imports-only check never sees this variant.
			const platform = "backend_windows.go"
			src := "// Package " + name + " is a fixture.\npackage " + name + "\nimport _ \"crude/" + tt.dep + "\"\n"
			if err := os.WriteFile(filepath.Join(dir, platform), []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
			c := newChecker(dir)
			c.checkFiles(&pkg{Name: name, Dir: dir, IgnoredGoFiles: []string{platform}}, tt.path, name)
			if tt.rule == "" {
				if len(c.findings) != 0 {
					t.Fatalf("allowed dependency: %v", c.findings)
				}
			} else if len(c.findings) != 1 || c.findings[0].rule != tt.rule ||
				c.findings[0].place != tt.path+"/"+platform+":3" || c.findings[0].name != tt.dep {
				t.Fatalf("want %s at the import of %s, got %v", tt.rule, tt.dep, c.findings)
			}
		})
	}
}

func TestAppFixturesDoNotPromoteTheWholeShell(t *testing.T) {
	c := newChecker(t.TempDir())
	file := "tui/viewmodel/probe_windows_test.go"
	c.files = []string{file}
	path := filepath.Join(c.root, file)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`package viewmodel
type wrapper struct{ *App }
type value struct{ App }
type view struct{ captureShell }
type other struct { App *App }
`), 0600); err != nil {
		t.Fatal(err)
	}
	c.checkAppFixtures()
	if got := strings.Join(rules(c), "\n"); got != "LAYOUT-FIXTURE "+file+":2\nLAYOUT-FIXTURE "+file+":3" {
		t.Fatal(got)
	}
}

func TestNativePseudoConsoleHasOneOwner(t *testing.T) {
	dir := t.TempDir()
	src := `package p
import win "golang.org/x/sys/windows"
func spawn() { _ = win.CreatePseudoConsole; _ = win.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE }
`
	c := newChecker(dir)
	c.files = []string{"internal/conpty/console_windows.go", "tools/shellprobe/main_windows.go"}
	for _, file := range c.files {
		p := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c.checkNativeOwners()
	want := "LAYOUT-NATIVE tools/shellprobe/main_windows.go:3\nLAYOUT-NATIVE tools/shellprobe/main_windows.go:3"
	if got := strings.Join(rules(c), "\n"); got != want {
		t.Fatalf("findings:\n%s\nwant:\n%s", got, want)
	}
}

func TestAllowListExcusesOnceAndFailsWhenStale(t *testing.T) {
	allow, err := parseAllow("# comment\nFILE-STRAY\ttui/keep.go.1\t-\tA reviewed reason.\nFILE-STRAY\tgone.go.1\t-\tStale.\n")
	if err != nil {
		t.Fatal(err)
	}
	c := newChecker(".")
	c.allow = allow
	c.files = []string{"tui/keep.go.1", "main.go"}
	c.checkTree()
	c.checkAllowUsed()
	got := strings.Join(rules(c), "\n")
	if got != "ALLOW-UNUSED tools/layoutcheck/allow.txt" {
		t.Fatalf("findings:\n%s", got)
	}
	if _, err := parseAllow("FILE-STRAY\tx\t-\t\n"); err == nil {
		t.Fatal("an exception without a reason was accepted")
	}
}

func TestReportNamesTheFixAndTheRuleSection(t *testing.T) {
	var out bytes.Buffer
	code := report(&out, []finding{{rule: "NAME-REPEAT", place: "agent/plan/model.go:16", name: "PlanStatus",
		message: "plan.PlanStatus repeats the package name", fix: "Rename it to Status; callers already write plan."}})
	want := "agent/plan/model.go:16: NAME-REPEAT: plan.PlanStatus repeats the package name\n" +
		"    fix: Rename it to Status; callers already write plan.\n" +
		"    rule: docs/reference/code-layout.md#name-repeat\n"
	if code != 1 || !strings.HasPrefix(out.String(), want) {
		t.Fatalf("code=%d output:\n%s", code, out.String())
	}
	out.Reset()
	if report(&out, nil) != 0 || out.String() != "layoutcheck: OK\n" {
		t.Fatalf("clean report = %q", out.String())
	}
}

// Every rule the gate can report links to a section that explains it.
func TestEveryRuleHasAReferenceSection(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(reference)))
	if err != nil {
		t.Fatal(err)
	}
	ids := regexp.MustCompile(`(?:c\.add\(|finding\{)"([A-Z]+-[A-Z]+)"`).FindAllSubmatch(src, -1)
	if len(ids) < 10 {
		t.Fatalf("found only %d rule IDs in main.go", len(ids))
	}
	for _, m := range ids {
		anchor := `<a id="` + strings.ToLower(string(m[1])) + `"></a>`
		if !bytes.Contains(doc, []byte(anchor)) {
			t.Errorf("%s has no section in %s (want %s)", m[1], reference, anchor)
		}
	}
}

func TestOnlyOwnersWatchTheDisk(t *testing.T) {
	for rel, want := range map[string]int{"core/internal/filewatch": 0, "workspace/livedoc": 0, "tui/editor": 1, "workspace/historyruntime": 1} {
		c := newChecker(t.TempDir())
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "watch.go", "package p\nimport \"github.com/fsnotify/fsnotify\"\n", parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		c.checkImports(fset, f, rel+"/watch.go", rel)
		if got := rules(c); len(got) != want || want == 1 && !strings.HasPrefix(got[0], "LAYOUT-WATCH") {
			t.Errorf("%s: %v", rel, got)
		}
	}
}
