// Command webbuild writes the browser client bundle that the crude binary
// embeds (app/internal/webpage/dist): the Go WebAssembly client, the whole
// shell for browsers that run it themselves, the
// wasm_exec.js loader of the same Go toolchain and the vendored ghostty-web
// terminal. Run it from the repository root before go build; make build and
// the release scripts do.
//
//	go run ./tools/webbuild
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	clientPackage = "./app/internal/webclient"
	shellPackage  = "./app/deviceshell/deviceclient"
	ghosttyDir    = "third_party/ghostty-web"
	ghosttyStub   = "__vite-browser-external-2447137e.js"
)

func main() {
	out := flag.String("out", filepath.FromSlash("app/internal/webpage/dist"), "folder to write the bundle into")
	flag.Parse()
	if err := build(*out); err != nil {
		fmt.Fprintln(os.Stderr, "webbuild:", err)
		os.Exit(1)
	}
}

func build(out string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "crude-webbuild-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	overlay, err := corePaths(tmp)
	if err != nil {
		return err
	}
	client, shell := filepath.Join(tmp, "crude.wasm"), filepath.Join(tmp, "crude-shell.wasm")
	for output, source := range map[string]string{client: clientPackage, shell: shellPackage} {
		cmd := exec.Command("go", "build", "-trimpath", "-overlay", overlay, "-ldflags=-s -w", "-o", output, source)
		cmd.Env = browserEnv()
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("build %s: %w", source, err)
		}
	}
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return fmt.Errorf("find GOROOT: %w", err)
	}
	loader := filepath.Join(strings.TrimSpace(string(root)), "lib", "wasm", "wasm_exec.js")

	files := []struct {
		from, to string
		gzip     bool
	}{
		{client, "crude.wasm.gz", true},
		{shell, "crude-shell.wasm.gz", true},
		{loader, "wasm_exec.js", false},
		{filepath.Join(ghosttyDir, "ghostty-web.js"), "ghostty-web.js.gz", true},
		{filepath.Join(ghosttyDir, ghosttyStub), ghosttyStub, false},
	}
	keep := map[string]bool{".gitkeep": true}
	for _, f := range files {
		data, err := os.ReadFile(f.from)
		if err != nil {
			return err
		}
		if f.gzip {
			if data, err = compress(data); err != nil {
				return err
			}
		}
		if err := writeIfChanged(filepath.Join(out, f.to), data); err != nil {
			return err
		}
		keep[f.to] = true
	}
	// Drop files from older bundles, so the binary embeds only this one.
	entries, err := os.ReadDir(out)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !keep[entry.Name()] {
			if err := os.RemoveAll(filepath.Join(out, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// corePaths writes the overlay that gives the files of the browser build the
// path rules of the computer behind the browser (package corepath) in place of
// path/filepath, and returns its name.
func corePaths(tmp string) (string, error) {
	list := exec.Command("go", "list", "-deps", "-f", "{{if and .Module (not .Standard)}}{{$dir := .Dir}}{{range .GoFiles}}{{$dir}}{{\"\\t\"}}{{.}}{{\"\\n\"}}{{end}}{{end}}", clientPackage, shellPackage)
	list.Env, list.Stderr = browserEnv(), os.Stderr
	files, err := list.Output()
	if err != nil {
		return "", fmt.Errorf("list the files of the shell: %w", err)
	}
	root, err := os.Getwd()
	if err != nil {
		return "", err
	}
	replace := map[string]string{}
	for line := range strings.Lines(string(files)) {
		dir, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if rel, err := filepath.Rel(root, dir); !ok || err != nil || !filepath.IsLocal(rel) {
			continue // a module outside the repository
		}
		source := filepath.Join(dir, name)
		data, err := os.ReadFile(source)
		if err != nil {
			return "", err
		}
		changed := pathImport.ReplaceAll(data, []byte("\n${1}filepath \"crude/internal/corepath\""))
		if bytes.Equal(changed, data) {
			continue
		}
		copied := filepath.Join(tmp, fmt.Sprintf("%d-%s", len(replace), name))
		if err := os.WriteFile(copied, changed, 0o644); err != nil {
			return "", err
		}
		replace[source] = copied
	}
	data, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		return "", err
	}
	overlay := filepath.Join(tmp, "overlay.json")
	return overlay, os.WriteFile(overlay, data, 0o644)
}

// pathImport is the import of path/filepath under its own name.
var pathImport = regexp.MustCompile(`\n(\t|import )"path/filepath"`)

func browserEnv() []string {
	return append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
}

// compress writes a gzip stream with a fixed header, so the same input
// gives the same bytes on every machine.
func compress(data []byte) ([]byte, error) {
	var b bytes.Buffer
	zw, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// writeIfChanged keeps the file's time when its bytes are the same, so go
// build does not rebuild the binary for nothing.
func writeIfChanged(name string, data []byte) error {
	if old, err := os.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return nil
	}
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}
