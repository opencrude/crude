package sessionimport

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed sources.json
var sourcesData []byte

// Source is a coding agent whose sessions Crude can read.
type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Format names the reader of the agent's files.
	Format string `json:"format"`
	// Roots lists where the agent keeps its sessions, by platform ("all",
	// "linux", "darwin", "windows"). "~" is the home folder and "$NAME" an
	// environment variable; a root whose variable is not set is skipped.
	Roots map[string][]string `json:"roots"`
	// Maps names what the reader takes from the agent's files, for the
	// person's information.
	Maps []string `json:"maps"`
	// Agents lists the ACP registry names of the agent program, so that a
	// saved session can continue in it.
	Agents []string `json:"agents"`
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

// Sources returns the agents that Crude can read, in sources.json order.
func Sources() []Source {
	var data struct {
		Sources []Source `json:"sources"`
	}
	if err := json.Unmarshal(sourcesData, &data); err != nil {
		panic(fmt.Sprintf("sessionimport: sources.json: %v", err))
	}
	return data.Sources
}

// SourceByID returns the source with an id.
func SourceByID(id string) (Source, bool) {
	for _, source := range Sources() {
		if source.ID == id {
			return source, true
		}
	}
	return Source{}, false
}

// rootPaths returns the existing roots of a source on this computer, without
// duplicates, in the order that sources.json gives.
func (s Source) rootPaths(env Environment) []string {
	var out []string
	seen := make(map[string]bool)
	for _, key := range []string{"all", env.GOOS} {
		for _, pattern := range s.Roots[key] {
			path, ok := expandRoot(pattern, env)
			if !ok {
				continue
			}
			path = filepath.Clean(path)
			if seen[path] {
				continue
			}
			seen[path] = true
			if _, err := os.Stat(path); err == nil {
				out = append(out, path)
			}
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
