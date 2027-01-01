//go:build !windows

package clipboard

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"crude/internal/fileuri"
)

// fileCommand uses the same display authority as the text clipboard. Never
// read XWayland as a substitute for an empty Wayland selection.
func fileCommand(write bool) []string {
	readers, _ := sessionBackends(runtime.GOOS, os.Getenv)
	if len(readers) == 0 {
		return nil
	}
	switch readers[0].install {
	case "wl-clipboard":
		if write {
			return []string{"wl-copy", "--type", "text/uri-list"}
		}
		return []string{"wl-paste", "--no-newline", "--type", "text/uri-list"}
	case "xclip":
		mode := "-o"
		if write {
			mode = "-i"
		}
		return []string{"xclip", "-selection", "clipboard", mode, "-target", "text/uri-list"}
	}
	return nil
}

// ReadFiles reads a file manager selection, never ordinary clipboard text.
func ReadFiles() ([]string, uint32, error) {
	lock.Lock()
	defer lock.Unlock()
	args := fileCommand(false)
	if len(args) == 0 {
		return nil, 0, errUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, err
	}
	if err = cmd.Start(); err != nil {
		return nil, 0, err
	}
	const limit = 512 << 10
	data, err := io.ReadAll(io.LimitReader(pipe, limit+1))
	_ = pipe.Close()
	wait := cmd.Wait()
	if err != nil || len(data) > limit {
		return nil, 0, errUnavailable
	}
	if wait != nil {
		return nil, 0, wait
	}
	var paths []string
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		path, err := fileuri.LocalPath(line)
		if err != nil || !filepath.IsAbs(path) || len(paths) >= 128 {
			return nil, 0, errUnsupported
		}
		paths = append(paths, path)
	}
	return paths, 0, nil
}

// WriteFiles offers references as text/uri-list, never as a shell command.
func WriteFiles(paths []string) (uint32, error) {
	lock.Lock()
	defer lock.Unlock()
	args := fileCommand(true)
	if len(args) == 0 {
		return 0, errUnsupported
	}
	if len(paths) == 0 || len(paths) > 128 {
		return 0, errors.New("copy between 1 and 128 files")
	}
	var data strings.Builder
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return 0, errUnsupported
		}
		data.WriteString(fileuri.FromPath(path))
		data.WriteString("\r\n")
		if data.Len() > 512<<10 {
			return 0, errUnsupported
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.WaitDelay = 100 * time.Millisecond
	cmd.Stdin = strings.NewReader(data.String())
	return 0, cmd.Run()
}
