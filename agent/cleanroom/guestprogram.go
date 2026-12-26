package cleanroom

import (
	"archive/tar"
	"bufio"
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
	"path/filepath"
	"runtime"
	"strings"

	"crude/internal/buildinfo"
)

// GuestProgramEnv names Crude for Linux for the clean room. A developer who
// runs a source build on Windows or macOS builds Crude for Linux from the same
// source and names it here.
const GuestProgramEnv = "CRUDE_CLEAN_ROOM_GUEST"

// releaseDownloads is the download folder of Crude's releases.
const releaseDownloads = "https://github.com/opencrude/crude/releases/download/"

// maxGuestArchiveBytes bounds a downloaded Crude release.
const maxGuestArchiveBytes = 1 << 30

// GuestPrograms finds the Crude for Linux that runs in the clean room. On
// Linux it is this program. On another system it is the Linux package of
// this release, checked against the release's SHA256SUMS.
type GuestPrograms struct {
	// Dir holds staged programs, one folder per program.
	Dir string
	// Client downloads a release. Nil uses Crude's network settings.
	Client *http.Client
	// Executable returns this program. Nil uses os.Executable.
	Executable func() (string, error)
	// Version is this program's release; empty uses buildinfo.Version.
	Version string
	GOOS    string
	GOARCH  string
}

// Folder returns a host folder that holds the guest program as "crude". The
// host mounts the folder read-only at GuestBin.
func (g *GuestPrograms) Folder(ctx context.Context, progress func(string)) (string, error) {
	goos, goarch := g.GOOS, g.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if named := os.Getenv(GuestProgramEnv); named != "" {
		return g.stage(named)
	}
	if goos == "linux" {
		executable := g.Executable
		if executable == nil {
			executable = os.Executable
		}
		self, err := executable()
		if err != nil {
			return "", fmt.Errorf("find the Crude program: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(self); err == nil {
			self = resolved
		}
		return g.stage(self)
	}
	version := g.Version
	if version == "" {
		version = buildinfo.Version
	}
	if version == "dev" || version == "" {
		return "", fmt.Errorf("a source build on %s needs Crude for Linux from the same source for its clean room. Build it with GOOS=linux and set %s to its path", goos, GuestProgramEnv)
	}
	if goarch != "amd64" {
		return "", fmt.Errorf("there is no Linux release of Crude for %s, so a clean room cannot start here yet. Build Crude for linux/%s and set %s to its path", goarch, goarch, GuestProgramEnv)
	}
	return g.release(ctx, version, progress)
}

// stage copies a program into its own folder, named after the program's
// identity, so the mounted folder holds nothing else.
func (g *GuestPrograms) stage(program string) (string, error) {
	info, err := os.Stat(program)
	if err != nil {
		return "", fmt.Errorf("read the clean room's Crude program: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a program file", program)
	}
	key := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", program, info.Size(), info.ModTime().UnixNano()))
	dir := filepath.Join(g.Dir, hex.EncodeToString(key[:8]))
	target := filepath.Join(dir, "crude")
	if staged, err := os.Stat(target); err == nil && staged.Size() == info.Size() {
		return dir, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	temporary := target + ".tmp"
	_ = os.Remove(temporary)
	if err := os.Link(program, temporary); err != nil {
		if err := copyRegular(program, temporary); err != nil {
			return "", err
		}
	}
	if err := os.Chmod(temporary, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(temporary, target); err != nil {
		return "", err
	}
	return dir, nil
}

func copyRegular(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// release downloads the Linux package of this release and checks it.
func (g *GuestPrograms) release(ctx context.Context, version string, progress func(string)) (string, error) {
	dir := filepath.Join(g.Dir, "release-"+version)
	target := filepath.Join(dir, "crude")
	if _, err := os.Stat(target); err == nil {
		return dir, nil
	}
	if progress != nil {
		progress("Downloading Crude for Linux " + version + " for the clean room…")
	}
	archive := "crude_" + version + "_linux_amd64.tar.gz"
	sums, err := download(ctx, g.Client, releaseDownloads+version+"/SHA256SUMS", 1<<20)
	if err != nil {
		return "", fmt.Errorf("download the checksums of Crude %s: %w", version, err)
	}
	want, err := checksumOf(sums, archive)
	if err != nil {
		return "", err
	}
	data, err := download(ctx, g.Client, releaseDownloads+version+"/"+archive, maxGuestArchiveBytes)
	if err != nil {
		return "", fmt.Errorf("download Crude %s for Linux: %w", version, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != want {
		return "", fmt.Errorf("the download of %s does not match its checksum", archive)
	}
	program, err := programFromArchive(data)
	if err != nil {
		return "", fmt.Errorf("unpack %s: %w", archive, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := writeReplacing(target, program, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// checksumOf finds a file's SHA-256 in a SHA256SUMS file.
func checksumOf(sums []byte, name string) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(sums))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			sum := strings.ToLower(fields[0])
			if len(sum) == 64 {
				return sum, nil
			}
		}
	}
	return "", fmt.Errorf("the release checksums do not list %s", name)
}

// programFromArchive reads crude/crude from a release archive.
func programFromArchive(data []byte) ([]byte, error) {
	compressed, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the archive has no crude/crude program")
		}
		if err != nil {
			return nil, err
		}
		if header.Typeflag == tar.TypeReg && strings.TrimPrefix(header.Name, "./") == "crude/crude" {
			return io.ReadAll(io.LimitReader(reader, maxGuestArchiveBytes))
		}
	}
}
