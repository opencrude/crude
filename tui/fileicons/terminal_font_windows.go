package fileicons

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/tailscale/hujson"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// terminalFonts reads the font of the Windows Terminal profile this shell
// runs in. Never substitute the desktop's default profile for an unknown one.
// The first family must be a Nerd Font for icons. Crude's symbols need Crude
// RTL anywhere in the face list, as in "JetBrainsMono NF, Crude RTL":
// Windows Terminal draws a glyph that the first face lacks from the others.
func terminalFonts() fontSupport {
	if os.Getenv("WT_SESSION") == "" {
		return fontSupport{}
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return fontSupport{}
	}
	machine, _ := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	face, ok := windowsTerminalFace(os.Getenv("WT_PROFILE_ID"), terminalSettingsFiles(local), terminalFragmentDirs(local, machine))
	if !ok {
		return fontSupport{}
	}
	// Both Windows Terminal and the installed profile default to 12 pt
	// (16 logical pixels). The graphics grid is virtual even at this size.
	fonts := installedNerdFont(firstFamily(face), registryFontFiles, 16)
	fonts.crude = listsFamily(face, crudeFamily) && installedCrudeFont(registryFontFiles)
	return fonts
}

// defaultTerminalFace is the face Windows Terminal uses when no layer sets one.
const defaultTerminalFace = "Cascadia Mono"

// terminalSettingsFiles lists the settings of the Store, Preview, Canary and
// unpackaged builds. Only the one that defines the session's profile applies.
func terminalSettingsFiles(local string) []string {
	packages := filepath.Join(local, "Packages")
	return []string{
		filepath.Join(packages, "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(packages, "Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(packages, "Microsoft.WindowsTerminalCanary_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(local, "Microsoft", "Windows Terminal", "settings.json"),
	}
}

// terminalFragmentDirs are the user and machine fragment folders that
// Windows Terminal searches (SettingsLoader::FindFragmentsAndMergeIntoUserSettings).
func terminalFragmentDirs(local, machine string) []string {
	dirs := []string{filepath.Join(local, "Microsoft", "Windows Terminal", "Fragments")}
	if machine != "" {
		dirs = append(dirs, filepath.Join(machine, "Microsoft", "Windows Terminal", "Fragments"))
	}
	return dirs
}

type terminalProfile struct {
	GUID     string `json:"guid"`
	Updates  string `json:"updates"`
	FontFace string `json:"fontFace"`
	Font     *struct {
		Face string `json:"face"`
	} `json:"font"`
}

func (p terminalProfile) face() string {
	if p.Font != nil && strings.TrimSpace(p.Font.Face) != "" {
		return p.Font.Face
	}
	return strings.TrimSpace(p.FontFace)
}

type terminalSettings struct {
	Profiles json.RawMessage
}

// profiles accepts both layouts: {"defaults": {...}, "list": [...]} and the
// older plain list.
func (s terminalSettings) profiles() (defaults terminalProfile, list []terminalProfile) {
	var layered struct {
		Defaults terminalProfile   `json:"defaults"`
		List     []terminalProfile `json:"list"`
	}
	if json.Unmarshal(s.Profiles, &layered) == nil {
		return layered.Defaults, layered.List
	}
	_ = json.Unmarshal(s.Profiles, &list)
	return defaults, list
}

// windowsTerminalFace resolves the profile's font face in Windows Terminal's
// order (SettingsLoader::FinalizeLayering): the profile's own entry, then
// profiles.defaults, then fragments that update the profile, then the
// fragment or generator that defines it, then the built-in face.
func windowsTerminalFace(id string, settingsFiles, fragmentDirs []string) (string, bool) {
	if id == "" {
		return "", false
	}
	var fallback string
	for _, path := range settingsFiles {
		data, err := readTerminalJSON(path)
		if err != nil {
			continue
		}
		var settings terminalSettings
		if json.Unmarshal(data, &settings) != nil {
			continue
		}
		defaults, list := settings.profiles()
		for _, p := range list {
			if !strings.EqualFold(p.GUID, id) {
				continue
			}
			if face := p.face(); face != "" {
				return face, true
			}
			if face := defaults.face(); face != "" {
				return face, true
			}
			return layeredFace(fragmentProfiles(fragmentDirs, id)), true
		}
		// A newly installed fragment need not have an entry in settings yet.
		if fallback == "" {
			fallback = defaults.face()
		}
	}
	updates, defines := fragmentProfiles(fragmentDirs, id)
	if len(defines) == 0 {
		return "", false
	}
	if fallback != "" {
		return fallback, true
	}
	return layeredFace(updates, defines), true
}

func layeredFace(updates, defines []terminalProfile) string {
	for _, p := range append(updates, defines...) {
		if face := p.face(); face != "" {
			return face
		}
	}
	return defaultTerminalFace
}

// fragmentProfiles returns the fragment profiles that update or define id.
func fragmentProfiles(dirs []string, id string) (updates, defines []terminalProfile) {
	for _, dir := range dirs {
		apps, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, app := range apps {
			if !app.IsDir() {
				continue
			}
			files, err := os.ReadDir(filepath.Join(dir, app.Name()))
			if err != nil {
				continue
			}
			for _, file := range files {
				if file.IsDir() || !strings.EqualFold(filepath.Ext(file.Name()), ".json") {
					continue
				}
				data, err := readTerminalJSON(filepath.Join(dir, app.Name(), file.Name()))
				if err != nil {
					continue
				}
				var fragment struct {
					Profiles []terminalProfile `json:"profiles"`
				}
				if json.Unmarshal(data, &fragment) != nil {
					continue
				}
				for _, p := range fragment.Profiles {
					switch {
					case strings.EqualFold(p.Updates, id):
						updates = append(updates, p)
					case strings.EqualFold(p.GUID, id):
						defines = append(defines, p)
					}
				}
			}
		}
	}
	return updates, defines
}

// terminalJSONLimit bounds a settings or fragment read.
const terminalJSONLimit = 4 << 20

// readTerminalJSON reads Windows Terminal's JSON, which allows comments and
// trailing commas, as standard JSON.
func readTerminalJSON(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > terminalJSONLimit {
		return nil, errors.New("not a settings file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return hujson.Standardize(data)
}

// firstFamily is the primary family of a face list such as
// "JetBrainsMono NF, Crude RTL"; the others only fill missing glyphs.
func firstFamily(face string) string {
	first, _, _ := strings.Cut(face, ",")
	return strings.Trim(strings.TrimSpace(first), `"'`)
}

// registryFontFiles lists the files that the user and machine font lists
// register for family, as "<family> <style> (TrueType)".
func registryFontFiles(family string) []string {
	fontsDir, _ := windows.KnownFolderPath(windows.FOLDERID_Fonts, 0)
	var paths []string
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Fonts`, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, _ := key.ReadValueNames(0)
		for _, name := range names {
			if !fontValueNamesFamily(name, family) {
				continue
			}
			file, _, err := key.GetStringValue(name)
			if err != nil || file == "" {
				continue
			}
			if !filepath.IsAbs(file) {
				file = filepath.Join(fontsDir, file)
			}
			paths = append(paths, file)
		}
		_ = key.Close()
	}
	return paths
}

// fontValueNamesFamily matches "JetBrainsMono NF Regular (TrueType)" and
// "JetBrainsMono NF (TrueType)" for family "JetBrainsMono NF", and the
// "A & B (TrueType)" form that collections use.
func fontValueNamesFamily(name, family string) bool {
	name, _, _ = strings.Cut(name, " (")
	// Both Crude installers register the filename stem, not the family.
	// This is only a lookup hint: the actual name and version are read below.
	if strings.EqualFold(family, "JetBrainsMono NF") || strings.EqualFold(family, "JetBrainsMono Nerd Font") {
		if strings.HasPrefix(strings.ToLower(name), "jetbrainsmononerdfont-") {
			return true
		}
	}
	if strings.EqualFold(family, crudeFamily) && strings.HasPrefix(strings.ToLower(name), "crudertl-") {
		return true
	}
	for part := range strings.SplitSeq(name, " & ") {
		part = strings.ToLower(strings.TrimSpace(part))
		family := strings.ToLower(family)
		if part == family || strings.HasPrefix(part, family+" ") {
			return true
		}
	}
	return false
}
