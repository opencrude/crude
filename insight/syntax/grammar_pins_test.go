package syntax

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// grammarModules are the grammar modules that registry.go links. Their
// highlight queries are copied into queries/, so a grammar that falls
// behind keeps parse errors and highlight patterns that upstream fixed.
var grammarModules = []string{
	"github.com/tree-sitter/tree-sitter-go",
	"github.com/tree-sitter/tree-sitter-python",
	"github.com/tree-sitter/tree-sitter-javascript",
	"github.com/tree-sitter/tree-sitter-typescript",
}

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
	for _, path := range grammarModules {
		version := used[path]
		if version == "" {
			t.Errorf("go.mod does not require %s", path)
			continue
		}
		var latest, current struct {
			Version string
			Time    time.Time
		}
		if !proxyInfo(t, path+"/@latest", &latest) || semver.Compare(latest.Version, version) <= 0 {
			continue
		}
		if !proxyInfo(t, path+"/@v/"+version+".info", &current) {
			continue
		}
		if behind := latest.Time.Sub(current.Time); behind > grammarGrace {
			t.Errorf("go.mod uses %s %s, %d days older than %s. Update the module, compare its queries/highlights.scm with queries/, "+
				"and set the grammar identity in registry.go and docs/reference/native-syntax.md.", path, version, int(behind.Hours()/24), latest.Version)
		}
	}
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
