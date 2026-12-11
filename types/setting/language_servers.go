package setting

import (
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"

	"crude/insight/catalog"
)

// MaxLanguageServers is the largest workspace process quota. The core-wide
// admission ceiling must not make an allowed workspace quota unreachable.
const MaxLanguageServers = 32

// LSPResolver is a detached, validated settings and catalog snapshot for
// resolving many files. Large projects pay validation and indexing once, not
// for every file or language in an assembly.
type LSPResolver struct {
	settings   LSP
	catalog    *catalog.Catalog
	extensions map[string]string
	canLaunch  bool
}

// PrepareResolver fixes the catalog and preferences for one batch.
func (s LSP) PrepareResolver() LSPResolver {
	s = CloneLSP(s)
	c := catalog.Current()
	r := LSPResolver{settings: s, catalog: c, extensions: make(map[string]string, len(s.Languages)),
		canLaunch: s.Enabled && s.validateCatalog(c) == nil}
	for id, cfg := range s.Languages {
		for _, ext := range cfg.Extensions {
			if old := r.extensions[ext]; old == "" || id < old {
				r.extensions[ext] = id
			}
		}
	}
	return r
}

func (r LSPResolver) customLanguage(ext string) string { return r.extensions[ext] }

func (s LSP) customLanguage(ext string) string {
	var best string
	for id, cfg := range s.Languages {
		if (best == "" || id < best) && slices.Contains(cfg.Extensions, ext) {
			best = id
		}
	}
	return best
}

// languageForPath uses the catalog first and then an exact custom extension.
// A duplicate custom extension is rejected for launch; detection alone is
// still deterministic when it sees unvalidated choices.
func languageForPath(c *catalog.Catalog, path string, custom func(string) string) (id string, language catalog.Language, builtin bool) {
	if language, ok := c.LanguageForPath(path, nil); ok {
		return language.ID, language, true
	}
	if ext := strings.ToLower(filepath.Ext(path)); ext != "" {
		return custom(ext), catalog.Language{}, false
	}
	return "", catalog.Language{}, false
}

func languageName(id string, language catalog.Language, builtin bool) (string, string, bool) {
	if id == "" {
		return "", "", false
	}
	if builtin && language.Name != "" {
		return id, language.Name, true
	}
	return id, id, true
}

// LanguageForPath names a catalog or custom language in the prepared batch.
func (r LSPResolver) LanguageForPath(path string) (id, name string, ok bool) {
	if r.catalog == nil {
		return "", "", false
	}
	return languageName(languageForPath(r.catalog, path, r.customLanguage))
}

// LanguageForPath names the language of a file the way launch resolution
// sees it: a catalog language, or a custom language by extension.
func (s LSP) LanguageForPath(path string) (id, name string, ok bool) {
	return languageName(languageForPath(catalog.Current(), path, s.customLanguage))
}

// defaultServer returns the catalog server for a language: the one whose
// command matches command when it is set, otherwise the first server.
func defaultServer(c *catalog.Catalog, language catalog.Language, command string) (catalog.Server, bool) {
	for _, id := range language.Servers {
		server, ok := c.Server(id)
		if !ok {
			continue
		}
		if command == "" || serverCommandBase(command) == serverCommandBase(server.Command) {
			return server, true
		}
	}
	return catalog.Server{}, false
}

// Catalog launch names omit native Windows executable and command-wrapper
// suffixes. Match their basenames using host filename rules, but preserve the
// configured command itself for launch and keep unrelated program names distinct.
func serverCommandBase(command string) string {
	name := filepath.Base(command)
	if runtime.GOOS == "windows" {
		name = strings.ToLower(name)
		switch filepath.Ext(name) {
		case ".exe", ".com", ".cmd", ".bat":
			name = strings.TrimSuffix(name, filepath.Ext(name))
		}
	}
	return name
}

func cloneJSONObject(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for key, value := range src {
		out[key] = cloneJSONValue(value)
	}
	return out
}

func cloneJSONValue(value any) any {
	// Preserve numeric types and typed maps/slices instead of JSON round-tripping.
	if value == nil {
		return nil
	}
	return cloneJSONReflect(reflect.ValueOf(value)).Interface()
}

func cloneJSONReflect(value reflect.Value) reflect.Value {
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.New(value.Type()).Elem()
		out.Set(cloneJSONReflect(value.Elem()))
		return out
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), cloneJSONReflect(iter.Value()))
		}
		return out
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(cloneJSONReflect(value.Index(i)))
		}
		return out
	case reflect.Array:
		out := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(cloneJSONReflect(value.Index(i)))
		}
		return out
	default:
		return value
	}
}

// Validate checks persisted configuration before any launch. Zero resource
// values mean inherit; negative and excessive values are not normalized away.
func (s LSP) Validate() error { return s.validateCatalog(catalog.Current()) }

func (s LSP) validateCatalog(c *catalog.Catalog) error {
	for _, bound := range []struct {
		name           string
		value, maximum int
	}{
		{"max_servers", s.MaxServers, MaxLanguageServers}, {"idle_timeout_seconds", s.IdleTimeoutSeconds, 86400},
		{"max_document_bytes", s.MaxDocumentBytes, 64 * 1024 * 1024}, {"server_threads", s.ServerThreads, 64},
		{"server_memory_mb", s.ServerMemoryMB, 65536}, {"update_debounce_ms", s.UpdateDebounceMS, 60000},
	} {
		if bound.value < 0 || bound.value > bound.maximum {
			return fmt.Errorf("%s must be between 0 (inherit) and %d", bound.name, bound.maximum)
		}
	}
	switch s.MinSeverity {
	case "", "error", "warning", "info", "hint":
	default:
		return fmt.Errorf("invalid minimum severity")
	}
	for command, rank := range s.ServerPriorities {
		if strings.TrimSpace(command) == "" || rank < 0 || rank > DefaultServerPriority {
			return fmt.Errorf("server priority must be between 0 and %d", DefaultServerPriority)
		}
	}
	extensions := map[string]string{}
	ids := make([]string, 0, len(s.Languages))
	for id := range s.Languages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cfg := s.Languages[id]
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("language identity is required")
		}
		_, builtin := c.Language(id)
		if !builtin && len(cfg.Extensions) == 0 {
			// A language the catalog does not have and no file
			// extension: the entry matches no file and cannot launch
			// anything, so it must not disable every other language.
			continue
		}
		if !builtin && (len(cfg.Extensions) == 0 || cfg.LanguageID == "" || strings.TrimSpace(cfg.Command) == "") {
			return fmt.Errorf("custom language %s needs extensions, language_id and command", id)
		}
		for _, ext := range cfg.Extensions {
			if !validLSPExtension(ext) {
				return fmt.Errorf("%s: extension %q must be lowercase and start with a dot", id, ext)
			}
			if owners := c.ExtensionOwners(ext); len(owners) > 0 && !slices.Contains(owners, id) {
				return fmt.Errorf("extension %s belongs to %s, not %s", ext, owners[0], id)
			}
			if owner, exists := extensions[ext]; exists && owner != id {
				return fmt.Errorf("extension %s belongs to %s, not %s", ext, owner, id)
			}
			extensions[ext] = id
		}
		for _, marker := range cfg.RootMarkers {
			if marker == "" || filepath.IsAbs(marker) || strings.ContainsAny(marker, "/\\\\") || strings.Contains(marker, "..") {
				return fmt.Errorf("%s: root markers must be filenames or filename globs", id)
			}
			if _, err := filepath.Match(marker, "file"); err != nil {
				return fmt.Errorf("%s: invalid root marker: %w", id, err)
			}
		}
		for name, value := range cfg.Environment {
			if name == "" || strings.ContainsAny(name, "=\x00\\") || strings.ContainsRune(value, 0) {
				return fmt.Errorf("%s: invalid environment variable", id)
			}
		}
		for _, object := range []map[string]any{cfg.Settings, cfg.InitializationOptions} {
			if !validJSONValue(reflect.ValueOf(object)) {
				return fmt.Errorf("%s: settings and initialization_options must contain JSON values", id)
			}
		}
	}
	return nil
}

func validLSPExtension(ext string) bool {
	return len(ext) > 1 && ext[0] == '.' && strings.ToLower(ext) == ext && !strings.ContainsAny(ext[1:], ". /\\\\*?[]\t\r\n")
}

func validJSONValue(value reflect.Value) bool {
	if !value.IsValid() {
		return true
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return true
		}
		return validJSONValue(value.Elem())
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String {
			return false
		}
		iter := value.MapRange()
		for iter.Next() {
			if !validJSONValue(iter.Value()) {
				return false
			}
		}
		return true
	case reflect.Array, reflect.Slice:
		for i := 0; i < value.Len(); i++ {
			if !validJSONValue(value.Index(i)) {
				return false
			}
		}
		return true
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	case reflect.Float32, reflect.Float64:
		return !math.IsNaN(value.Float()) && !math.IsInf(value.Float(), 0)
	default:
		return false
	}
}

// mergeJSONOver returns base with top overlaid. Nested objects merge; any
// other value in top wins.
func mergeJSONOver(base, top map[string]any) map[string]any {
	out := cloneJSONObject(base)
	if out == nil && len(top) > 0 {
		out = map[string]any{}
	}
	for key, value := range top {
		a, aok := out[key].(map[string]any)
		b, bok := value.(map[string]any)
		if aok && bok {
			out[key] = mergeJSONOver(a, b)
			continue
		}
		out[key] = cloneJSONValue(value)
	}
	return out
}
