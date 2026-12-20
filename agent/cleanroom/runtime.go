package cleanroom

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
)

//go:embed runtime.json
var runtimeData []byte

// Pins is the clean room's pinned runtime: the microsandbox release that runs
// the virtual machines, the base image, the machine size and the package
// registries that the registries network policy allows. It is data, not
// code, and a test compares the microsandbox pin with the newest release.
type Pins struct {
	Microsandbox struct {
		Version string `json:"version"`
		// Release is the download folder of the pinned release.
		Release string                `json:"release"`
		Bundles map[string]BundlePins `json:"bundles"`
	} `json:"microsandbox"`
	// Image is the OCI image of a clean room that names none of its own.
	Image      string   `json:"image"`
	CPUs       int      `json:"cpus"`
	Memory     string   `json:"memory"`
	RootDisk   string   `json:"root_disk"`
	Registries []string `json:"registries"`
	// SecondLook names the files and folders that this computer runs or
	// reads by itself. A change to one of them comes back from a clean room
	// only after a second look.
	SecondLook []SecondLook `json:"second_look"`
}

// SecondLook is one file or folder that needs a second look, with the
// reason that Crude shows. Match is "name" (a file of that name in any
// folder), "name-and-variants" (also name.anything) or "folder" (a folder of
// that path, at the top or in any folder).
type SecondLook struct {
	Path   string `json:"path"`
	Match  string `json:"match"`
	Reason string `json:"reason"`
}

// BundlePins names one platform's microsandbox archive and its checksum.
type BundlePins struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

// LoadPins reads the embedded runtime pins.
func LoadPins() Pins {
	var pins Pins
	if err := json.Unmarshal(runtimeData, &pins); err != nil {
		panic(fmt.Errorf("cleanroom: read the embedded runtime pins: %w", err))
	}
	return pins
}

// PlatformKey names a platform as the bundle map does: goos-goarch.
func PlatformKey(goos, goarch string) string { return goos + "-" + goarch }

// Bundle returns this computer's pinned microsandbox archive.
func (p Pins) Bundle() (BundlePins, bool) {
	bundle, ok := p.Microsandbox.Bundles[PlatformKey(runtime.GOOS, runtime.GOARCH)]
	return bundle, ok
}

// atLeastVersion reports whether version a is at least version b. Both are
// dotted numbers; a leading v and any suffix after - or + are ignored.
func atLeastVersion(a, b string) bool {
	parse := func(v string) []int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if i := strings.IndexAny(v, "-+ "); i >= 0 {
			v = v[:i]
		}
		var out []int
		for part := range strings.SplitSeq(v, ".") {
			n := 0
			for _, r := range part {
				if r < '0' || r > '9' {
					return nil
				}
				n = n*10 + int(r-'0')
			}
			out = append(out, n)
		}
		return out
	}
	x, y := parse(a), parse(b)
	if x == nil || y == nil {
		return false
	}
	for i := range max(len(x), len(y)) {
		var xi, yi int
		if i < len(x) {
			xi = x[i]
		}
		if i < len(y) {
			yi = y[i]
		}
		if xi != yi {
			return xi > yi
		}
	}
	return true
}
