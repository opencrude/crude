package fileicons

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

// TerminalGutter is the number of blank columns that Windows Terminal keeps at
// the right side of its cells and not at the left side: the room of its
// scrollbar, or a wider padding there. Crude then needs less margin of its own.
// Without the settings of the terminal it is what a new installation has.
func TerminalGutter() int {
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return scrollbarGutter
	}
	machine, _ := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	return windowsTerminalGutter(os.Getenv("WT_PROFILE_ID"), terminalSettingsFiles(local), terminalFragmentDirs(local, machine))
}

const (
	scrollbarGutter = 1
	// gutterPixels is the padding that looks like a column.
	gutterPixels = 6
)

func windowsTerminalGutter(id string, settingsFiles, fragmentDirs []string) int {
	updates, defines := fragmentProfiles(fragmentDirs, id)
	layers := append(updates, defines...)
	for _, path := range settingsFiles {
		settings, ok := readTerminalSettings(path)
		if !ok {
			continue
		}
		defaults, list := settings.profiles()
		for _, p := range list {
			if strings.EqualFold(p.GUID, id) {
				return layeredGutter(append([]terminalProfile{p, defaults}, layers...))
			}
		}
	}
	return layeredGutter(layers)
}

// layeredGutter takes each value from the first layer that has it.
func layeredGutter(layers []terminalProfile) int {
	state, left, right, padded := "", 0.0, 0.0, false
	for _, p := range layers {
		if state == "" {
			state = p.ScrollbarState
		}
		if !padded {
			left, right, padded = sidePadding(p.Padding)
		}
	}
	if !strings.EqualFold(state, "hidden") || right-left >= gutterPixels {
		return scrollbarGutter
	}
	return 0
}

// sidePadding reads the left and right value of a padding: one number for all
// sides, two for left and right and then top and bottom, or four from the left
// around. It is a number or a text such as "8, 8, 8, 8".
func sidePadding(raw json.RawMessage) (left, right float64, ok bool) {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if text == "" || text == "null" {
		return 0, 0, false
	}
	var sides []float64
	for part := range strings.SplitSeq(text, ",") {
		n, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return 0, 0, false
		}
		sides = append(sides, n)
	}
	if len(sides) == 4 {
		return sides[0], sides[2], true
	}
	return sides[0], sides[0], true
}
