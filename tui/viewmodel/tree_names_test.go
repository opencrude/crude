package viewmodel

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/tui/filetree"
	"crude/workspace/fileops"
)

// strangeNames are names that people, programs and archives really make, and
// names that try to break a terminal, a parser or a shell. The system refuses
// some of them; the test then goes on without them.
var strangeNames = []string{
	"two words", " leading space", "double  space", "tab\there", "new\nline", "cr\rhere", "bell\a", "esc\x1b[31mred", "title\x1b]0;x\a", "nul-like\x01\x02", "del\x7f", "del\x7f\u0301accent", "\x01\u200d\u0301", "c1\u009b31m",
	"-rf", "--help", "~", "$HOME", "`id`", "$(id)", "a;b", "a&b", "a|b", "a>b", "a<b", "a*b", "a?b", "a\"b", "a'b", "%2e%2e", "%PATH%", "!x!", "#hash", "@{u}", "[brackets]", "{braces}", "back\\slash", "colon:name", "comma,semi;",
	"...", ".hidden", "..hidden", "trailing.", "trailing ", ".gitignore ", "name.", "a.b.c.d", "noext", ".",
	"CON", "con.txt", "NUL", "nul.tar.gz", "AUX", "COM1", "LPT9.md", "PRN",
	"Case", "case", "CASE", "ß", "SS", "ı", "İ", "K", // the last one is the Kelvin sign
	"é", "e\u0301", "Å", "A\u030a", "한글", "\u1112\u1161\u11ab\u1100\u1173\u11af", "ﬁle", "file", "日本語.txt", "العربية.md", "עברית", "ab\u202etxt.exe", "\u2066iso\u2069", "\u200bzero", "zero\u200dwidth", "\ufeffbom", "nb\u00a0sp", "\u3000wide",
	"👩‍👩‍👧‍👦", "🏳️‍🌈", "🇳🇱", "e" + strings.Repeat("\u0301", 40), "𝔘𝔫𝔦", "\U000e0041tag", "\ufffd", "\uffff",
	"bad\xffbyte", "\xfe\xff", "half\xe2\x82", "over\xc0\xaf", "lone\xed\xa0\x80", "latin\xe9.txt",
	strings.Repeat("x", 255), strings.Repeat("é", 127), strings.Repeat("語", 85), strings.Repeat("長", 200), strings.Repeat("y", 251) + ".txt",
}

// mixedNames joins pieces of strange names at random.
func mixedNames(random *rand.Rand, count int) []string {
	names := make([]string, 0, count)
	for range count {
		var b strings.Builder
		for range 1 + random.IntN(4) {
			piece := strangeNames[random.IntN(len(strangeNames))]
			from := random.IntN(len(piece))
			b.WriteString(piece[from:min(len(piece), from+1+random.IntN(12))]) // cuts characters in half too
		}
		names = append(names, b.String())
	}
	return names
}

// putName makes an entry as another program does. It reports whether the
// folder then has exactly this name; the system can refuse or change it.
func putName(dir, name string, folder bool) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") || runtime.GOOS == "windows" && strings.Contains(name, `\`) {
		return false
	}
	path := dir + string(filepath.Separator) + name
	if folder {
		if os.Mkdir(path, 0o755) != nil {
			return false
		}
	} else if os.WriteFile(path, []byte("text of it\n"), 0o600) != nil {
		return false
	}
	return hasName(dir, name)
}

func hasName(dir, name string) bool {
	entries, _ := os.ReadDir(dir)
	return slices.ContainsFunc(entries, func(entry os.DirEntry) bool { return entry.Name() == name })
}

// paintedSafely looks for text of a name that reaches the terminal as a
// command, and for a name that leaves its row.
func paintedSafely(app *App) string {
	const width, height = 60, 400
	buf := app.tree.screen.PaintTestBuffer(width, height)
	for y := range height {
		for x := range width {
			cell := buf.Get(x, y)
			for _, r := range string(cell.Char) + cell.Content {
				if r != 0 && unicode.IsControl(r) {
					return fmt.Sprintf("cell %d,%d holds %q", x, y, r)
				}
			}
		}
	}
	frame := app.View().RenderContent()
	if !utf8.ValidString(frame) {
		return "the frame is not valid text"
	}
	for _, sequence := range []string{"\x1b]0;x", "\a", "\r"} {
		if strings.Contains(frame, sequence) {
			return fmt.Sprintf("the frame holds %q of a file name", sequence)
		}
	}
	return ""
}

// Whatever names other programs give to files, the tree, its search and Git
// show exactly what is on disk, and nothing in a name reaches the terminal.
func TestTreeShowsStrangeNames(t *testing.T) {
	root, err := filepath.EvalSymlinks(newGitRepoFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	seed := uint64(time.Now().UnixNano())
	if value := os.Getenv("CRUDE_SYNC_SEED"); value != "" {
		_, _ = fmt.Sscan(value, &seed)
	}
	t.Logf("CRUDE_SYNC_SEED=%d", seed)
	random := rand.New(rand.NewPCG(seed, 2))
	files, folders := filepath.Join(root, "files"), filepath.Join(root, "folders")
	for _, dir := range []string{files, folders} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return treeShows(app, root) != nil })
	app.Tree.Model.SetShowHidden(true)
	openTreeFolder(t, shell, files)
	openTreeFolder(t, shell, folders)

	settled := func(step string) {
		t.Helper()
		problem := ""
		defer func() {
			if t.Failed() {
				t.Logf("after %s: %.600s", step, problem)
			}
		}()
		var next time.Time
		remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 30*time.Second, func() bool {
			now := time.Now()
			if now.Before(next) {
				return false
			}
			next = now.Add(100 * time.Millisecond)
			if app.gitSnapshotReady(now) {
				runAppCommand(t, app, app.startGitSnapshotRead())
			}
			if problem = treeDiffers(t, app, root); problem == "" {
				problem = marksDiffer(t, app, root)
			}
			return problem == ""
		})
		if problem := paintedSafely(app); problem != "" {
			t.Errorf("after %s: %s", step, problem)
		}
	}

	var made []string // of files
	add := func(names []string) {
		for _, name := range names {
			if !slices.Contains(made, name) && putName(files, name, false) {
				made = append(made, name)
			}
			putName(folders, name, true)
		}
	}
	add(strangeNames)
	if len(made) < 40 {
		t.Fatalf("the system took only %d names", len(made))
	}
	settled("the strange names")
	for round := range 3 {
		add(mixedNames(random, 400))
		settled(fmt.Sprintf("mix %d", round))
	}
	t.Logf("%d files, %d folders", len(diskHas(t, files)), len(diskHas(t, folders)))

	// A file in a folder with a strange name.
	for _, name := range diskHas(t, folders)[:60] {
		dir := filepath.Join(folders, strings.TrimSuffix(name, "/"))
		if !putName(dir, "inside", false) {
			continue
		}
		runAppCommand(t, app, app.Tree.Model.Expand(dir))
	}
	settled("open strange folders")

	// Every name is found by a part that people can type.
	for _, name := range made {
		word := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) || r == utf8.RuneError })
		if len(word) == 0 || random.IntN(8) != 0 && len(made) > 100 {
			continue
		}
		query := word[0]
		if len(query) > 40 {
			query = string([]rune(query)[:12])
		}
		runAppCommand(t, app, app.beginTreePathSearch(query))
		if want := filepath.Join(files, name); !shownInTree(app, want) {
			t.Errorf("a search for %q does not find %q", query, name)
		}
	}
	runAppCommand(t, app, app.beginTreePathSearch(""))
	if problem := paintedSafely(app); problem != "" {
		t.Error(problem)
	}

	// Rename and delete reach every name.
	for i, name := range made {
		if len(made) > 200 && i%7 != 0 {
			continue
		}
		plain := fmt.Sprintf("plain-%d.txt", i)
		if result := app.ws.RenamePath(filepath.Join(files, name), filepath.Join(files, plain)); !result.Succeeded() || hasName(files, name) || !hasName(files, plain) {
			t.Errorf("rename of %q: %v", name, result.Err)
			continue
		}
		if result := app.ws.DeletePath(t.Context(), filepath.Join(files, plain), nil); !result.Succeeded() || hasName(files, plain) {
			t.Errorf("delete of %q: %v", name, result.Err)
		}
	}
	settled("renames and deletions")
}

// shownInTree reports whether the tree or its search has a row for path.
func shownInTree(app *App, path string) bool {
	// This asks about the full ranked projection, not the mouse viewport.
	for _, item := range app.tree.screen.TreeControl().Items() {
		if item.ID == path {
			return true
		}
	}
	return false
}

// marksDiffer names a file whose Git mark in the tree is wrong.
func marksDiffer(t *testing.T, app *App, root string) string {
	t.Helper()
	out, err := exec.Command("git", "--no-optional-locks", "-C", root, "status", "--porcelain", "-z", "-uall", "--no-renames").Output()
	if err != nil {
		t.Fatal(err)
	}
	changed := map[string]bool{}
	for record := range strings.SplitSeq(string(out), "\x00") {
		if len(record) > 3 {
			changed[filepath.Join(root, filepath.FromSlash(record[3:]))] = true
		}
	}
	for _, path := range app.Tree.Model.VisibleRows() {
		node := app.Tree.Model.NodeByPath(path)
		if node != nil && !node.IsDir && (node.GitStatus != filetree.GitNone) != changed[path] {
			return fmt.Sprintf("the Git mark of %q is wrong", path)
		}
	}
	return ""
}

// A file operation tells the truth: after a success the folder has exactly the
// name that was asked for, and after a refusal nothing changed.
func TestFileOperationsWithStrangeNames(t *testing.T) {
	shell, root := diskSyncShell(t)
	app := shell.app
	random := rand.New(rand.NewPCG(7, 3))
	operations := []struct {
		name string
		run  func(from, to string) fileops.ResultMsg
	}{
		{"create", func(_, to string) fileops.ResultMsg { return app.ws.CreateFile(to) }},
		{"create folder", func(_, to string) fileops.ResultMsg { return app.ws.CreateFolder(to) }},
		{"rename", func(from, to string) fileops.ResultMsg { return app.ws.RenamePath(from, to) }},
		{"copy", func(from, to string) fileops.ResultMsg { return app.ws.CopyPath(from, to) }},
	}
	done := 0
	for _, operation := range operations {
		for i, name := range append(slices.Clone(strangeNames), mixedNames(random, 100)...) {
			if strings.ContainsAny(name, "/\x00") || name == "." || name == ".." || runtime.GOOS == "windows" && strings.Contains(name, `\`) {
				continue // a path, not a name
			}
			if os.Getenv("CRUDE_SYNC_ROOT") != "" && !utf8.ValidString(name) {
				continue // some disks replace broken text themselves
			}
			dir := filepath.Join(root, fmt.Sprintf("%s-%d", strings.ReplaceAll(operation.name, " ", "-"), i))
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			from := filepath.Join(dir, "source.txt")
			if err := os.WriteFile(from, []byte("kept"), 0o600); err != nil {
				t.Fatal(err)
			}
			before := diskHas(t, dir)
			result := operation.run(from, dir+string(filepath.Separator)+name)
			switch after := diskHas(t, dir); {
			case result.Succeeded() && !hasName(dir, name):
				t.Errorf("%s says that it made %q, the folder has %q", operation.name, name, after)
			case !result.Succeeded() && !slices.Equal(before, after):
				t.Errorf("%s refused %q (%v) and left %q", operation.name, name, result.Err, after)
			case result.Succeeded():
				done++
			}
		}
	}
	t.Logf("%d operations succeeded", done)
	if done < 100 {
		t.Errorf("only %d operations succeeded", done)
	}
}

// The letters of a name can change their case, on every kind of disk.
func TestRenameChangesOnlyTheCase(t *testing.T) {
	shell, root := diskSyncShell(t)
	for _, name := range []string{"notes.txt", "folder"} {
		path := filepath.Join(root, name)
		if name == "folder" {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, []byte("kept"), 0o600); err != nil {
			t.Fatal(err)
		}
		want := strings.ToUpper(name[:1]) + name[1:]
		if name == "notes.txt" { // open files follow
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.Tree.Model.NodeByPath(path) != nil })
			open, err := shell.app.openEditorTab(path)
			if err != nil {
				t.Fatal(err)
			}
			runAppCommand(t, shell.app, open)
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.EditorState.Tabs[path] != nil })
		}
		if result := shell.app.ws.RenamePath(path, filepath.Join(root, want)); !result.Succeeded() || !hasName(root, want) || hasName(root, name) {
			t.Errorf("%s: %v, the folder has %q", name, result.Err, diskHas(t, root))
		}
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			return treeDiffers(t, shell.app, root) == "" && (name == "folder" || shell.app.EditorState.Tabs[filepath.Join(root, want)] != nil)
		})
	}
}

// A link whose target is gone is an entry like any other: its name is taken,
// and it can be renamed and deleted.
func TestBrokenLinksAreEntries(t *testing.T) {
	shell, root := diskSyncShell(t)
	app := shell.app
	outside := filepath.Join(t.TempDir(), "gone")
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.Tree.Model.NodeByPath(link) != nil })
	if app.ws.CreateFile(link).Succeeded() || app.ws.CreateFolder(link).Succeeded() {
		t.Error("a new entry took the name of a link")
	}
	if _, err := os.Lstat(outside); err == nil {
		t.Error("a new file followed a link out of the project")
	}
	moved := filepath.Join(root, "moved")
	if result := app.ws.RenamePath(link, moved); !result.Succeeded() || !hasName(root, "moved") {
		t.Fatalf("rename: %v", result.Err)
	}
	if result := app.ws.DeletePath(t.Context(), moved, nil); !result.Succeeded() || hasName(root, "moved") {
		t.Errorf("delete: %v", result.Err)
	}
}
