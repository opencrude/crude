// Package wasmcompile bounds compilation of admitted WebAssembly modules.
// It knows nothing about imports, instances, workspaces or permissions.
package wasmcompile

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
)

// Two cold modules may overlap (for example one requested and one
// speculative). Do not launch a full compiler team per document.
var lanes = make(chan struct{}, 2)

// Wazero keys its cache by the required version, not a Go replacement.
// The executable layout and exception tables can differ between them.
// Never share native code with another compiler or an unversioned build.
var compilerID = sync.OnceValue(func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path != "github.com/tetratelabs/wazero" {
			continue
		}
		if dep.Replace != nil {
			dep = dep.Replace
		}
		if dep.Version == "" || dep.Version == "(devel)" {
			return ""
		}
		id := sha256.Sum256([]byte(dep.Path + "@" + dep.Version))
		return fmt.Sprintf("compiler-%x", id[:12])
	}
	return ""
})

// Config keeps deadlines enforceable in every engine. The bundled guests
// do not expose DWARF traces; building and reloading their instruction
// maps would add millions of unnecessary cache reads.
func Config(pages uint32, cache wazero.CompilationCache) wazero.RuntimeConfig {
	cfg := wazero.NewRuntimeConfig().WithMemoryLimitPages(pages).
		WithCloseOnContextDone(true).WithDebugInfoEnabled(false)
	if cache != nil {
		cfg = cfg.WithCompilationCache(cache)
	}
	return cfg
}

// Slot belongs to exactly one immutable module and runtime configuration.
// Construct a new slot when either changes. Only a successful initialization
// is retained; a cancelled leader cannot poison the next request.
type Slot struct {
	mu      sync.Mutex
	ready   bool
	running *attempt
}

type attempt struct {
	done     chan struct{}
	loaders  int  // live Load calls waiting for this attempt, guarded by Slot.mu
	prepared bool // published by closing done
}

// Build prepares code, not guest instances. The owner supplies a verified
// private cache directory or an empty string. On success it owns the cache
// for the lifetime of the runtime.
type Build func(context.Context, wazero.CompilationCache) error

// Load runs build once on a calling worker. Concurrent callers can stop
// waiting independently. Never call it on an input or paint goroutine.
func (s *Slot) Load(ctx context.Context, dir string, build Build) error {
	return s.run(ctx, dir, build, nil)
}

// Prime uses the same build as Load. If no Load needs the result when it
// finishes, discard must close and clear the runtime. Otherwise the waiting
// callers receive it directly, without reading the cache a second time.
func (s *Slot) Prime(ctx context.Context, dir string, build Build, discard func() error) error {
	if dir == "" || compilerID() == "" {
		return nil
	}
	return s.run(ctx, dir, build, discard)
}

func (s *Slot) run(ctx context.Context, dir string, build Build, discard func() error) error {
	prime := discard != nil
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		if s.ready {
			s.mu.Unlock()
			return nil
		}
		if a := s.running; a != nil {
			if !prime {
				a.loaders++
			}
			s.mu.Unlock()
			select {
			case <-a.done:
				if prime && a.prepared {
					return nil
				}
				continue
			case <-ctx.Done():
				if !prime {
					s.mu.Lock()
					a.loaders--
					s.mu.Unlock()
				}
				return ctx.Err()
			}
		}
		s.running = &attempt{done: make(chan struct{})}
		s.mu.Unlock()
		break
	}
	var prepared, retained bool
	defer func() {
		s.mu.Lock()
		s.ready = retained
		s.running.prepared = prepared
		close(s.running.done)
		s.running = nil
		s.mu.Unlock()
	}()
	select {
	case lanes <- struct{}{}:
		defer func() { <-lanes }()
	case <-ctx.Done():
		return ctx.Err()
	}
	// Parallel compilation also gives wazero cancellation points between
	// functions (the single-worker path does not check between functions).
	// Limit scratch memory even when the host reports many logical CPUs.
	workers := min(6, max(2, (runtime.GOMAXPROCS(0)-1)/cap(lanes)))
	if prime {
		workers = 2
	}
	ctx = experimental.WithCompilationWorkers(ctx, workers)
	if dir != "" && compilerID() != "" {
		cache, err := wazero.NewCompilationCacheWithDir(filepath.Join(dir, compilerID()))
		if err == nil {
			err = build(ctx, cache)
			if err == nil {
				s.mu.Lock()
				retained = !prime || s.running.loaders > 0
				s.mu.Unlock()
				if retained {
					prepared = true
					return nil
				}
				// Keep the slot occupied until both resources have closed.
				err = discard()
				prepared = err == nil
			}
			_ = cache.Close(context.Background())
		}
		if prime {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err := build(ctx, nil)
	retained = err == nil
	return err
}
