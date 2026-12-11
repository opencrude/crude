package kernelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
)

const (
	maxSpecFile    = 1 << 20
	maxSpecEntries = 4096
)

var specNamePattern = regexp.MustCompile(`^[a-z0-9._-]+$`)

// kernelJSON is the kernel.json format
// (https://jupyter-client.readthedocs.io/en/stable/kernels.html#kernel-specs).
type kernelJSON struct {
	Argv                  []string          `json:"argv"`
	DisplayName           string            `json:"display_name"`
	Language              string            `json:"language"`
	Env                   map[string]string `json:"env"`
	InterruptMode         string            `json:"interrupt_mode"`
	KernelProtocolVersion string            `json:"kernel_protocol_version"`
}

// Specs lists the installed kernel specs, sorted by name. Discovery reads
// kernel.json files only; it never runs a program. The first spec of a name
// in search order wins.
func (s *Service) Specs(ctx context.Context) ([]Spec, error) {
	if s.isClosed() {
		return nil, ErrClosed
	}
	env := newEnvironment(s.environ, runtime.GOOS)
	var specs []Spec
	seen := map[string]bool{}
	for _, root := range jupyterRoots(runtime.GOOS, env, s.opts.SearchPaths) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, spec := range s.readSpecDir(filepath.Join(root, "kernels")) {
			if seen[spec.Name] {
				continue
			}
			seen[spec.Name] = true
			specs = append(specs, spec)
		}
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs, nil
}

// lookupSpec finds one installed spec by name.
func (s *Service) lookupSpec(ctx context.Context, name string) (Spec, error) {
	specs, err := s.Specs(ctx)
	if err != nil {
		return Spec{}, err
	}
	name = strings.ToLower(name)
	for _, spec := range specs {
		if spec.Name == name {
			return spec, nil
		}
	}
	return Spec{}, fmt.Errorf("%w: %s", ErrSpecNotFound, name)
}

func (s *Service) readSpecDir(dir string) []Spec {
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	entries, err := f.ReadDir(maxSpecEntries)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var specs []Spec
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if !specNamePattern.MatchString(name) {
			continue
		}
		resource := filepath.Join(dir, entry.Name())
		spec, err := readSpec(resource, name)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				s.logf("kernelruntime: skip kernel spec %s: %v", resource, err)
			}
			continue
		}
		specs = append(specs, spec)
	}
	return specs
}

// readSpec reads resource/kernel.json with a size bound.
func readSpec(resource, name string) (Spec, error) {
	f, err := os.Open(filepath.Join(resource, "kernel.json"))
	if err != nil {
		return Spec{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSpecFile+1))
	if err != nil {
		return Spec{}, err
	}
	if len(data) > maxSpecFile {
		return Spec{}, errors.New("kernel.json is too large")
	}
	var raw kernelJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return Spec{}, fmt.Errorf("decode kernel.json: %w", err)
	}
	if len(raw.Argv) == 0 || raw.Argv[0] == "" {
		return Spec{}, errors.New("kernel.json has no argv")
	}
	mode := raw.InterruptMode
	if mode != "message" {
		mode = "signal"
	}
	display := raw.DisplayName
	if display == "" {
		display = name
	}
	return Spec{
		Name:            name,
		DisplayName:     display,
		Language:        raw.Language,
		Argv:            raw.Argv,
		Env:             raw.Env,
		InterruptMode:   mode,
		ResourceDir:     resource,
		ProtocolVersion: raw.KernelProtocolVersion,
	}, nil
}

// jupyterRoots returns the Jupyter data folders in search order, as
// jupyter_core.paths.jupyter_path does, after the explicit extra folders:
// JUPYTER_PATH, the user data folder, environment prefixes and system folders.
func jupyterRoots(goos string, env environment, extra []string) []string {
	var roots []string
	add := func(dir string) {
		if dir == "" || !filepath.IsAbs(dir) {
			return
		}
		dir = filepath.Clean(dir)
		if !slices.Contains(roots, dir) {
			roots = append(roots, dir)
		}
	}
	for _, dir := range extra {
		add(dir)
	}
	for _, dir := range filepath.SplitList(env.get("JUPYTER_PATH")) {
		add(dir)
	}
	add(userDataDir(goos, env))
	for _, prefix := range envPrefixes(goos, env) {
		add(filepath.Join(prefix, "share", "jupyter"))
	}
	if goos == "windows" {
		if data := env.get("PROGRAMDATA"); data != "" {
			add(filepath.Join(data, "jupyter"))
		}
	} else {
		add("/usr/local/share/jupyter")
		add("/usr/share/jupyter")
	}
	return roots
}

// userDataDir is jupyter_core.paths.jupyter_data_dir.
func userDataDir(goos string, env environment) string {
	if dir := env.get("JUPYTER_DATA_DIR"); dir != "" {
		return dir
	}
	switch goos {
	case "windows":
		if appData := env.get("APPDATA"); appData != "" {
			return filepath.Join(appData, "jupyter")
		}
		return ""
	case "darwin":
		if home := env.get("HOME"); home != "" {
			return filepath.Join(home, "Library", "Jupyter")
		}
		return ""
	}
	if data := env.get("XDG_DATA_HOME"); data != "" {
		return filepath.Join(data, "jupyter")
	}
	if home := env.get("HOME"); home != "" {
		return filepath.Join(home, ".local", "share", "jupyter")
	}
	return ""
}

// envPrefixes returns the active virtual environment, Conda environment and
// the prefix of the python3 or python program on PATH.
func envPrefixes(goos string, env environment) []string {
	var prefixes []string
	for _, key := range []string{"VIRTUAL_ENV", "CONDA_PREFIX"} {
		if dir := env.get(key); dir != "" {
			prefixes = append(prefixes, dir)
		}
	}
	for _, name := range []string{"python3", "python"} {
		program := lookPath(goos, name, env.get("PATH"), env.get("PATHEXT"))
		if program == "" {
			continue
		}
		// Do not resolve links: a virtual environment's python links to the
		// base interpreter, but its prefix is the environment.
		dir := filepath.Dir(program)
		switch strings.ToLower(filepath.Base(dir)) {
		case "bin", "scripts":
			prefixes = append(prefixes, filepath.Dir(dir))
		default:
			if goos == "windows" {
				prefixes = append(prefixes, dir)
			}
		}
		break
	}
	return prefixes
}

// lookPath finds an executable in pathList without consulting the process
// environment.
func lookPath(goos, name, pathList, pathExt string) string {
	if strings.ContainsAny(name, `/\`) {
		if isExecutable(goos, name) {
			return name
		}
		return ""
	}
	exts := []string{""}
	if goos == "windows" {
		if pathExt == "" {
			pathExt = ".COM;.EXE;.BAT;.CMD"
		}
		exts = nil
		if filepath.Ext(name) != "" {
			exts = append(exts, "")
		}
		for _, ext := range strings.Split(pathExt, ";") {
			if ext != "" {
				exts = append(exts, strings.ToLower(ext))
			}
		}
	}
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			if isExecutable(goos, candidate) {
				return candidate
			}
		}
	}
	return ""
}

func isExecutable(goos, path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return goos == "windows" || info.Mode().Perm()&0o111 != 0
}

// environment is a KEY=VALUE list with platform key matching.
type environment struct {
	entries []string
	fold    bool
}

func newEnvironment(entries []string, goos string) environment {
	return environment{entries: entries, fold: goos == "windows"}
}

func (e environment) get(key string) string {
	value := ""
	for _, entry := range e.entries {
		k, v, ok := strings.Cut(entry, "=")
		if ok && e.sameKey(k, key) {
			value = v
		}
	}
	return value
}

func (e environment) lookup(key string) (string, bool) {
	value, found := "", false
	for _, entry := range e.entries {
		k, v, ok := strings.Cut(entry, "=")
		if ok && e.sameKey(k, key) {
			value, found = v, true
		}
	}
	return value, found
}

func (e environment) sameKey(a, b string) bool {
	if e.fold {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// merge returns the entries with the overrides applied. Override values may
// refer to base variables as $NAME or ${NAME}, as jupyter_client substitutes
// kernel spec env values; unknown references stay as written.
func (e environment) merge(overrides map[string]string) []string {
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(e.entries)+len(keys))
	for _, entry := range e.entries {
		k, _, _ := strings.Cut(entry, "=")
		if slices.ContainsFunc(keys, func(key string) bool { return e.sameKey(k, key) }) {
			continue
		}
		out = append(out, entry)
	}
	for _, key := range keys {
		out = append(out, key+"="+e.substitute(overrides[key]))
	}
	return out
}

var templatePattern = regexp.MustCompile(`\$(?:(\$)|([_a-zA-Z][_a-zA-Z0-9]*)|\{([_a-zA-Z][_a-zA-Z0-9]*)\})`)

// substitute is Python's string.Template.safe_substitute over the base
// environment.
func (e environment) substitute(value string) string {
	return templatePattern.ReplaceAllStringFunc(value, func(match string) string {
		groups := templatePattern.FindStringSubmatch(match)
		if groups[1] != "" {
			return "$"
		}
		name := groups[2] + groups[3]
		if v, ok := e.lookup(name); ok {
			return v
		}
		return match
	})
}

var argvPattern = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// substituteArgv replaces {connection_file} and {resource_dir} in argv, as
// jupyter_client's format_kernel_cmd does; other braces stay as written.
func substituteArgv(argv []string, values map[string]string) []string {
	out := make([]string, len(argv))
	for i, arg := range argv {
		out[i] = argvPattern.ReplaceAllStringFunc(arg, func(match string) string {
			if v, ok := values[match[1:len(match)-1]]; ok {
				return v
			}
			return match
		})
	}
	return out
}
