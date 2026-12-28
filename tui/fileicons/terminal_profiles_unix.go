//go:build !windows

package fileicons

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// ghosttyProfile returns the selected families and whether the profile
// allows the built-in fallback. Ghostty loads config before config.ghostty.
// Repeated families are fallbacks, and an empty assignment resets the list.
func ghosttyProfile(paths ...string) (families []string, bundledSymbols bool) {
	bundledSymbols = true
	for _, path := range paths {
		text, ok := profileText(path)
		if !ok {
			return nil, false
		}
		for line := range strings.Lines(text) {
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			switch strings.TrimSpace(key) {
			case "config-file":
				return nil, false // the effective profile depends on a separate file
			case "font-codepoint-map":
				// A forced mapping takes priority over Ghostty's fallback.
				bundledSymbols = strings.TrimSpace(value) == ""
			case "font-family":
				value = strings.Trim(strings.TrimSpace(value), `"`)
				if value == "" {
					families = nil
				} else {
					families = append(families, value)
				}
			}
		}
	}
	return families, bundledSymbols
}

func kittyFamily(path string) string {
	var family string
	text, _ := profileText(path)
	for line := range strings.Lines(text) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "include", "globinclude", "envinclude", "geninclude":
			return ""
		case "font_family":
			family = strings.Trim(strings.TrimPrefix(strings.Join(fields[1:], " "), "family="), `"'`)
		}
	}
	return family
}

func alacrittyFamily(config, home string) string {
	for _, path := range []string{
		filepath.Join(config, "alacritty", "alacritty.toml"), filepath.Join(config, "alacritty.toml"),
		filepath.Join(home, ".config", "alacritty", "alacritty.toml"), filepath.Join(home, ".alacritty.toml"),
		"/etc/alacritty/alacritty.toml",
	} {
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
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return string(data), true
}
