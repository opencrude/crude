package kernelruntime

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

var errSourceChanged = errors.New("the kernel location changed. Choose a kernel again")

// A location is immutable once published. Only opaque IDs and presentation
// data cross back to shells, never a URL, a command line or an environment.
type location struct {
	source Source
	dir    string
	server *server
	specs  []Spec
}

// Catalog returns the kernels available to a shell. Only a deliberate add or
// refresh reads an external location; merely opening a notebook is offline.
func (s *Service) Catalog(ctx context.Context, req SourceRequest) ([]Spec, error) {
	ctx, cancel := s.bind(ctx)
	defer cancel()
	if req != (SourceRequest{}) {
		if err := s.changeLocation(ctx, req); err != nil {
			return nil, err
		}
	}
	specs, err := s.Specs(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	for _, loc := range s.sources {
		specs = append(specs, loc.specs...)
	}
	s.mu.Unlock()
	for i, spec := range specs {
		specs[i] = Spec{Source: spec.Source, Name: spec.Name, DisplayName: spec.DisplayName, Language: spec.Language}
	}
	slices.SortFunc(specs, func(a, b Spec) int {
		if a.Source.Label != b.Source.Label {
			return strings.Compare(a.Source.Label, b.Source.Label)
		}
		if a.Source.ID != b.Source.ID {
			return strings.Compare(a.Source.ID, b.Source.ID)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return specs, nil
}

func (s *Service) changeLocation(ctx context.Context, req SourceRequest) error {
	n := 0
	for _, v := range []string{req.ServerURL, req.Environment, req.Refresh, req.Forget} {
		if v != "" {
			n++
		}
	}
	if n != 1 {
		return errors.New("choose one kernel location")
	}
	s.mu.Lock()
	if req.Forget != "" {
		defer s.mu.Unlock()
		for _, k := range s.kernels {
			if k.spec.Source.ID == req.Forget {
				return errors.New("shut down the kernels at this location first")
			}
		}
		delete(s.sources, req.Forget)
		return nil
	}
	old := s.sources[req.Refresh]
	s.mu.Unlock()
	loc := &location{source: Source{ID: randomHex(16)}}
	switch {
	case req.Refresh != "":
		if old == nil {
			return errSourceChanged
		}
		*loc = *old
	case req.ServerURL != "":
		server, err := parseServer(s.opts.Route, req.ServerURL)
		if err != nil {
			return err
		}
		loc.server = server
		loc.source.Label, loc.source.Remote = server.host, true
	default:
		if !filepath.IsAbs(req.Environment) {
			return errors.New("enter the full path of the environment folder on the core")
		}
		loc.dir = filepath.Clean(req.Environment)
		loc.source.Label = filepath.Base(loc.dir)
	}
	var err error
	if loc.server != nil {
		loc.specs, err = loc.server.specs(ctx)
		if err != nil {
			return err
		}
	} else {
		loc.specs = s.environmentSpecs(loc.dir)
	}
	if len(loc.specs) == 0 {
		return errors.New("no kernels found. Check the location or set up a kernel")
	}
	for i := range loc.specs {
		loc.specs[i].Source = loc.source
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed || s.sources[loc.source.ID] != old {
		return errSourceChanged
	}
	if old == nil && len(s.sources) >= 32 {
		return errors.New("forget an unused kernel location first")
	}
	s.sources[loc.source.ID] = loc
	return nil
}

func (s *Service) resolveSpec(ctx context.Context, id, name string) (Spec, *location, error) {
	if id == "" {
		spec, err := s.lookupSpec(ctx, name)
		return spec, nil, err
	}
	s.mu.Lock()
	loc := s.sources[id]
	s.mu.Unlock()
	if loc == nil {
		return Spec{}, nil, errSourceChanged
	}
	for _, sp := range loc.specs {
		if sp.Name == name {
			return sp, loc, nil
		}
	}
	return Spec{}, nil, ErrSpecNotFound
}

// Resolve bare commands against this prefix, never a same-named executable
// from the core's PATH. Leave the core process environment untouched.
func (s *Service) environmentSpecs(dir string) []Spec {
	specs := s.readSpecDir(filepath.Join(dir, "share", "jupyter", "kernels"))
	dirs := []string{filepath.Join(dir, "bin")}
	if runtime.GOOS == "windows" {
		dirs = append([]string{filepath.Join(dir, "Scripts"), dir, filepath.Join(dir, "Library", "bin")}, dirs...)
	}
	env := newEnvironment(s.environ, runtime.GOOS)
	path := strings.Join(dirs, string(filepath.ListSeparator))
	return slices.DeleteFunc(specs, func(sp Spec) bool {
		if !filepath.IsAbs(sp.Argv[0]) {
			if filepath.Base(sp.Argv[0]) != sp.Argv[0] {
				return true
			}
			sp.Argv[0] = lookPath(runtime.GOOS, sp.Argv[0], path, env.get("PATHEXT"))
		}
		return !isExecutable(runtime.GOOS, sp.Argv[0])
	})
}
