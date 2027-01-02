package sessionimport

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

//go:embed sources.json
var sourcesData []byte

// Source is a coding agent whose sessions Crude can read.
type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Readers are the AgentsView readers of the agent's stores, with where
	// each store is. One agent can keep sessions in more than one store,
	// such as the editor and the command line program of Cursor.
	Readers []ReaderSpec `json:"readers"`
	// Maps names what the readers take from the agent's files, for the
	// person's information.
	Maps []string `json:"maps"`
	// Agents lists the ACP registry names of the agent program, so that a
	// saved session can continue in it.
	Agents []string `json:"agents"`
}

// ReaderSpec is one store of an agent and the reader of its files.
type ReaderSpec struct {
	// Reader is the AgentsView reader, such as "claude".
	Reader string `json:"reader"`
	// Roots lists where the agent keeps the store, by platform ("all",
	// "linux", "darwin", "windows"). "~" is the home folder and "$NAME" an
	// environment variable; a root whose variable is not set is skipped.
	Roots map[string][]string `json:"roots"`
	// Store names the SQLite database in the root, when the store is one.
	// Crude reads a private copy of it.
	Store string `json:"store,omitempty"`
	// Sidecars are folders in the root that hold files that the database
	// names, such as saved tool outputs. The copy reaches them read-only.
	Sidecars []string `json:"sidecars,omitempty"`
}

// Environment is what a reader needs from the computer. Tests give their own.
type Environment struct {
	Home string
	// GOOS is the platform, as runtime.GOOS spells it.
	GOOS string
	// Getenv reads an environment variable.
	Getenv func(string) string
}

// HostEnvironment is the environment of this process.
func HostEnvironment() Environment {
	home, _ := os.UserHomeDir()
	return Environment{Home: home, GOOS: runtime.GOOS, Getenv: os.Getenv}
}

// Sources returns the agents that Crude can read, in sources.json order. The
// list is the caller's own, but not what its entries hold.
func Sources() []Source { return slices.Clone(readSources()) }

// readSources reads the list once: every row of a chat list asks for its source.
var readSources = sync.OnceValue(func() []Source {
	var data struct {
		Sources []Source `json:"sources"`
	}
	if err := json.Unmarshal(sourcesData, &data); err != nil {
		panic(fmt.Sprintf("sessionimport: sources.json: %v", err))
	}
	return data.Sources
})

// SourceByID returns the source with an id.
func SourceByID(id string) (Source, bool) {
	for _, source := range readSources() {
		if source.ID == id {
			return source, true
		}
	}
	return Source{}, false
}

// rootPaths returns the existing roots of a store on this computer, without
// duplicates, in the order that sources.json gives.
func (r ReaderSpec) rootPaths(env Environment) []string {
	paths := r.candidates(env)
	var out []string
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (r ReaderSpec) candidates(env Environment) []string {
	var out []string
	seen := make(map[string]bool)
	for _, key := range []string{"all", env.GOOS} {
		for _, pattern := range r.Roots[key] {
			path, ok := expandRoot(pattern, env)
			if !ok {
				continue
			}
			path = filepath.Clean(path)
			if seen[path] {
				continue
			}
			seen[path] = true
			out = append(out, path)
		}
	}
	return out
}

func expandRoot(pattern string, env Environment) (string, bool) {
	switch {
	case pattern == "~" || strings.HasPrefix(pattern, "~/"):
		if env.Home == "" {
			return "", false
		}
		return filepath.Join(env.Home, filepath.FromSlash(strings.TrimPrefix(pattern, "~"))), true
	case strings.HasPrefix(pattern, "$"):
		name, rest, _ := strings.Cut(pattern[1:], "/")
		value := ""
		if env.Getenv != nil {
			value = env.Getenv(name)
		}
		if value == "" {
			return "", false
		}
		return filepath.Join(value, filepath.FromSlash(rest)), true
	}
	return filepath.FromSlash(pattern), true
}
