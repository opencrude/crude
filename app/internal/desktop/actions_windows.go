package desktop

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"crude/internal/conpty"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func desktopDir() (string, error) {
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(local, "Crude", "desktop"), nil
}

// Explorer starts the console application directly. Neither cmd.exe nor
// Windows Terminal's command-list parser gets to interpret a selected path.
// The final dot also keeps a drive root's backslash off the closing quote.
type shellAction struct {
	key, title, operand string
}

var explorerActions = []shellAction{
	{`*\shell\OpenCrude`, "Open with Crude", `%1`},
	{`Directory\shell\OpenCrude`, "Open with Crude", `%V\.`},
	{`Directory\Background\shell\OpenCrude`, "Open Crude here", `%V\.`},
	{`Drive\shell\OpenCrude`, "Open with Crude", `%1\.`},
	{`Applications\crude.exe`, "Crude", `%1`},
}

type shellValue struct{ subkey, name, value string }

func (a shellAction) values(program, icon string) []shellValue {
	command := `"` + program + `" -- "` + a.operand + `"`
	if a.key == `Applications\crude.exe` {
		return []shellValue{{"", "FriendlyAppName", a.title}, {`DefaultIcon`, "", icon}, {`shell\open\command`, "", command}}
	}
	return []shellValue{{"", "", a.title}, {"", "Icon", icon}, {"", "MultiSelectModel", "Document"}, {"command", "", command}}
}

func (i installation) actions(_ context.Context, state *manifest, old string) error {
	icon := filepath.Join(i.dir, "crude.ico")
	if !state.Disabled {
		if _, err := state.file("icon", icon, bundled("crude-icon.ico"), 0600, false); err != nil {
			return err
		}
	}
	classes, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes`, registry.READ|registry.WRITE)
	if err != nil {
		return err
	}
	defer classes.Close()
	changed, err := syncExplorer(classes, old, i.program, icon, state.Disabled)
	if changed {
		// SHCNE_ASSOCCHANGED, SHCNF_IDLIST | SHCNF_FLUSHNOWAIT.
		_, _, _ = windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify").Call(0x08000000, 0x2000, 0, 0)
	}
	if state.Disabled && err == nil {
		_, err = state.file("icon", icon, bundled("crude-icon.ico"), 0600, true)
	}
	return err
}

func syncExplorer(classes registry.Key, old, program, icon string, remove bool) (bool, error) {
	var changed bool
	var result error
	for _, action := range explorerActions {
		did, err := action.sync(classes, old, program, `"`+icon+`",0`, remove)
		changed = changed || did
		result = errors.Join(result, err)
	}
	return changed, result
}

func (a shellAction) sync(classes registry.Key, old, program, icon string, remove bool) (bool, error) {
	const owner = "OpenCrude.Program"
	const access = registry.READ | registry.WRITE
	key, err := registry.OpenKey(classes, a.key, access)
	if errors.Is(err, registry.ErrNotExist) {
		if remove {
			return false, nil
		}
		var existed bool
		key, existed, err = registry.CreateKey(classes, a.key, access)
		if err == nil && !existed {
			if err = key.SetStringValue(owner, program); err != nil {
				key.Close()
				_ = registry.DeleteKey(classes, a.key)
				return false, err
			}
		}
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	previous, kind, err := key.GetStringValue(owner)
	if err != nil || kind != registry.SZ || (previous != program && previous != old) {
		return false, fmt.Errorf("preserved another registration at %s", a.key)
	}
	wanted, prior := a.values(program, icon), a.values(previous, icon)
	var edits []shellValue
	for n, v := range wanted {
		k := key
		if v.subkey != "" {
			k, err = registry.OpenKey(key, v.subkey, registry.QUERY_VALUE)
			if errors.Is(err, registry.ErrNotExist) {
				if !remove {
					edits = append(edits, v)
				}
				continue
			}
			if err != nil {
				return false, err
			}
		}
		value, typ, e := k.GetStringValue(v.name)
		if k != key {
			k.Close()
		}
		if errors.Is(e, registry.ErrNotExist) {
			if !remove {
				edits = append(edits, v)
			}
			continue
		}
		if e != nil || typ != registry.SZ || (value != prior[n].value && value != v.value) {
			return false, fmt.Errorf("preserved a changed action at %s", a.key)
		}
		if remove || value != v.value {
			edits = append(edits, v)
		}
	}
	for _, v := range edits {
		k := key
		if v.subkey != "" {
			k, _, err = registry.CreateKey(key, v.subkey, access)
			if err != nil {
				return false, err
			}
		}
		if remove {
			err = k.DeleteValue(v.name)
		} else {
			err = k.SetStringValue(v.name, v.value)
		}
		if k != key {
			k.Close()
		}
		if err != nil {
			return false, err
		}
	}
	if remove {
		for _, v := range wanted {
			for sub := v.subkey; sub != ""; {
				if err := removeEmptyKey(key, sub); err != nil {
					return true, err
				}
				n := strings.LastIndexByte(sub, '\\')
				if n < 0 {
					break
				}
				sub = sub[:n]
			}
		}
		if err := key.DeleteValue(owner); err != nil {
			return true, err
		}
		return true, removeEmptyKey(classes, a.key)
	}
	if previous != program {
		return true, key.SetStringValue(owner, program)
	}
	return len(edits) > 0, nil
}

func removeEmptyKey(parent registry.Key, name string) error {
	key, err := registry.OpenKey(parent, name, registry.READ)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := key.Stat()
	key.Close()
	if err != nil || info.SubKeyCount != 0 || info.ValueCount != 0 {
		return err
	}
	return registry.DeleteKey(parent, name)
}

// Open is not used by Explorer. Its commands already start the interactive
// executable with a single literal path.
func Open(context.Context, string, []string) error {
	return errors.New("use crude followed by a file or folder path")
}

// StartWindow starts the console application directly. Let the OS choose
// the user's console host and supply new console handles, never our PTY.
func StartWindow(ctx context.Context, program, ticket string, env []string) error {
	exe, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{program, "--window-ticket", ticket}))
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	block, err := conpty.EnvironmentBlock(env)
	if err != nil {
		return err
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(exe, line, nil, nil, false, windows.CREATE_NEW_CONSOLE|windows.CREATE_UNICODE_ENVIRONMENT, block, nil, &si, &pi); err != nil {
		return err
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	return nil
}
