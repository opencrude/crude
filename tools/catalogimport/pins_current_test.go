package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"crude/internal/retry"

	"golang.org/x/mod/modfile"
)

// The catalog pins its upstream sources (pins.json), as the provider pins
// the Codex release it declares. A pin that falls behind makes Crude miss
// new servers, new file types, new generated-file rules and fixed editing
// patterns. These tests compare every pin with its upstream and fail when
// upstream moved on; then update pins.json (and for reviewed files the rules
// in authored.json) and run go run ./tools/catalogimport. They skip with
// -short or when upstream cannot be reached, because they test the pins, not
// the network. docs/reference/code-intelligence-catalog.md lists the rule.

// pinGrace is how far a pin of a daily feed may fall behind. The mason
// registry publishes a release almost every day; a pin that moved every day
// would rewrite catalog.json without a reason a reviewer can check.
const pinGrace = 14 * 24 * time.Hour

func loadPins(t *testing.T) Pins {
	t.Helper()
	var pins Pins
	if err := json.Unmarshal(pinsData, &pins); err != nil {
		t.Fatal(err)
	}
	return pins
}

// fetchUpstream reads a public upstream source. A network failure is a skip,
// but removal of a named input requires review.
func fetchUpstream(t *testing.T, url string) []byte {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: upstream pins require a network check")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token := os.Getenv("GITHUB_TOKEN"); token != "" && strings.HasPrefix(url, "https://api.github.com/") {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	var failure string
	var delay time.Duration
	for attempt := range 3 {
		if attempt > 0 && retry.Wait(ctx, delay) != nil {
			break
		}
		response, err := http.DefaultClient.Do(request.Clone(ctx))
		delay = retry.Exponential(attempt, time.Second, 4*time.Second)
		if err != nil {
			t.Skipf("%s is not reachable: %v", url, err)
		}
		if response.StatusCode == http.StatusOK {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, maxInputBytes+1))
			response.Body.Close()
			if readErr != nil {
				t.Skipf("could not read %s: %v", url, readErr)
			}
			if len(body) > maxInputBytes {
				t.Fatalf("upstream source exceeds the size limit: %s", url)
			}
			return body
		}
		response.Body.Close()
		if response.StatusCode == http.StatusNotFound {
			t.Fatalf("upstream removed %s; review this pin", url)
		}
		failure = response.Status
		delay = retry.ServerDelay(response, delay, time.Now())
	}
	t.Skipf("%s is not reachable: %s", url, failure)
	return nil
}

// sha256Hex is the SHA-256 that pins.json records for a file.
func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func TestMasonPinIsCurrent(t *testing.T) {
	pins := loadPins(t)
	var latest struct {
		Tag       string    `json:"tag_name"`
		Published time.Time `json:"published_at"`
	}
	if err := json.Unmarshal(fetchUpstream(t, "https://api.github.com/repos/mason-org/mason-registry/releases/latest"), &latest); err != nil || latest.Tag == "" {
		t.Fatalf("the mason registry release reply has no tag: %v", err)
	}
	if latest.Tag == pins.Mason.Release {
		return
	}
	var pinned struct {
		Published time.Time `json:"published_at"`
	}
	if err := json.Unmarshal(fetchUpstream(t, "https://api.github.com/repos/mason-org/mason-registry/releases/tags/"+pins.Mason.Release), &pinned); err != nil {
		t.Fatal(err)
	}
	if behind := latest.Published.Sub(pinned.Published); behind > pinGrace {
		t.Fatalf("pins.json uses mason registry %s, %d days older than %s. Set mason.release, url and sha256 to %s, then run go run ./tools/catalogimport.",
			pins.Mason.Release, int(behind.Hours()/24), latest.Tag, latest.Tag)
	}
}

func TestHelixPinIsCurrent(t *testing.T) {
	pins := loadPins(t)
	current := fetchUpstream(t, "https://raw.githubusercontent.com/helix-editor/helix/master/languages.toml")
	if sha256Hex(current) == pins.Helix.SHA256 {
		return
	}
	var commits []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(fetchUpstream(t, "https://api.github.com/repos/helix-editor/helix/commits?path=languages.toml&per_page=1"), &commits); err != nil || len(commits) == 0 {
		t.Fatalf("the Helix commit reply has no commit: %v", err)
	}
	if age := time.Since(commits[0].Commit.Committer.Date); age > pinGrace {
		t.Fatalf("Helix changed languages.toml %d days ago (%s) and pins.json still uses %s. Set helix.commit, url and sha256, then run go run ./tools/catalogimport.",
			int(age.Hours()/24), commits[0].SHA, pins.Helix.Commit)
	}
}

// The generated-file and vendored-path rules follow Linguist closely enough
// that a change upstream must be read: a new generator or lock file would
// otherwise be checked in the background and its problems shown as the
// project's.
func TestLinguistRulesAreCurrent(t *testing.T) {
	pins := loadPins(t)
	if len(pins.Linguist.Files) == 0 {
		t.Fatal("pins.json names no Linguist files")
	}
	for path, want := range pins.Linguist.Files {
		body := fetchUpstream(t, "https://raw.githubusercontent.com/github-linguist/linguist/main/"+path)
		if got := sha256Hex(body); got != want {
			t.Errorf("Linguist changed %s since commit %s. Read https://github.com/github-linguist/linguist/commits/main/%s, update %s, "+
				"run go run ./tools/catalogimport, then set linguist.files[%q] to %s and linguist.commit to the newest commit.",
				path, pins.Linguist.Commit, path, pins.Linguist.ReviewedInto, path, got)
		}
	}
}

// The editing rules (brackets, Enter, indentation, folding regions) are
// copied from VS Code's language configurations without rewrites, so a fix
// upstream (Lua indentation that ignored strings and comments) must reach
// Crude too.
func TestVSCodeLanguageConfigurationsAreCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: VS Code pins require a network check")
	}
	pins := loadPins(t)
	if len(pins.VSCode.Files) == 0 {
		t.Fatal("pins.json names no VS Code files")
	}
	// Each independent file can spend 15 seconds waiting for upstream.
	// Bound concurrency even when the test host has many CPUs. Acquire
	// after Parallel so queued subtests never hold a slot.
	reads := make(chan struct{}, 4)
	for path, want := range pins.VSCode.Files {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			reads <- struct{}{}
			defer func() { <-reads }()
			body := fetchUpstream(t, "https://raw.githubusercontent.com/microsoft/vscode/main/"+path)
			if got := sha256Hex(body); got != want {
				t.Errorf("VS Code changed %s since commit %s. Compare it with that commit, copy the changed rules into the languages that cite it in %s, "+
					"set vscode.files[%q] to %s, set vscode.commit and the commit in every note to the newest commit, then run go run ./tools/catalogimport.",
					path, pins.VSCode.Commit, pins.VSCode.ReviewedInto, path, got)
			}
		})
	}
}

// vscodeCitation is how an authored note names a copied VS Code file.
var vscodeCitation = regexp.MustCompile(`microsoft/vscode (extensions/[^ ,)]+) at ([0-9a-f]{40})(?:[^)]*SHA-256 ([0-9a-f]{64}))?`)

// Every VS Code file that an authored note cites is pinned at the commit the
// note names, with the SHA-256 the note names, and every pinned file is cited.
// Offline: it keeps the notes and the pins one list.
func TestVSCodePinsMatchAuthoredNotes(t *testing.T) {
	pins := loadPins(t)
	authored, err := os.ReadFile("../../insight/catalog/authored.json")
	if err != nil {
		t.Fatal(err)
	}
	cited := make(map[string]bool)
	for _, m := range vscodeCitation.FindAllStringSubmatch(string(authored), -1) {
		path, commit, sum := m[1], m[2], m[3]
		cited[path] = true
		want, pinned := pins.VSCode.Files[path]
		switch {
		case !pinned:
			t.Errorf("authored.json cites %s, which pins.json does not pin", path)
		case commit != pins.VSCode.Commit:
			t.Errorf("authored.json cites %s at %s; pins.json pins %s", path, commit, pins.VSCode.Commit)
		case sum != "" && sum != want:
			t.Errorf("authored.json names SHA-256 %s for %s; pins.json has %s", sum, path, want)
		}
	}
	for path := range pins.VSCode.Files {
		if !cited[path] {
			t.Errorf("pins.json pins %s, which no authored note cites", path)
		}
	}
}

// go-enry carries GitHub Linguist's language data, which the importer uses
// to name languages and their file types.
func TestGoEnryIsCurrent(t *testing.T) {
	data, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	const path = "github.com/go-enry/go-enry/v2"
	used := ""
	for _, r := range mod.Require {
		if r.Mod.Path == path {
			used = r.Mod.Version
		}
	}
	if used == "" {
		t.Fatalf("go.mod does not require %s", path)
	}
	var latest, current struct {
		Version string
		Time    time.Time
	}
	if err := json.Unmarshal(fetchUpstream(t, "https://proxy.golang.org/"+path+"/@latest"), &latest); err != nil || latest.Version == "" {
		t.Fatalf("the Go module proxy reply has no version: %v", err)
	}
	if latest.Version == used {
		return
	}
	if err := json.Unmarshal(fetchUpstream(t, "https://proxy.golang.org/"+path+"/@v/"+used+".info"), &current); err != nil {
		t.Fatal(err)
	}
	if behind := latest.Time.Sub(current.Time); behind > pinGrace {
		t.Fatalf("go.mod uses %s %s, %d days older than %s. Run go get %s@%s and go run ./tools/catalogimport.",
			path, used, int(behind.Hours()/24), latest.Version, path, latest.Version)
	}
}
