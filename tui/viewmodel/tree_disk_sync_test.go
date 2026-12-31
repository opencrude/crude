package viewmodel

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// relocateNow moves a file as the tree does and waits for the end.
func relocateNow(t *testing.T, app *App, from, to string) error {
	t.Helper()
	cmd := app.runTreeMove(&treeMove{owner: app.ws, generation: app.workspaces.switchGen.Load(), entries: []treeRelocation{{from: from, to: to}}})
	msg := cmd().(treeMoveResult)
	runAppCommand(t, app, func() tea.Msg { return msg })
	return msg.results[0].Err
}

// treeShows lists what the tree shows in folder dir, or nil when it is not
// open there.
func treeShows(app *App, dir string) []string {
	node := app.Tree.Model.NodeByPath(dir)
	if node == nil || node.Children == nil {
		return nil
	}
	names := []string{}
	for _, child := range node.Children {
		name := child.Name
		if child.IsDir {
			name += "/"
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func diskHas(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// treeDiffers names the first open folder whose rows are not what is on disk.
func treeDiffers(t *testing.T, app *App, root string) string {
	t.Helper()
	result := ""
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.IsDir() || result != "" {
			return nil
		}
		if shown := treeShows(app, path); shown != nil {
			if disk := diskHas(t, path); !slices.Equal(shown, disk) {
				result = fmt.Sprintf("%s shows %v, disk has %v", path, shown, disk)
			}
		}
		return nil
	})
	return result
}

// projectDir makes a folder for a project. CRUDE_SYNC_ROOT puts it on another
// disk, such as a network drive or a Windows disk in WSL. The data of Crude
// stays on the normal disk.
func projectDir(t *testing.T) string {
	t.Helper()
	base := os.Getenv("CRUDE_SYNC_ROOT")
	if base == "" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp(base, "project-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func diskSyncShell(t *testing.T) (remoteJourneyShell, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(projectDir(t))
	if err != nil {
		t.Fatal(err)
	}
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	shell := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return treeShows(shell.app, root) != nil })
	return shell, root
}

func openTreeFolder(t *testing.T, shell remoteJourneyShell, path string) {
	t.Helper()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.Tree.Model.NodeByPath(path) != nil })
	runAppCommand(t, shell.app, shell.app.Tree.Model.Expand(path))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return treeShows(shell.app, path) != nil })
}

func submitTreeName(t *testing.T, app *App, name string) {
	t.Helper()
	app.TextPrompt.Edit.SetValue(name)
	runAppCommand(t, app, app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if app.TextPrompt != nil {
		t.Fatalf("the prompt for %q says %q", name, app.TextPrompt.Error)
	}
}

// With and without notifications of the operating system. Network drives,
// containers and full queues lose them.
func eachNotificationMode(t *testing.T, run func(t *testing.T)) {
	t.Helper()
	for _, mode := range []string{"on", "off"} {
		t.Run("notifications "+mode, func(t *testing.T) {
			t.Setenv("CRUDE_FILE_EVENTS", mode)
			run(t)
		})
	}
}

// The user makes a file or a folder in the tree. It shows at once, also when
// the system reports nothing, in a folder that was closed, and with a name that
// the tree hides.
func TestEntriesMadeInTheTreeShow(t *testing.T) {
	eachNotificationMode(t, func(t *testing.T) {
		shell, root := diskSyncShell(t)
		app := shell.app
		closed := filepath.Join(root, "closed")
		if err := os.Mkdir(closed, 0o755); err != nil {
			t.Fatal(err)
		}
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.Tree.Model.NodeByPath(closed) != nil })
		for _, step := range []struct {
			dir, name string
			folder    bool
		}{{root, "notes", true}, {root, "main.go", false}, {closed, "inside", true}, {closed, "deep.txt", false}, {root, "two words.md", false}, {root, ".hidden", true}} {
			app.Tree.Model.SetShowHidden(false)
			if step.folder {
				app.startNewFolderInTree(step.dir)
			} else {
				app.startNewFileInTree(step.dir)
			}
			submitTreeName(t, app, step.name)
			want := filepath.Join(step.dir, step.name)
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
				node := app.Tree.Model.SelectedNode()
				return node != nil && node.Path == want && slices.Contains(app.Tree.Model.VisibleRows(), want)
			})
		}
	})
}

// Refresh reads every folder that the tree has loaded, whatever this window and
// the core believe about them.
func TestRefreshReadsEveryOpenFolder(t *testing.T) {
	shell, root := diskSyncShell(t)
	app := shell.app
	sub, deep := filepath.Join(root, "sub"), filepath.Join(root, "sub", "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "file.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	openTreeFolder(t, shell, sub)
	openTreeFolder(t, shell, deep)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return treeDiffers(t, app, root) == "" })
	app.Tree.Model.SetDirectoryEntries(deep, nil) // a list that went wrong
	if treeDiffers(t, app, root) == "" {
		t.Fatal("the fixture did not break the list")
	}
	runAppCommand(t, app, app.Tree.Model.RefreshFromDisk())
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return treeDiffers(t, app, root) == "" })
}

// A search in the tree finds a file that is newer than the first search.
func TestTreeSearchFindsNewFiles(t *testing.T) {
	eachNotificationMode(t, func(t *testing.T) {
		shell, root := diskSyncShell(t)
		app := shell.app
		if err := os.WriteFile(filepath.Join(root, "zebra-old.txt"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		found := func(name string) func() bool {
			return func() bool {
				buf := app.tree.screen.PaintTestBuffer(40, 20)
				var painted strings.Builder
				for y := range 20 {
					for x := range 40 {
						if r := buf.Get(x, y).Char; r != 0 {
							painted.WriteRune(r)
						}
					}
				}
				return strings.Contains(painted.String(), name)
			}
		}
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.Tree.Model.NodeByPath(filepath.Join(root, "zebra-old.txt")) != nil })
		runAppCommand(t, app, app.beginTreePathSearch("zebra"))
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, found("zebra-old.txt"))
		// While the search is open.
		if err := os.WriteFile(filepath.Join(root, "zebra-new.txt"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, found("zebra-new.txt"))
		// Between two searches.
		runAppCommand(t, app, app.beginTreePathSearch(""))
		if err := os.WriteFile(filepath.Join(root, "zebra-last.txt"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.Tree.Model.NodeByPath(filepath.Join(root, "zebra-last.txt")) != nil })
		runAppCommand(t, app, app.beginTreePathSearch("zebra"))
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, found("zebra-last.txt"))
	})
}

// Files change in every way at once: in the tree, through the core as an agent
// does, and by other programs, one by one and in bursts. After each round every
// open folder shows exactly what is on disk.
func TestOpenFoldersAlwaysMatchTheDisk(t *testing.T) {
	eachNotificationMode(t, func(t *testing.T) {
		shell, root := diskSyncShell(t)
		seed := uint64(time.Now().UnixNano())
		if value := os.Getenv("CRUDE_SYNC_SEED"); value != "" {
			_, _ = fmt.Sscan(value, &seed)
		}
		t.Logf("CRUDE_SYNC_SEED=%d", seed)
		random := rand.New(rand.NewPCG(seed, 1))
		dirs := []string{root}
		for _, name := range []string{"a", "b", filepath.Join("a", "deep"), filepath.Join("a", "deep", "er")} {
			dir := filepath.Join(root, name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			openTreeFolder(t, shell, dir)
			dirs = append(dirs, dir)
		}
		pick := func() string { return dirs[random.IntN(len(dirs))] }
		name := func() string { return fmt.Sprintf("n%d", random.IntN(12)) }
		change := func(round int) {
			dir := pick()
			path := filepath.Join(dir, name())
			switch random.IntN(10) {
			case 0:
				_ = os.WriteFile(path, []byte(strings.Repeat("x", random.IntN(50))), 0o600)
			case 1:
				_ = os.Mkdir(path, 0o755)
			case 2:
				_ = os.RemoveAll(path)
			case 3:
				_ = os.Rename(path, filepath.Join(pick(), name()))
			case 4: // a burst with temporary files that vanish
				for i := range 40 {
					temporary := filepath.Join(dir, fmt.Sprintf(".tmp%d", i))
					_ = os.WriteFile(temporary, nil, 0o600)
					if i%4 == 0 {
						_ = os.Rename(temporary, filepath.Join(dir, fmt.Sprintf("burst%d", i)))
					} else {
						_ = os.Remove(temporary)
					}
				}
			case 5: // an open folder goes away and comes back with other files
				again := filepath.Join(root, "b")
				_ = os.RemoveAll(again)
				_ = os.Mkdir(again, 0o755)
				_ = os.WriteFile(filepath.Join(again, fmt.Sprintf("back%d", round)), nil, 0o600)
			case 6: // an open folder moves away, and a new one takes its name
				deep := filepath.Join(root, "a", "deep")
				_ = os.RemoveAll(filepath.Join(root, "moved"))
				_ = os.Rename(deep, filepath.Join(root, "moved"))
				_ = os.MkdirAll(filepath.Join(deep, "er"), 0o755)
				_ = os.WriteFile(filepath.Join(deep, "er", fmt.Sprintf("r%d", round)), nil, 0o600)
			case 7:
				shell.app.ws.CreateFolder(path)
			case 8:
				shell.app.ws.CreateFile(path)
			case 9:
				shell.app.ws.DeletePath(context.Background(), path, func(string) {})
			}
		}
		rounds := 25
		if testing.Short() {
			rounds = 6
		}
		for round := range rounds {
			for range 1 + random.IntN(6) {
				change(round)
			}
			last := ""
			deadline := time.Now().Add(20 * time.Second)
			remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 25*time.Second, func() bool {
				last = treeDiffers(t, shell.app, root)
				if last != "" && time.Now().After(deadline) {
					t.Fatalf("round %d: %s", round, last)
				}
				return last == ""
			})
		}
	})
}

// A storm of changes costs a bounded number of reads and leaves the tree right.
func TestStormOfChangesCostsFewReads(t *testing.T) {
	shell, root := diskSyncShell(t)
	app := shell.app
	dir := filepath.Join(root, "storm")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	openTreeFolder(t, shell, dir)
	stop, done := make(chan struct{}), make(chan struct{})
	changes := 0
	go func() {
		defer close(done)
		for ; ; changes++ {
			select {
			case <-stop:
				return
			default:
			}
			path := filepath.Join(dir, fmt.Sprintf("f%d", changes%500))
			if changes%3 == 0 {
				_ = os.Remove(path)
			} else {
				_ = os.WriteFile(path, []byte{byte(changes)}, 0o600)
			}
		}
	}()
	// Run like the program does: commands work beside Update and send their
	// result back to it.
	results := make(chan tea.Msg, 4096)
	busy, most := 0, 0
	launch := func(command tea.Cmd) {
		if command != nil {
			busy++
			most = max(most, busy)
			go func() { results <- command() }()
		}
	}
	take := func(msg tea.Msg) {
		busy--
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, command := range batch {
				launch(command)
			}
			return
		}
		if msg != nil {
			_, command := app.Update(msg)
			launch(command)
		}
	}
	before := app.tree.reads.started
	storm := time.After(2 * time.Second)
	limit := time.After(20 * time.Second)
	raging := true
	reads := 0
	for {
		select {
		case <-storm:
			raging = false
			close(stop)
			<-done
			reads = app.tree.reads.started - before
		case <-limit:
			t.Fatalf("after the storm: %s", treeDiffers(t, app, root))
		case msg := <-shell.fifo:
			_, command := app.Update(msg)
			launch(command)
		case msg := <-results:
			take(msg)
		case <-time.After(5 * time.Millisecond):
		}
		if !raging && len(app.tree.reads.active)+len(app.tree.reads.waiting) == 0 && treeDiffers(t, app, root) == "" {
			break
		}
	}
	for busy > 0 {
		take(<-results)
	}
	t.Logf("%d changes in 2 s: %d folder reads, at most %d commands at once", changes, reads, most)
	if reads > 60 || most > 60 {
		t.Errorf("a storm started %d folder reads and %d commands at once", reads, most)
	}
}
