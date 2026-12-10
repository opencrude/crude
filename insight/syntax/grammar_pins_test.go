package syntax

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// grammarGrace is how far a grammar may fall behind its newest release.
const grammarGrace = 14 * 24 * time.Hour

// TestGrammarsAreCurrent compares each grammar in go.mod with the newest
// release on the Go module proxy, as the catalog pins are compared with
// theirs (docs/reference/code-intelligence-catalog.md, Keep the pins
// current). It skips with -short or when the proxy cannot be reached,
// because it tests the pins, not the network.
func TestGrammarsAreCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: the newest grammar releases are read from the Go module proxy")
	}
	pins := grammarModulePins(t)
	for _, path := range slices.Sorted(maps.Keys(pins)) {
		pin := pins[path]
		escaped, err := module.EscapePath(path)
		if err != nil {
			t.Fatal(err)
		}
		latestPath := "/@latest"
		if pin.track != "" {
			latestPath = "/@v/" + pin.track + ".info"
		}
		var latest, current struct {
			Version string
			Time    time.Time
		}
		if !proxyInfo(t, escaped+latestPath, &latest) || semver.Compare(latest.Version, pin.version) <= 0 {
			continue
		}
		version, err := module.EscapeVersion(pin.version)
		if err != nil {
			t.Fatal(err)
		}
		if !proxyInfo(t, escaped+"/@v/"+version+".info", &current) {
			continue
		}
		if behind := latest.Time.Sub(current.Time); behind > grammarGrace {
			t.Errorf("%s %s is %d days older than %s. Update its pin and verify the binding and highlight queries.",
				path, pin.version, int(behind.Hours()/24), latest.Version)
		}
	}
}

func TestGrammarIdentityMatchesModule(t *testing.T) {
	pins := grammarModulePins(t)
	data, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	used := make(map[string]string)
	for _, r := range mod.Require {
		used[r.Mod.Path] = r.Mod.Version
	}
	for path, pin := range pins {
		if used[path] != pin.version {
			t.Errorf("%s: syntax identity uses %s; go.mod uses %q", path, pin.version, used[path])
		}
	}
}

func grammarModulePins(t *testing.T) map[string]grammarSpec {
	t.Helper()
	pins := make(map[string]grammarSpec)
	for id, spec := range grammars {
		if old, ok := pins[spec.module]; ok && (old.version != spec.version || old.track != spec.track) {
			t.Fatalf("%s: conflicting pins for %s", id, spec.module)
		}
		pins[spec.module] = spec
	}
	return pins
}

// proxyInfo reads one Go module proxy reply; it skips the test when the
// proxy cannot be reached.
func proxyInfo(t *testing.T, path string, into any) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://proxy.golang.org/"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Skipf("the Go module proxy is not reachable: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Skipf("the Go module proxy answered %s for %s", response.Status, path)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(body, into)
	}
	if err != nil {
		t.Errorf("the Go module proxy reply for %s is not valid: %v", path, err)
		return false
	}
	return true
}
