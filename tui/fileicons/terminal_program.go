package fileicons

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/tailscale/hujson"
	"golang.org/x/mod/semver"
)

// UseTerminalVersion takes the name that the terminal itself gives (XTVERSION),
// also over SSH, and reports whether it turns the icons on. A font that is known
// already, or the choice of the person, stays as it is.
func UseTerminalVersion(name string) bool {
	var found fontSupport
	if f := detected.Load(); f != nil {
		found = *f
	}
	// A terminal inside Crude names itself Ghostty, but the outer terminal draws
	// its text.
	if found.nerd || found.known || os.Getenv("TERM_PROGRAM") == "crude" || !bundlesNerdFont(name) {
		return false
	}
	found.nerd, found.known = true, true
	detected.Store(&found)
	return true
}

// KeepForTest restores the detected font at the end of a test.
func KeepForTest(t interface{ Cleanup(func()) }) {
	f := detected.Load()
	t.Cleanup(func() { detected.Store(f) })
}

// bundlesNerdFont reports whether a terminal such as "kitty(0.36.1)" or
// "WezTerm 20240203-110809-5046fc22" has the Nerd Fonts 3 symbols built in and
// uses them for a glyph that its font lacks. The versions are from the change
// logs of the three programs.
func bundlesNerdFont(name string) bool {
	program, version, _ := strings.Cut(strings.NewReplacer("(", " ", ")", "").Replace(strings.TrimSpace(name)), " ")
	switch strings.ToLower(program) {
	case "ghostty":
		return semver.Compare("v"+version, "v1.2.0") >= 0
	case "kitty":
		return semver.Compare("v"+version, "v0.36.0") >= 0
	case "wezterm":
		return len(version) >= 8 && version[0] == '2' && version[:8] >= "20230712"
	}
	return false
}

// vscodeFamilies returns the font list of the terminal in Visual Studio Code or
// an editor made from it. root is the folder that holds the data of each of
// them. The list is as in CSS: the next family draws what the first one lacks.
func vscodeFamilies(root string) []string {
	// The path names the running editor: "Code", "Cursor", "VSCodium".
	product := strings.TrimSuffix(Base(os.Getenv("VSCODE_GIT_ASKPASS_NODE")), ".exe")
	product, _, _ = strings.Cut(product, " Helper")
	if product == "" || strings.EqualFold(product, "code") {
		product = "Code"
	}
	text, _ := profileText(filepath.Join(root, product, "User", "settings.json"))
	data, err := hujson.Standardize([]byte(text))
	if err != nil {
		return nil
	}
	var settings struct {
		Terminal string `json:"terminal.integrated.fontFamily"`
		Editor   string `json:"editor.fontFamily"`
	}
	if json.Unmarshal(data, &settings) != nil {
		return nil
	}
	list := settings.Terminal
	if strings.TrimSpace(list) == "" {
		list = settings.Editor
	}
	var families []string
	for family := range strings.SplitSeq(list, ",") {
		if family = strings.Trim(strings.TrimSpace(family), `"'`); family != "" {
			families = append(families, family)
		}
	}
	return families
}

// alacrittyFamily is the family in the first of paths that exists.
func alacrittyFamily(paths ...string) string {
	for _, path := range paths {
		if text, _ := profileText(path); text != "" {
			var profile struct {
				Font struct{ Normal struct{ Family string } }
			}
			if _, err := toml.Decode(text, &profile); err != nil {
				return ""
			}
			return strings.TrimSpace(profile.Font.Normal.Family)
		}
	}
	return ""
}

// A missing file leaves the defaults in effect. An unreadable file does not
// prove that the terminal uses its defaults.
func profileText(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return "", os.IsNotExist(err)
	}
	if !info.Mode().IsRegular() || info.Size() > terminalProfileLimit {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// terminalProfileLimit bounds the read of a settings file.
const terminalProfileLimit = 4 << 20
