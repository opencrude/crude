package cleanroom

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"crude/internal/network"
)

// maxBundleBytes bounds the runtime archive.
const maxBundleBytes = 512 << 20

// installedMarker records the installed runtime version under Dir.
const installedMarker = ".crude-runtime"

func installedVersion(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, installedMarker))
	if err != nil {
		return ""
	}
	version, _, _ := strings.Cut(strings.TrimSpace(string(data)), " ")
	return version
}

// install downloads the pinned microsandbox release for this computer,
// checks its SHA-256 and installs msb and its kernel library under Dir.
func (m *Microsandbox) install(ctx context.Context) error {
	bundle, ok := m.Pins.Bundle()
	if !ok {
		return fmt.Errorf("microsandbox has no release for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	data, err := download(ctx, m.Client, m.Pins.Microsandbox.Release+bundle.File, maxBundleBytes)
	if err != nil {
		return fmt.Errorf("download %s: %w", bundle.File, err)
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), bundle.SHA256) {
		return fmt.Errorf("the download of %s does not match its checksum", bundle.File)
	}
	files, err := bundleFiles(data)
	if err != nil {
		return fmt.Errorf("unpack %s: %w", bundle.File, err)
	}
	return installBundle(m.Dir, files, m.Pins.Microsandbox.Version+" "+bundle.SHA256)
}

// bundleFiles reads msb and its kernel library from a release archive.
func bundleFiles(data []byte) (map[string][]byte, error) {
	compressed, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	reader := tar.NewReader(compressed)
	files := map[string][]byte{}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Base(path.Clean(strings.TrimPrefix(header.Name, "./")))
		if name != "msb" && name != "msb.exe" && !strings.HasPrefix(name, "libkrunfw") {
			continue
		}
		content, err := io.ReadAll(io.LimitReader(reader, maxBundleBytes))
		if err != nil {
			return nil, err
		}
		files[name] = content
	}
	if files["msb"] == nil && files["msb.exe"] == nil {
		return nil, errors.New("the archive has no msb program")
	}
	kernel := 0
	for name := range files {
		if strings.HasPrefix(name, "libkrunfw") {
			kernel++
		}
	}
	if kernel != 1 {
		return nil, errors.New("the archive must hold exactly one libkrunfw library")
	}
	return files, nil
}

// installBundle writes the runtime as microsandbox's own installer does:
// the program in bin, the kernel library in lib with its version links.
func installBundle(dir string, files map[string][]byte, marker string) error {
	bin, lib := filepath.Join(dir, "bin"), filepath.Join(dir, "lib")
	for _, folder := range []string{dir, bin, lib} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return err
		}
	}
	for name, content := range files {
		target := filepath.Join(bin, name)
		mode := os.FileMode(0o755)
		if strings.HasPrefix(name, "libkrunfw") {
			target, mode = filepath.Join(lib, name), 0o644
		}
		if err := writeReplacing(target, content, mode); err != nil {
			return err
		}
		if version, ok := strings.CutPrefix(name, "libkrunfw.so."); ok {
			// libkrunfw.so.5.6.1 -> libkrunfw.so.5 -> libkrunfw.so
			abi, _, _ := strings.Cut(version, ".")
			if err := relink(filepath.Join(lib, "libkrunfw.so."+abi), name); err != nil {
				return err
			}
			if err := relink(filepath.Join(lib, "libkrunfw.so"), "libkrunfw.so."+abi); err != nil {
				return err
			}
		}
		if strings.HasPrefix(name, "libkrunfw.") && strings.HasSuffix(name, ".dylib") && name != "libkrunfw.dylib" {
			if err := relink(filepath.Join(lib, "libkrunfw.dylib"), name); err != nil {
				return err
			}
		}
	}
	if files["msb"] != nil {
		if err := relink(filepath.Join(bin, "microsandbox"), "msb"); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, installedMarker), []byte(marker+"\n"), 0o600)
}

// writeReplacing writes a file under a new name and renames it into place,
// so a running program keeps its old file.
func writeReplacing(target string, content []byte, mode os.FileMode) error {
	temporary := target + ".new"
	if err := os.WriteFile(temporary, content, mode); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(temporary, mode); err != nil {
			return err
		}
	}
	return os.Rename(temporary, target)
}

func relink(link, target string) error {
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Symlink(target, link)
}

// download reads an HTTPS address through Crude's network settings.
func download(ctx context.Context, client *http.Client, address string, limit int64) ([]byte, error) {
	if !strings.HasPrefix(address, "https://") {
		return nil, fmt.Errorf("refusing a download that does not use HTTPS: %s", address)
	}
	if client == nil {
		client = network.NewClient(0)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.Request != nil && response.Request.URL.Scheme != "https" {
		return nil, errors.New("the download was redirected away from HTTPS")
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("the download is too large")
	}
	return data, nil
}
