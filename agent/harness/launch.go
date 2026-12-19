package harness

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"crude/agent/provider"
	"crude/internal/network"

	"github.com/ulikunitz/xz"
)

// Command is a resolved agent process.
type Command struct {
	// Agent is the registry entry, or an entry made from a command address.
	Agent Agent
	Path  string
	Args  []string
	// Env holds NAME=value pairs added to the process environment.
	Env []string
}

// Installer resolves agent addresses to programs and installs binary
// distributions.
type Installer struct {
	Catalog *Catalog
	// Dir holds installed agents: Dir/<id>/<version>/.
	Dir string
	// Client downloads archives. Nil uses a client with Crude's network settings.
	Client *http.Client
	// LookPath finds a program on PATH. Nil uses exec.LookPath.
	LookPath func(string) (string, error)
	// Executable returns this Crude program, for SelfID. Nil uses os.Executable.
	Executable func() (string, error)
	// Progress, when set, receives one line before a download starts.
	Progress func(string)

	mu sync.Map // install lock per agent directory
}

// maxArchiveBytes bounds one downloaded archive.
const maxArchiveBytes = 1 << 30

// selfAgent describes Crude as an ACP agent.
func selfAgent() Agent {
	return Agent{ID: SelfID, Name: "Crude", Description: "Another Crude process, driven over ACP."}
}

// Resolve finds the program for an agent address. It downloads and installs
// a binary distribution when that is the only way to start the agent.
func (in *Installer) Resolve(ctx context.Context, address provider.AgentAddress) (Command, error) {
	if address.Command != "" {
		name := address.Command
		program, err := in.lookPath(name)
		if err != nil {
			return Command{}, fmt.Errorf("cannot find the agent program %s: %w", name, err)
		}
		return Command{
			Agent: Agent{ID: filepath.Base(name), Name: filepath.Base(name)},
			Path:  program, Args: slices.Clone(address.Args), Env: envList(address.Env),
		}, nil
	}
	if address.Registry == SelfID {
		executable := in.Executable
		if executable == nil {
			executable = os.Executable
		}
		program, err := executable()
		if err != nil {
			return Command{}, fmt.Errorf("cannot find the Crude program: %w", err)
		}
		return Command{Agent: selfAgent(), Path: program, Args: []string{"--acp"}}, nil
	}
	agent, ok := in.Catalog.Registry().Lookup(address.Registry)
	if !ok {
		// The agent can be newer than the copy of the registry. Download the
		// registry when its copy is old, and look again.
		if err := in.Catalog.Refresh(ctx); err == nil {
			agent, ok = in.Catalog.Registry().Lookup(address.Registry)
		}
	}
	if !ok {
		return Command{}, fmt.Errorf("the ACP agent registry has no agent %q", address.Registry)
	}
	in.Catalog.refreshInBackground()
	platform := PlatformKey()
	target, hasBinary := agent.Distribution.Binary[platform]
	if hasBinary {
		if program, err := in.lookPath(path.Base(filepath.ToSlash(target.Cmd))); err == nil {
			return Command{Agent: agent, Path: program, Args: slices.Clone(target.Args), Env: envList(target.Env)}, nil
		}
		if program, ok := in.installed(agent, target); ok {
			return Command{Agent: agent, Path: program, Args: slices.Clone(target.Args), Env: envList(target.Env)}, nil
		}
	}
	var missing []string
	for _, launcher := range launchers() {
		pkg, ok := agent.Distribution.Packages[launcher.ID]
		if !ok {
			continue
		}
		program, err := in.lookPath(launcher.Program)
		if err != nil {
			missing = append(missing, launcher.Missing)
			continue
		}
		args := append(append(slices.Clone(launcher.Args), pkg.Package), pkg.Args...)
		return Command{Agent: agent, Path: program, Args: args, Env: envList(pkg.Env)}, nil
	}
	if hasBinary {
		program, err := in.install(ctx, agent, target)
		if err != nil {
			return Command{}, err
		}
		return Command{Agent: agent, Path: program, Args: slices.Clone(target.Args), Env: envList(target.Env)}, nil
	}
	if len(missing) > 0 {
		return Command{}, fmt.Errorf("cannot start %s. %s", agent.Name, strings.Join(missing, " "))
	}
	return Command{}, fmt.Errorf("%s has no distribution for this computer (%s)", agent.Name, platform)
}

func (in *Installer) lookPath(name string) (string, error) {
	if filepath.IsAbs(name) {
		if info, err := os.Stat(name); err != nil {
			return "", err
		} else if info.IsDir() {
			return "", fmt.Errorf("%s is a folder", name)
		}
		return name, nil
	}
	if in.LookPath != nil {
		return in.LookPath(name)
	}
	return exec.LookPath(name)
}

func envList(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	list := make([]string, 0, len(env))
	for key, value := range env {
		list = append(list, key+"="+value)
	}
	slices.Sort(list)
	return list
}

// PlatformKey names this computer as the registry does, for example
// "linux-x86_64" or "darwin-aarch64".
func PlatformKey() string {
	return platformKey(runtime.GOOS, runtime.GOARCH, isMusl())
}

func platformKey(goos, goarch string, musl bool) string {
	arch := goarch
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	key := goos + "-" + arch
	if goos == "linux" && musl {
		key += "-musl"
	}
	return key
}

var isMusl = sync.OnceValue(func() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	matches, _ := filepath.Glob("/lib/ld-musl-*.so.1")
	return len(matches) > 0
})

func (in *Installer) agentDir(agent Agent) (string, error) {
	if in.Dir == "" {
		return "", errors.New("no folder for installed agents is set")
	}
	version := agent.Version
	if version == "" || strings.ContainsAny(version, `/\`) || version == "." || version == ".." {
		version = "current"
	}
	return filepath.Join(in.Dir, agent.ID, version), nil
}

// installed returns the program of an installed binary distribution.
func (in *Installer) installed(agent Agent, target BinaryTarget) (string, bool) {
	dir, err := in.agentDir(agent)
	if err != nil {
		return "", false
	}
	program, err := commandPath(dir, target.Cmd)
	if err != nil {
		return "", false
	}
	record, err := os.ReadFile(filepath.Join(dir, installedMarker))
	if err != nil {
		return "", false
	}
	if info, err := os.Stat(program); err != nil || info.IsDir() {
		return "", false
	}
	// The install is used only when it came from this exact archive and
	// its program is unchanged since Crude checked it.
	programSum, err := fileSHA256(program)
	if err != nil || !validSHA256(target.SHA256) || string(record) != installedRecord(target.SHA256, programSum) {
		return "", false
	}
	return program, true
}

const installedMarker = ".crude-installed"

// installedRecord is the content of the installed marker: the checksum of
// the archive and of the program that Crude unpacked from it.
func installedRecord(archive, program string) string {
	return "archive " + strings.ToLower(archive) + "\nprogram " + program + "\n"
}

func validSHA256(sum string) bool {
	if len(sum) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(sum)
	return err == nil
}

func fileSHA256(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func commandPath(dir, cmd string) (string, error) {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(cmd), "./"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
		return "", fmt.Errorf("the agent command %q is outside its archive", cmd)
	}
	program := filepath.Join(dir, filepath.FromSlash(clean))
	if runtime.GOOS == "windows" && filepath.Ext(program) == "" {
		if _, err := os.Stat(program + ".exe"); err == nil {
			program += ".exe"
		}
	}
	return program, nil
}

// install downloads, checks and unpacks a binary distribution.
func (in *Installer) install(ctx context.Context, agent Agent, target BinaryTarget) (string, error) {
	dir, err := in.agentDir(agent)
	if err != nil {
		return "", err
	}
	lock, _ := in.mu.LoadOrStore(dir, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	if program, ok := in.installed(agent, target); ok {
		return program, nil
	}
	source, err := url.Parse(target.Archive)
	if err != nil || source.Scheme != "https" || source.Host == "" {
		return "", fmt.Errorf("%s has an archive address that is not https", agent.Name)
	}
	if !validSHA256(target.SHA256) {
		// Crude runs only a download that it can verify.
		return "", fmt.Errorf("%s publishes no checksum for its download, so Crude does not install it. Install %s yourself so that %s is on PATH", agent.Name, agent.Name, path.Base(filepath.ToSlash(target.Cmd)))
	}
	if in.Progress != nil {
		in.Progress(fmt.Sprintf("Crude is downloading %s %s.", agent.Name, agent.Version))
	}
	data, err := in.download(ctx, target.Archive)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", agent.Name, err)
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), target.SHA256) {
		return "", fmt.Errorf("the download of %s does not match its checksum", agent.Name)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), "."+filepath.Base(dir)+".*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	if err := unpack(staging, source.Path, target.Cmd, data); err != nil {
		return "", fmt.Errorf("unpack %s: %w", agent.Name, err)
	}
	program, err := commandPath(staging, target.Cmd)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(program); err != nil || info.IsDir() {
		return "", fmt.Errorf("the %s archive has no program %s", agent.Name, target.Cmd)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(program, 0o755); err != nil {
			return "", err
		}
	}
	programSum, err := fileSHA256(program)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(staging, installedMarker), []byte(installedRecord(target.SHA256, programSum)), 0o644); err != nil {
		return "", err
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(staging, dir); err != nil {
		return "", err
	}
	program, err = commandPath(dir, target.Cmd)
	if err != nil {
		return "", err
	}
	return program, nil
}

func (in *Installer) download(ctx context.Context, address string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := httpsOnly(in.Client).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxArchiveBytes {
		return nil, errors.New("the archive is too large")
	}
	return data, nil
}

// unpack writes an archive into dir. The archive kind comes from the name
// in its address; an address with no archive suffix is the program itself.
func unpack(dir, name, cmd string, data []byte) error {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return unpackZip(dir, data)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		return unpackTar(dir, reader)
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"):
		return unpackTar(dir, bzip2.NewReader(bytes.NewReader(data)))
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		reader, err := xz.NewReader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		return unpackTar(dir, reader)
	case strings.HasSuffix(lower, ".tar"):
		return unpackTar(dir, bytes.NewReader(data))
	default:
		program, err := commandPath(dir, cmd)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(program), 0o755); err != nil {
			return err
		}
		return os.WriteFile(program, data, 0o755)
	}
}

// archivePath maps an archive member name into dir, or fails when the name
// leaves dir.
func archivePath(dir, name string) (string, error) {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(name), "./"))
	if clean == "." {
		return "", nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) || strings.Contains(clean, ":") {
		return "", fmt.Errorf("the archive member %q is outside the archive", name)
	}
	return filepath.Join(dir, filepath.FromSlash(clean)), nil
}

func unpackZip(dir string, data []byte) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, file := range reader.File {
		target, err := archivePath(dir, file.Name)
		if err != nil {
			return err
		}
		if target == "" {
			continue
		}
		mode := file.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		case !mode.IsRegular():
			// Links in an agent archive are skipped: they could point out of it.
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		err = writeMember(target, source, mode.Perm())
		source.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func unpackTar(dir string, stream io.Reader) error {
	reader := tar.NewReader(stream)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := archivePath(dir, header.Name)
		if err != nil {
			return err
		}
		if target == "" {
			continue
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := writeMember(target, reader, os.FileMode(header.Mode).Perm()); err != nil {
				return err
			}
		}
	}
}

func writeMember(target string, source io.Reader, mode os.FileMode) error {
	if mode&0o200 == 0 {
		mode |= 0o200
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o400)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, io.LimitReader(source, maxArchiveBytes)); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// httpsOnly returns client, or a client with Crude's network settings (proxy
// and TLS), that refuses a redirect away from https.
func httpsOnly(client *http.Client) *http.Client {
	if client == nil {
		client = network.NewClient(0)
	}
	copied := *client
	next := client.CheckRedirect
	copied.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if request.URL.Scheme != "https" {
			return fmt.Errorf("the download moved to an address that is not https: %s", request.URL.Redacted())
		}
		if next != nil {
			return next(request, via)
		}
		if len(via) >= 10 {
			return errors.New("the download moved too many times")
		}
		return nil
	}
	return &copied
}
