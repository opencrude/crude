package setting

import (
	"reflect"
	"testing"
)

func TestLanguageCatalogWireAndRoots(t *testing.T) {
	s := DefaultLSP()
	for _, tc := range []struct{ ext, command, wire, marker string }{
		{".go", "gopls", "go", "go.work"}, {".rs", "rust-analyzer", "rust", "Cargo.toml"},
		{".py", "pyright-langserver", "python", "pyproject.toml"}, {".zig", "zls", "zig", "build.zig"},
		{".cs", "csharp-ls", "csharp", "*.slnx"}, {".c", "clangd", "c", "compile_commands.json"},
		{".mjs", "typescript-language-server", "javascript", "package.json"}, {".cjs", "typescript-language-server", "javascript", "jsconfig.json"},
		{".mts", "typescript-language-server", "typescript", "tsconfig.json"}, {".cts", "typescript-language-server", "typescript", "tsconfig.json"},
		{".jsx", "typescript-language-server", "javascriptreact", "package.json"}, {".tsx", "typescript-language-server", "typescriptreact", "package.json"},
		{".html", "vscode-html-language-server", "html", ""}, {".scss", "vscode-css-language-server", "scss", ""},
		{".less", "vscode-css-language-server", "less", ""}, {".json", "vscode-json-language-server", "json", ""},
		{".lua", "lua-language-server", "lua", ""}, {".odin", "ols", "odin", ""},
	} {
		spec, ok := s.ResolveServer("file" + tc.ext)
		if !ok || spec.Command != tc.command || spec.LanguageID != tc.wire {
			t.Fatalf("%s: %+v %v", tc.ext, spec, ok)
		}
		if tc.marker != "" {
			found := false
			for _, m := range spec.RootMarkers {
				found = found || m == tc.marker
			}
			if !found {
				t.Fatalf("%s missing %s", tc.ext, tc.marker)
			}
		}
	}
}

func TestPreparedLSPResolverKeepsLaunchChecksAndDetachedSettings(t *testing.T) {
	s := DefaultLSP()
	s.Languages["fixture"] = LSPLanguage{Enabled: true, Command: "fixture-lsp", Args: []string{"original"}, Extensions: []string{".fxl"}, LanguageID: "fixture"}
	prepared := s.PrepareResolver()
	for _, path := range []string{"main.go", "Dockerfile", "custom.FXL", "unmatched"} {
		originalSpec, originalOK := s.ResolveServer(path)
		if spec, ok := prepared.ResolveServer(path); ok != originalOK || !reflect.DeepEqual(spec, originalSpec) {
			t.Fatalf("prepared launch for %s: %+v %v, want %+v %v", path, spec, ok, originalSpec, originalOK)
		}
	}
	s.Languages["fixture"].Args[0] = "changed"
	s.Languages["fixture"].Extensions[0] = ".changed"
	if spec, ok := prepared.ResolveServer("custom.fxl"); !ok || len(spec.Args) != 1 || spec.Args[0] != "original" {
		t.Fatalf("changing the settings mutated an in-flight batch: %+v, %v", spec, ok)
	}
	s.Languages["bad"] = LSPLanguage{Enabled: true, Command: "conflicting", Extensions: []string{".changed"}, LanguageID: "conflicting"}
	if _, ok := s.PrepareResolver().ResolveServer("custom.changed"); ok {
		t.Fatal("prepared resolution bypassed duplicate-extension validation")
	}
}

func TestExternalLanguagesAndAutoDetect(t *testing.T) {
	s := DefaultLSP()
	s.AutoDetect = false
	if _, ok := s.ResolveServer("a.go"); ok {
		t.Fatal("auto-detect off started built-in")
	}
	s.Languages["fixture"] = LSPLanguage{Enabled: true, Command: "fixture-lsp", Args: []string{"a spaced argument"}, Extensions: []string{".fxl"}, LanguageID: "fixture", RootMarkers: []string{"fixture.toml"}}
	spec, ok := s.ResolveServer("a.fxl")
	if !ok || spec.LanguageID != "fixture" || spec.Args[0] != "a spaced argument" {
		t.Fatalf("custom: %+v %v", spec, ok)
	}
	lang := s.Languages["fixture"]
	lang.Enabled = false
	s.Languages["fixture"] = lang
	if _, ok := s.ResolveServer("a.fxl"); ok {
		t.Fatal("disabled custom started")
	}
	s.Languages["go"] = LSPLanguage{Enabled: true, Command: "external-go"}
	if _, ok := s.ResolveServer("a.go"); !ok {
		t.Fatal("explicit external disabled by auto-detect")
	}
	s.Enabled = false
	if _, ok := s.ResolveServer("a.go"); ok {
		t.Fatal("master switch ignored")
	}
}

func TestLSPHintsAndDetachedSettings(t *testing.T) {
	s := DefaultLSP()
	before := CloneLSP(s)
	goSpec, _ := s.ResolveServer("a.go")
	if goSpec.Environment["GOMAXPROCS"] != "2" || goSpec.Environment["GOMEMLIMIT"] != "1024MiB" {
		t.Fatal(goSpec)
	}
	if goSpec.Settings["gopls"].(map[string]any)["staticcheck"] != false {
		t.Fatal("default unexpectedly starts heavyweight dependency analysis")
	}
	goCfg := LSPLanguage{Enabled: true}
	goCfg.Settings = map[string]any{"gopls": map[string]any{"staticcheck": true}}
	s.Languages["go"] = goCfg
	explicit, _ := s.ResolveServer("a.go")
	if explicit.Settings["gopls"].(map[string]any)["staticcheck"] != true {
		t.Fatal("explicit deep analysis disabled")
	}
	s.Languages["go"] = before.Languages["go"]
	ts, _ := s.ResolveServer("a.ts")
	if ts.InitializationOptions["maxTsServerMemory"] != 1024 || ts.InitializationOptions["tsserver"].(map[string]any)["useSyntaxServer"] != "never" {
		t.Fatal(ts)
	}
	rust := LSPLanguage{Enabled: true}
	rust.Settings = map[string]any{"rust-analyzer": map[string]any{"numThreads": 7, "cargo": map[string]any{"jobs": 8}, "nested": []any{map[string]any{"keep": true}}}}
	rust.InitializationOptions = map[string]any{"cachePriming": map[string]any{"numThreads": 9}}
	s.Languages["rust"] = rust
	r, _ := s.ResolveServer("a.rs")
	if r.InitializationOptions["numThreads"] != 7 || r.InitializationOptions["cachePriming"].(map[string]any)["numThreads"] != 9 {
		t.Fatal(r)
	}
	r.Settings["rust-analyzer"].(map[string]any)["nested"].([]any)[0].(map[string]any)["keep"] = false
	if !s.Languages["rust"].Settings["rust-analyzer"].(map[string]any)["nested"].([]any)[0].(map[string]any)["keep"].(bool) {
		t.Fatal("resolve aliased nested settings")
	}
	clone := NormalizeLSP(s)
	clone.Languages["rust"].InitializationOptions["cachePriming"].(map[string]any)["numThreads"] = 20
	if s.Languages["rust"].InitializationOptions["cachePriming"].(map[string]any)["numThreads"] != 9 {
		t.Fatal("normalize aliased input")
	}
	s.Languages["rust"] = before.Languages["rust"]
	if !reflect.DeepEqual(s, before) {
		t.Fatal("resolve mutated source")
	}
	for _, args := range [][]string{{"-j", "6"}, {"-j=6"}, {"-j6"}} {
		cfg := LSPLanguage{Enabled: true, Command: "clangd"}
		cfg.Args = args
		s.Languages["cpp"] = cfg
		c, _ := s.ResolveServer("a.cpp")
		if !reflect.DeepEqual(c.Args, args) {
			t.Fatalf("jobs overridden: %v", c.Args)
		}
	}
}

func TestLSPValidationRejectsBoundsCollisionsAndNonJSON(t *testing.T) {
	for _, change := range []func(*LSP){
		func(s *LSP) { s.MaxServers = -1 }, func(s *LSP) { s.ServerThreads = 65 }, func(s *LSP) { s.ServerMemoryMB = 65537 },
		func(s *LSP) { s.MaxDocumentBytes = 64*1024*1024 + 1 }, func(s *LSP) { s.IdleTimeoutSeconds = 86401 },
		func(s *LSP) {
			s.Languages["ruby"] = LSPLanguage{Command: "ruby-lsp", LanguageID: "ruby", Extensions: []string{".go"}}
		},
		func(s *LSP) {
			cfg := LSPLanguage{Enabled: true}
			cfg.Settings = map[string]any{"bad": func() {}}
			s.Languages["go"] = cfg
		},
	} {
		s := DefaultLSP()
		change(&s)
		if s.Validate() == nil {
			t.Fatal("invalid config accepted")
		}
		if _, ok := s.ResolveServer("a.go"); ok {
			t.Fatal("invalid config launched")
		}
	}
}

// Environment variable names that contain a digit, a letter, or other
// ordinary characters must be accepted. The name must be rejected only when
// it is empty, or when it contains "=", "\", or a NUL byte (the form shell
// quoting and the kernel can carry through). A previous check matched the
// literal text "\x00" (backslash, x, 0, 0) instead of the NUL byte, so names
// containing "0" or a lowercase "x" were wrongly refused and silently turned
// the language's server off.
func TestLSPValidationAcceptsOrdinaryEnvironmentNamesAndRejectsBadOnes(t *testing.T) {
	for _, name := range []string{"PORT_8080", "VERSION_10", "MY_VAR_x", "EXTRA_PATH", "HOME", "PATH"} {
		s := DefaultLSP()
		s.Languages["go"] = LSPLanguage{Enabled: true, Environment: map[string]string{name: "value"}}
		if err := s.Validate(); err != nil {
			t.Fatalf("ordinary environment name %q rejected: %v", name, err)
		}
		if _, ok := s.ResolveServer("main.go"); !ok {
			t.Fatalf("ordinary environment name %q turned the server off", name)
		}
	}
	for _, name := range []string{"", "A=B", "WITH\\SLASH", "A\x00B"} {
		s := DefaultLSP()
		s.Languages["go"] = LSPLanguage{Enabled: true, Environment: map[string]string{name: "value"}}
		if err := s.Validate(); err == nil {
			t.Fatalf("invalid environment name %q accepted", name)
		}
		if _, ok := s.ResolveServer("main.go"); ok {
			t.Fatalf("invalid environment name %q launched a server", name)
		}
	}
}

// A saved entry for a language the catalog does not have, with no file
// extension, matches no file. It must not turn off every other language.
func TestStaleLanguageEntryDoesNotDisableOtherLanguages(t *testing.T) {
	s := DefaultLSP()
	s.Languages["old-language-name"] = LSPLanguage{Enabled: true, Command: "old-server", Args: []string{"--stdio"}}
	if err := s.Validate(); err != nil {
		t.Fatalf("stale entry rejected the whole configuration: %v", err)
	}
	if spec, ok := s.ResolveServer("main.go"); !ok || spec.Command != "gopls" {
		t.Fatalf("go after a stale entry = %+v %v", spec, ok)
	}
}

// The ordinary resolved server must offer useful semantic colors without a
// fixture-only initialization object. Explicit settings still win in both
// the startup and later workspace/configuration views.
func TestSemanticServerDefaultsRespectExplicitChoices(t *testing.T) {
	for _, tc := range []struct {
		name           string
		settings, init map[string]any
		want           bool
	}{
		{"default", nil, nil, true},
		{"settings-off", map[string]any{"gopls": map[string]any{"semanticTokens": false}}, nil, false},
		{"startup-off", nil, map[string]any{"semanticTokens": false}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultLSP()
			cfg.Languages["go"] = LSPLanguage{Enabled: true, Settings: tc.settings, InitializationOptions: tc.init}
			spec, ok := cfg.ResolveServer("source.go")
			if !ok {
				t.Fatal("catalog server unavailable")
			}
			section, ok := spec.Settings["gopls"].(map[string]any)
			if !ok || section["semanticTokens"] != tc.want || spec.InitializationOptions["semanticTokens"] != tc.want {
				t.Fatalf("startup and workspace settings differ: %+v", spec)
			}
		})
	}
}
