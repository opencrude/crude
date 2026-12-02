package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestCodexClientReleaseIsCurrent compares the declared Codex release with the
// current @openai/codex release on npm. The backend shows a model only to a
// client new enough for it, so a stale declaration hides model families from
// the picker (Crude once declared 0.148.0 and showed only the newest family).
// The test fails as soon as a newer release ships; update codexClientVersion
// and its comment then. It skips with -short or when the registry cannot be
// reached, because it tests the release, not the network.
func TestCodexClientReleaseIsCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: the current Codex release is read from the npm registry")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://registry.npmjs.org/@openai/codex/latest", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Skipf("the npm registry is not reachable: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Skipf("the npm registry answered HTTP %d", response.StatusCode)
	}
	var latest struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(response.Body).Decode(&latest); err != nil || latest.Version == "" {
		t.Fatalf("the npm registry reply has no version: %v", err)
	}
	if releaseOlder(codexClientVersion, latest.Version) {
		t.Fatalf("Crude declares Codex %s, but %s is the current @openai/codex release. "+
			"Set codexClientVersion to %s, or the backend hides newer models.", codexClientVersion, latest.Version, latest.Version)
	}
}

func TestReleaseOlderComparesNumerically(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.172.0", "0.173.0", true},
		{"0.99.0", "0.100.0", true},
		{"0.173.0", "0.173.0", false},
		{"0.173.1", "0.173.0", false},
		{"1.0.0", "0.999.9", false},
	} {
		if got := releaseOlder(c.a, c.b); got != c.want {
			t.Errorf("releaseOlder(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// releaseOlder reports whether release a is older than b. Both are
// MAJOR.MINOR.PATCH; a pre-release suffix is ignored.
func releaseOlder(a, b string) bool {
	parse := func(release string) [3]int {
		var out [3]int
		release, _, _ = strings.Cut(release, "-")
		for index, part := range strings.SplitN(release, ".", 3) {
			out[index], _ = strconv.Atoi(part)
		}
		return out
	}
	x, y := parse(a), parse(b)
	for index := range x {
		if x[index] != y[index] {
			return x[index] < y[index]
		}
	}
	return false
}
