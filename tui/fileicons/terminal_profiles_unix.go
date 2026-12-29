//go:build !windows

package fileicons

import "strings"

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
