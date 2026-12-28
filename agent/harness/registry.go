package harness

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed registry.json
var registrySnapshot []byte

//go:embed launchers.json
var launcherData []byte

// RegistryURL is the published copy of the official ACP agent registry.
const RegistryURL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"

// SelfID is the registry ID of Crude itself, started as an ACP agent with
// `crude --acp`. It lets one Crude session drive another Crude process, for
// example in a separate sandbox.
const SelfID = "crude"

// Agent is one registry entry.
type Agent struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Description  string       `json:"description"`
	Repository   string       `json:"repository,omitempty"`
	Website      string       `json:"website,omitempty"`
	Authors      []string     `json:"authors,omitempty"`
	License      string       `json:"license,omitempty"`
	LicenseURL   string       `json:"license_url,omitempty"`
	Distribution Distribution `json:"distribution"`
}

// Distribution lists the ways to start an agent: a binary archive for each
// platform, and packages that a launcher (see launchers.json) can run.
type Distribution struct {
	Binary   map[string]BinaryTarget
	Packages map[string]PackageTarget
}

// BinaryTarget is a downloadable archive that holds the agent program.
type BinaryTarget struct {
	Archive string            `json:"archive"`
	SHA256  string            `json:"sha256,omitempty"`
	Cmd     string            `json:"cmd"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// PackageTarget is a package that a launcher downloads and runs.
type PackageTarget struct {
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

const binaryKey = "binary"

// UnmarshalJSON reads the registry's distribution object: the "binary" key
// holds the archives for each platform, and every other key is a package runner.
func (d *Distribution) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*d = Distribution{}
	for key, value := range raw {
		if key == binaryKey {
			if err := json.Unmarshal(value, &d.Binary); err != nil {
				return fmt.Errorf("binary distribution: %w", err)
			}
			continue
		}
		var target PackageTarget
		if err := json.Unmarshal(value, &target); err != nil {
			return fmt.Errorf("%s distribution: %w", key, err)
		}
		if d.Packages == nil {
			d.Packages = make(map[string]PackageTarget)
		}
		d.Packages[key] = target
	}
	return nil
}

// MarshalJSON writes the same object that UnmarshalJSON reads.
func (d Distribution) MarshalJSON() ([]byte, error) {
	raw := make(map[string]any, len(d.Packages)+1)
	if len(d.Binary) > 0 {
		raw[binaryKey] = d.Binary
	}
	for key, value := range d.Packages {
		raw[key] = value
	}
	return json.Marshal(raw)
}

// Launcher is a package manager from launchers.json. ID is the name that the
// registry uses for it. In Install and Env, {dir} is the folder that Crude
// gives the package and {package} is the package.
type Launcher struct {
	ID      string            `json:"id"`
	Program string            `json:"program"`
	Install []string          `json:"install"`
	Env     map[string]string `json:"env"`
	// Bin is the folder of the installed programs in {dir}.
	Bin        string `json:"bin"`
	BinWindows string `json:"bin_windows"`
	Missing    string `json:"missing"`
}

var launchers = sync.OnceValue(func() []Launcher {
	var data struct {
		Launchers []Launcher `json:"launchers"`
	}
	if err := json.Unmarshal(launcherData, &data); err != nil {
		panic(fmt.Sprintf("harness: launchers.json: %v", err))
	}
	return data.Launchers
})

// Registry is a parsed agent registry.
type Registry struct {
	Version string  `json:"version"`
	Agents  []Agent `json:"agents"`
}

// ParseRegistry reads a registry document and checks every entry.
func ParseRegistry(data []byte) (*Registry, error) {
	var registry Registry
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&registry); err != nil {
		return nil, fmt.Errorf("read the agent registry: %w", err)
	}
	if len(registry.Agents) == 0 {
		return nil, errors.New("the agent registry has no agents")
	}
	seen := make(map[string]bool, len(registry.Agents))
	for _, agent := range registry.Agents {
		if agent.ID == "" || agent.Name == "" {
			return nil, errors.New("an agent registry entry has no id or name")
		}
		if seen[agent.ID] {
			return nil, fmt.Errorf("the agent registry lists %s two times", agent.ID)
		}
		seen[agent.ID] = true
		if agent.ID == SelfID {
			return nil, fmt.Errorf("the agent registry uses the reserved id %s", SelfID)
		}
		for platform, target := range agent.Distribution.Binary {
			if target.Archive == "" || target.Cmd == "" {
				return nil, fmt.Errorf("%s has an incomplete binary for %s", agent.ID, platform)
			}
		}
		for launcher, target := range agent.Distribution.Packages {
			if target.Package == "" {
				return nil, fmt.Errorf("%s has an empty %s package", agent.ID, launcher)
			}
		}
	}
	sort.Slice(registry.Agents, func(i, j int) bool {
		return strings.ToLower(registry.Agents[i].Name) < strings.ToLower(registry.Agents[j].Name)
	})
	return &registry, nil
}

var snapshot = sync.OnceValue(func() *Registry {
	registry, err := ParseRegistry(registrySnapshot)
	if err != nil {
		panic(fmt.Sprintf("harness: registry.json: %v", err))
	}
	return registry
})

// Snapshot returns the registry that ships with this Crude build.
func Snapshot() *Registry { return snapshot() }

// Lookup returns the entry with the id, or false.
func (r *Registry) Lookup(id string) (Agent, bool) {
	if r == nil {
		return Agent{}, false
	}
	for _, agent := range r.Agents {
		if agent.ID == id {
			return agent, true
		}
	}
	return Agent{}, false
}

// IDs returns every agent id, in display order.
func (r *Registry) IDs() []string {
	if r == nil {
		return nil
	}
	ids := make([]string, 0, len(r.Agents))
	for _, agent := range r.Agents {
		ids = append(ids, agent.ID)
	}
	return ids
}

// Catalog keeps the registry that this process uses: the newest copy that
// Crude downloaded, or the snapshot in the build. It refreshes the copy from
// RegistryURL at most once per RefreshInterval.
type Catalog struct {
	// Dir holds registry.json, the downloaded copy. Empty disables the cache.
	Dir string
	// Client downloads the registry. Nil uses a client with Crude's network settings.
	Client *http.Client
	// URL overrides RegistryURL, for tests.
	URL string

	mu         sync.Mutex
	current    *Registry
	refreshed  time.Time
	background sync.Once
}

// RefreshInterval is the shortest time between two registry downloads.
const RefreshInterval = 24 * time.Hour

const cachedRegistryName = "registry.json"

// Registry returns the current registry without network access.
func (c *Catalog) Registry() *Registry {
	if c == nil {
		return Snapshot()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != nil {
		return c.current
	}
	c.current = Snapshot()
	if c.Dir != "" {
		path := filepath.Join(c.Dir, cachedRegistryName)
		if data, err := os.ReadFile(path); err == nil {
			if registry, err := ParseRegistry(data); err == nil {
				c.current = mergeSnapshot(registry)
			}
			if info, err := os.Stat(path); err == nil {
				c.refreshed = info.ModTime()
			}
		}
	}
	return c.current
}

// mergeSnapshot keeps snapshot entries that a downloaded registry no longer
// lists, so an account that names one keeps working.
func mergeSnapshot(downloaded *Registry) *Registry {
	merged := &Registry{Version: downloaded.Version, Agents: slices.Clone(downloaded.Agents)}
	for _, agent := range Snapshot().Agents {
		if _, ok := downloaded.Lookup(agent.ID); !ok {
			merged.Agents = append(merged.Agents, agent)
		}
	}
	sort.Slice(merged.Agents, func(i, j int) bool {
		return strings.ToLower(merged.Agents[i].Name) < strings.ToLower(merged.Agents[j].Name)
	})
	return merged
}

// maxRegistryBytes bounds a downloaded registry.
const maxRegistryBytes = 8 << 20

// Refresh downloads the registry when the cached copy is older than
// RefreshInterval. A failure keeps the current registry.
func (c *Catalog) Refresh(ctx context.Context) error {
	if c == nil || c.Dir == "" {
		return nil
	}
	c.Registry()
	c.mu.Lock()
	due := time.Since(c.refreshed) >= RefreshInterval
	c.mu.Unlock()
	if !due {
		return nil
	}
	url := c.URL
	if url == "" {
		url = RegistryURL
	}
	client := httpsOnly(ctx, c.Client)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		c.markRefreshed()
		return fmt.Errorf("download the agent registry: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		c.markRefreshed()
		return fmt.Errorf("download the agent registry: HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxRegistryBytes+1))
	if err != nil {
		return fmt.Errorf("download the agent registry: %w", err)
	}
	if len(data) > maxRegistryBytes {
		c.markRefreshed()
		return errors.New("the downloaded agent registry is too large")
	}
	registry, err := ParseRegistry(data)
	if err != nil {
		c.markRefreshed()
		return err
	}
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(c.Dir, cachedRegistryName), data, 0o644); err != nil {
		return err
	}
	c.mu.Lock()
	c.current = mergeSnapshot(registry)
	c.refreshed = time.Now()
	c.mu.Unlock()
	return nil
}

// registryRefreshTimeout bounds the background download of the registry.
const registryRefreshTimeout = 30 * time.Second

// refreshInBackground starts one download of the registry for this process,
// so new agents and new versions are known next time. A failure keeps the
// copy that Crude has.
func (c *Catalog) refreshInBackground() {
	if c == nil || c.Dir == "" {
		return
	}
	c.background.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), registryRefreshTimeout)
			defer cancel()
			_ = c.Refresh(ctx)
		}()
	})
}

func (c *Catalog) markRefreshed() {
	c.mu.Lock()
	c.refreshed = time.Now()
	c.mu.Unlock()
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
