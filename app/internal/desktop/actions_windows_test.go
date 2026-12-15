package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Use a disposable key. Nothing in this test changes Explorer or loads fonts.
func scratchKey(t *testing.T) registry.Key {
	t.Helper()
	name := `Software\CrudeDesktopTest-` + digest([]byte(t.TempDir()))[:16]
	key, exists, err := registry.CreateKey(registry.CURRENT_USER, name, registry.ALL_ACCESS)
	if err != nil || exists {
		t.Fatalf("create scratch key: %v", err)
	}
	t.Cleanup(func() {
		var clean func(registry.Key)
		clean = func(k registry.Key) {
			names, err := k.ReadSubKeyNames(-1)
			if err != nil {
				t.Error(err)
			}
			for _, name := range names {
				child, err := registry.OpenKey(k, name, registry.ALL_ACCESS)
				if err != nil {
					t.Error(err)
					continue
				}
				clean(child)
				child.Close()
				if err := registry.DeleteKey(k, name); err != nil {
					t.Error(err)
				}
			}
		}
		clean(key)
		key.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, name); err != nil {
			t.Error(err)
		}
	})
	return key
}

func TestExplorerActionsInstallMoveAndRemove(t *testing.T) {
	key := scratchKey(t)
	const first = `C:\My Tools\crude.exe`
	const moved = `C:\新しい & Apps\crude.exe`
	const icon = `C:\User Folder\Crude\crude.ico`
	sync := func(old, program string, remove, want bool) {
		t.Helper()
		if changed, err := syncExplorer(key, old, program, icon, remove); err != nil || changed != want {
			t.Fatalf("changed=%v, expected %v, error %v", changed, want, err)
		}
	}
	sync("", first, false, true)
	sync(first, first, false, false)
	sync(first, moved, false, true)
	for sub, selected := range map[string]string{
		`*\shell\OpenCrude\command`:                    `C:\my files\--version & hello; 100%.txt`,
		`Directory\shell\OpenCrude\command`:            `C:\δοκιμή\example & test`,
		`Directory\Background\shell\OpenCrude\command`: `\\server\my share\folder`,
		`Drive\shell\OpenCrude\command`:                `D:\`,
		`Applications\crude.exe\shell\open\command`:    `C:\A B\سلام.txt`,
	} {
		k, err := registry.OpenKey(key, sub, registry.READ)
		if err != nil {
			t.Fatal(err)
		}
		command, kind, err := k.GetStringValue("")
		k.Close()
		if err != nil || kind != registry.SZ {
			t.Fatalf("command type %d: %v", kind, err)
		}
		args, err := windows.DecomposeCommandLine(strings.NewReplacer("%V", selected, "%1", selected).Replace(command))
		if err != nil || len(args) != 3 || args[0] != moved || args[1] != "--" || filepath.Clean(args[2]) != selected {
			t.Fatalf("wrong Explorer arguments %q: %v", args, err)
		}
	}
	sync(moved, moved, true, true)
	sync(moved, moved, true, false)
	for _, action := range explorerActions {
		if _, err := registry.OpenKey(key, action.key, registry.READ); !errors.Is(err, registry.ErrNotExist) {
			t.Errorf("action left behind: %s (%v)", action.key, err)
		}
	}
}

func TestExplorerPreservesChangedAndForeignCommands(t *testing.T) {
	root := scratchKey(t)
	const path = `C:\Editor\crude.exe`
	for _, owned := range []bool{false, true} {
		a := shellAction{fmt.Sprintf(`Directory\shell\test-%v`, owned), "Open with Crude", "%V"}
		if owned {
			if _, err := a.sync(root, "", path, "icon", false); err != nil {
				t.Fatal(err)
			}
		}
		k, _, err := registry.CreateKey(root, a.key+`\command`, registry.ALL_ACCESS)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStringValue("", "another application"); err != nil {
			t.Fatal(err)
		}
		for _, remove := range []bool{false, true} {
			if _, err := a.sync(root, path, path, "icon", remove); err == nil {
				t.Fatal("foreign command accepted")
			}
			if got, _, _ := k.GetStringValue(""); got != "another application" {
				t.Fatal("changed another program's action")
			}
		}
		k.Close()
	}
}

func TestPortableFontUpdateUsesEmbeddedFacesAndPreservesOpenFiles(t *testing.T) {
	key, dir := scratchKey(t), t.TempDir()
	old := filepath.Join(dir, "CrudeRTL-Regular-0123456789ab.ttf")
	if err := os.WriteFile(old, []byte("in use"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := key.SetStringValue("CrudeRTL-Regular (TrueType)", old); err != nil {
		t.Fatal(err)
	}
	if _, err := syncFaces(dir, key, func(string) error { return errors.New("font load failed") }); err == nil {
		t.Fatal("a failed load reported a successful update")
	}
	if got, _, _ := key.GetStringValue("CrudeRTL-Regular (TrueType)"); got != old {
		t.Fatal("a failed load displaced the previous font")
	}
	loads := 0
	for _, want := range []bool{true, false} {
		changed, err := syncFaces(dir, key, func(string) error { loads++; return nil })
		if err != nil || changed != want || loads != 2 {
			t.Fatalf("change=%v, loads=%d, error=%v", changed, loads, err)
		}
	}
	for _, stem := range []string{"CrudeRTL-Regular", "CrudeRTL-Bold"} {
		path, _, err := key.GetStringValue(stem + " (TrueType)")
		data, readErr := os.ReadFile(path)
		if err != nil || readErr != nil || digest(data) != digest(bundled("fonts/"+stem+".ttf")) {
			t.Fatalf("wrong installed face %s: %v, %v", path, err, readErr)
		}
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "in use" {
		t.Fatal("replaced a previously loaded font")
	}
}

func TestDesktopUpgradesEarlierWindowsFontRegistrations(t *testing.T) {
	key, local := scratchKey(t), t.TempDir()
	dir := filepath.Join(local, `Microsoft\Windows\Fonts`)
	const name = "CrudeRTL-Regular (TrueType)"
	const alias = "Crude RTL Regular (TrueType)"
	legacy := filepath.Join(local, `Crude\window\rtl-fonts\CrudeRTL-Regular.ttf`)
	old := filepath.Join(dir, "CrudeRTL-Regular.ttf")
	for value, path := range map[string]string{name: legacy, alias: old, "Crude RTL Bold (TrueType)": `C:\Other\CrudeRTL-Bold.ttf`} {
		if err := key.SetStringValue(value, path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("previous face"), 0600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(old)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	load := func(string) error { return nil }
	if changed, err := syncFaces(dir, key, load); err != nil || !changed {
		t.Fatalf("upgrade while old face in use: %v, %v", changed, err)
	}
	current, _, err := key.GetStringValue(name)
	if err != nil || current == old || current == legacy || filepath.Dir(current) != dir {
		t.Fatalf("registration = %q: %v", current, err)
	}
	if _, _, err := key.GetStringValue(alias); !errors.Is(err, registry.ErrNotExist) {
		t.Fatal("duplicate legacy registration survived the upgrade")
	}
	if other, _, _ := key.GetStringValue("Crude RTL Bold (TrueType)"); other != `C:\Other\CrudeRTL-Bold.ttf` {
		t.Fatal("removed a user-selected alias")
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "previous face" {
		t.Fatal("replaced a loaded face")
	}
	const foreign = `C:\Other\CrudeRTL-Regular.ttf`
	if err := key.SetStringValue(name, foreign); err != nil {
		t.Fatal(err)
	}
	if _, err := syncFaces(dir, key, load); err == nil {
		t.Fatal("accepted a foreign font registration")
	}
	if got, _, _ := key.GetStringValue(name); got != foreign {
		t.Fatal("replaced a foreign registration")
	}
}
