//go:build !windows

package fileicons

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Ghostty loads the legacy file before config.ghostty. Repeated families are
// fallbacks, and an empty assignment resets the list. Never treat Crude RTL
// or an installed but unselected font as the primary face.
func ghosttyFamily(paths ...string) string {
	var family string
	for _, path := range paths {
		for line := range strings.Lines(profileText(path)) {
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			switch strings.TrimSpace(key) {
			case "config-file":
				return "" // the effective profile depends on a separate file
			case "font-family":
				value = strings.Trim(strings.TrimSpace(value), `"`)
				if value == "" || family == "" {
					family = value
				}
			}
		}
	}
	return family
}

func kittyFamily(path string) string {
	var family string
	for line := range strings.Lines(profileText(path)) {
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
		if text := profileText(path); text != "" {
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

func profileText(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return ""
	}
	data, _ := os.ReadFile(path)
	return string(data)
}
