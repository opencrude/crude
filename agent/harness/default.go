package harness

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/buildinfo"
)

// Harness is the set of parts that let Crude drive ACP agents: the
// registry, the installer, the running processes and the session bindings.
type Harness struct {
	Catalog   *Catalog
	Installer *Installer
	Pool      *Pool
	Bindings  *Bindings
	Runner    *Runner

	modelsMu sync.Mutex
	models   map[string]cachedModels
}

type cachedModels struct {
	at     time.Time
	models []provider.ModelInfo
}

// modelsLifetime is how long a model list of an agent stays valid.
const modelsLifetime = 10 * time.Minute

// New makes a harness that keeps its files in dir.
func New(dir string) *Harness {
	catalog := &Catalog{Dir: dir}
	installer := &Installer{Catalog: catalog, Dir: filepath.Join(dir, "installed")}
	pool := &Pool{Installer: installer}
	bindings := &Bindings{Path: filepath.Join(dir, "sessions.json")}
	return &Harness{
		Catalog: catalog, Installer: installer, Pool: pool, Bindings: bindings,
		Runner: &Runner{Pool: pool, Bindings: bindings, Commands: &CommandLists{Path: filepath.Join(dir, "commands.json")}},
	}
}

var (
	defaultDirMu sync.Mutex
	defaultDir   string
)

// SetDataDir sets the Crude data folder of the default harness. The core
// calls it before the first turn; it has no effect after the harness exists.
func SetDataDir(dataDir string) {
	defaultDirMu.Lock()
	defaultDir = dataDir
	defaultDirMu.Unlock()
}

var defaultHarness = sync.OnceValue(func() *Harness {
	defaultDirMu.Lock()
	dataDir := defaultDir
	defaultDirMu.Unlock()
	owned := dataDir != ""
	if !owned {
		if home, err := buildinfo.Home(); err == nil {
			dataDir = filepath.Join(home, buildinfo.DataDir())
		}
	}
	dir := ""
	if dataDir != "" {
		dir = filepath.Join(dataDir, "agents")
	}
	h := New(dir)
	if owned {
		// Only the core sets the folder, and a home has one core.
		removeOldToolDirs(h.Installer.accountsDir())
	}
	return h
})

var closedOnce sync.Once

// Shutdown ends the agent programs of the default harness, if it exists.
func Shutdown() {
	closedOnce.Do(func() {
		if started.Load() {
			Default().Close()
		}
	})
}

// Default returns the harness of this Crude process, with its files in the
// Crude data folder.
func Default() *Harness {
	started.Store(true)
	return defaultHarness()
}

var started atomic.Bool

// lazyRunner makes the default harness on first use, so a process that
// never drives an ACP agent does not read the data folder for it.
type lazyRunner struct{}

func (lazyRunner) RunTurn(ctx context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	return Default().Runner.RunTurn(ctx, turn)
}

// Install connects the default harness to the turn loop and to model
// listing. Every agent that Crude makes after this can run on an ACP account.
func Install() {
	turnloop.SetExternalRunner(lazyRunner{})
	provider.SetExternalModelLister(func(ctx context.Context, p *provider.Provider) ([]provider.ModelInfo, error) {
		return Default().ListModels(ctx, p)
	})
}

// ListModels returns the models that an ACP agent offers. The first entry is
// always the agent's own default, so an account works before the list is
// known. An agent with the models of another account offers those.
func (h *Harness) ListModels(ctx context.Context, p *provider.Provider) ([]provider.ModelInfo, error) {
	if models, linked, err := linkedModels(ctx, p); linked {
		return models, err
	}
	want, err := h.Pool.launchOwn(p)
	if err != nil {
		return nil, err
	}
	if room := want.address.CleanRoom; room != nil {
		// A clean room offers the models of its accounts. Listing them must
		// not start a virtual machine.
		rooms, err := installedCleanRooms()
		if err != nil {
			return nil, err
		}
		listed, err := rooms.Models(ctx, *room)
		if err != nil {
			return nil, err
		}
		return append([]provider.ModelInfo{{ID: DefaultModel, Name: "Clean room default"}}, listed...), nil
	}
	key := want.key
	h.modelsMu.Lock()
	if cached, ok := h.models[key]; ok && time.Since(cached.at) < modelsLifetime {
		h.modelsMu.Unlock()
		return append([]provider.ModelInfo(nil), cached.models...), nil
	}
	h.modelsMu.Unlock()

	proc, err := h.Pool.get(ctx, want, nil)
	if err != nil {
		return nil, err
	}
	defer proc.release()
	cwd, err := buildinfo.Home()
	if err != nil {
		cwd = string(filepath.Separator)
	}
	id, err := h.Runner.create(ctx, proc, cwd, nil)
	if err != nil {
		return nil, err
	}
	route := proc.client.route(id)
	models := []provider.ModelInfo{{ID: DefaultModel, Name: "Agent default"}}
	if option, ok := route.option(acp.SessionConfigOptionCategoryModel); ok {
		for _, choice := range selectOptions(option) {
			name := choice.Name
			if name == "" {
				name = string(choice.Value)
			}
			if string(choice.Value) == DefaultModel {
				continue
			}
			models = append(models, provider.ModelInfo{ID: string(choice.Value), Name: name})
		}
	}
	// The session existed only to read the list.
	capabilities := proc.init.AgentCapabilities.SessionCapabilities
	switch {
	case capabilities.Delete != nil:
		_, _ = proc.conn.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: id})
	case capabilities.Close != nil:
		_, _ = proc.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: id})
	}
	proc.client.forget(id)

	h.modelsMu.Lock()
	if h.models == nil {
		h.models = make(map[string]cachedModels)
	}
	h.models[key] = cachedModels{at: time.Now(), models: models}
	h.modelsMu.Unlock()
	return append([]provider.ModelInfo(nil), models...), nil
}

// Close ends every agent program that the harness started.
func (h *Harness) Close() {
	h.Pool.Close()
	h.Runner.tools.close()
}
