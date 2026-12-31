package harness

import (
	"archive/tar"
	"archive/zip"
	"bufio"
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
	"time"

	"crude/agent/provider"
	"crude/agent/turnloop"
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
	// Unset names variables that the program does not inherit.
	Unset []string
	// Proxy is the proxy choice of the workspace that starts the program.
	Proxy network.Proxy
	// OwnReads is a program that Crude offers no file reads.
	OwnReads bool
	// NoPictures is a program that drops the pictures of a prompt.
	NoPictures bool
	// ToolFile is where the program reads its tool servers, in the private
	// folder ToolDir, or nil when it takes them from the client.
	ToolFile *provider.AgentToolFile
	ToolDir  string
}

const (
	toolFileName  = "tools.json"
	toolDirPrefix = "tools-"
)

// removeOldToolDirs removes the private folders of programs that a stopped core
// left behind. It runs before this core starts a program.
func removeOldToolDirs(dir string) {
	old, _ := filepath.Glob(filepath.Join(dir, toolDirPrefix+"*"))
	for _, path := range old {
		_ = os.RemoveAll(path)
	}
}

// writeToolFile names the tool server of the program's session.
func (c Command) writeToolFile(address string) error {
	data, err := c.ToolFile.Render(turnloop.ExternalToolServer, address)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(c.ToolDir, toolFileName), data, 0o600)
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

	locks sync.Map // install lock per agent directory
	// updates are the installs of a newer version that run beside an agent.
	updates sync.WaitGroup
}

// selfAgent describes Crude as an ACP agent.
func selfAgent() Agent {
	return Agent{ID: SelfID, Name: "Crude", Description: "Another Crude process, driven over ACP."}
}

// lock keeps two installs of one agent folder apart.
func (in *Installer) lock(dir string) func() {
	lock, _ := in.locks.LoadOrStore(dir, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	return mutex.Unlock
}

// Installation reports local evidence only. It never refreshes the registry,
// starts a process, schedules an update or grants permission to run a binary.
func (in *Installer) Installation(address provider.AgentAddress) string {
	if address.Command != "" {
		if _, err := in.lookPath(address.Command); err == nil {
			return "yes"
		} else if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
			return "no"
		}
		return "unknown"
	}
	agent, ok := in.Catalog.Registry().Lookup(address.Registry)
	if !ok {
		return "unknown"
	}
	if target, ok := agent.Distribution.Binary[PlatformKey()]; ok {
		if _, err := in.lookPath(path.Base(filepath.ToSlash(target.Cmd))); err == nil {
			return "yes"
		}
		if _, ok := in.installed(agent, target); ok {
			return "yes"
		}
		if _, ok := in.earlier(agent, target); ok {
			return "yes"
		}
	}
	for _, launcher := range launchers() {
		if _, ok := agent.Distribution.Packages[launcher.ID]; ok && len(in.packages(agent, launcher)) > 0 {
			return "yes"
		}
	}
	return "no"
}

// Resolve finds the program for an agent address. It downloads and installs
// the agent when this computer does not have it, and tells report about it. An
// install belongs to ctx.
func (in *Installer) Resolve(ctx context.Context, address provider.AgentAddress, report func(string)) (Command, error) {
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
	binary := func(program string) Command {
		return Command{Agent: agent, Path: program, Args: slices.Clone(target.Args), Env: envList(target.Env)}
	}
	if hasBinary {
		// The version that the person installed in Crude comes before another
		// one that a terminal finds, which can be years older.
		if program, ok := in.installed(agent, target); ok {
			return binary(program), nil
		}
		if program, err := in.lookPath(path.Base(filepath.ToSlash(target.Cmd))); err == nil {
			return binary(program), nil
		}
		if program, ok := in.earlier(agent, target); ok {
			// The version before starts at once. The next start gets the new
			// one.
			in.updates.Go(func() { _, _ = in.install(ctx, agent, target) })
			return binary(program), nil
		}
	}
	var missing []string
	for _, launcher := range launchers() {
		pkg, ok := agent.Distribution.Packages[launcher.ID]
		if !ok {
			continue
		}
		manager, err := in.lookPath(launcher.Program)
		if err != nil {
			missing = append(missing, launcher.Missing)
			continue
		}
		program, err := in.packageProgram(ctx, agent, launcher, pkg, manager, report)
		if err != nil {
			return Command{}, err
		}
		return Command{Agent: agent, Path: program, Args: slices.Clone(pkg.Args), Env: envList(pkg.Env)}, nil
	}
	if hasBinary {
		if report != nil {
			report(installingText(agent))
		}
		program, err := in.install(ctx, agent, target)
		if err != nil {
			return Command{}, err
		}
		return binary(program), nil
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
	return filepath.Join(in.Dir, agent.ID, versionName(agent)), nil
}

// versionName is the version of an agent as a folder name.
func versionName(agent Agent) string {
	version := agent.Version
	if version == "" || strings.ContainsAny(version, `/\`) || version == "." || version == ".." {
		return "current"
	}
	return version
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

// earlier returns the program of the newest other version that Crude
// installed from the agent's archives and that is unchanged since.
func (in *Installer) earlier(agent Agent, target BinaryTarget) (string, bool) {
	if in.Dir == "" {
		return "", false
	}
	root := filepath.Join(in.Dir, agent.ID)
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", false
	}
	newest, at := "", time.Time{}
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		marker := filepath.Join(dir, installedMarker)
		info, err := os.Stat(marker)
		if err != nil || strings.HasPrefix(entry.Name(), ".") || !info.ModTime().After(at) {
			continue
		}
		record, err := os.ReadFile(marker)
		if err != nil {
			continue
		}
		program, err := commandPath(dir, target.Cmd)
		if err != nil {
			continue
		}
		sum, err := fileSHA256(program)
		if err != nil || !strings.HasSuffix(string(record), "\nprogram "+sum+"\n") {
			continue
		}
		newest, at = program, info.ModTime()
	}
	return newest, newest != ""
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
	defer in.lock(dir)()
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
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	archive, err := os.CreateTemp(filepath.Dir(dir), ".download-*")
	if err != nil {
		return "", err
	}
	defer func() {
		_ = archive.Close()
		_ = os.Remove(archive.Name())
	}()
	sum, err := in.download(ctx, target.Archive, archive)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", agent.Name, err)
	}
	if !strings.EqualFold(sum, target.SHA256) {
		return "", fmt.Errorf("the download of %s does not match its checksum", agent.Name)
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), "."+filepath.Base(dir)+".*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	if err := unpack(staging, source.Path, target.Cmd, archive); err != nil {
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

// download writes an archive to file and returns its checksum. The archive
// goes to disk, not to memory: some agents are hundreds of megabytes.
func (in *Installer) download(ctx context.Context, address string, file *os.File) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", err
	}
	response, err := httpsOnly(ctx, in.Client).Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", response.StatusCode)
	}
	digest := sha256.New()
	if _, err := io.Copy(io.MultiWriter(file, digest), response.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// unpack writes an archive into dir. The archive kind comes from the name
// in its address; an address with no archive suffix is the program itself.
func unpack(dir, name, cmd string, archive *os.File) error {
	size, err := archive.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	stream := bufio.NewReaderSize(archive, 1<<20)
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return unpackZip(dir, archive, size)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		reader, err := gzip.NewReader(stream)
		if err != nil {
			return err
		}
		return unpackTar(dir, reader)
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"):
		return unpackTar(dir, bzip2.NewReader(stream))
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		reader, err := xz.NewReader(stream)
		if err != nil {
			return err
		}
		return unpackTar(dir, reader)
	case strings.HasSuffix(lower, ".tar"):
		return unpackTar(dir, stream)
	default:
		program, err := commandPath(dir, cmd)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(program), 0o755); err != nil {
			return err
		}
		return writeMember(program, stream, 0o755)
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

func unpackZip(dir string, archive io.ReaderAt, size int64) error {
	reader, err := zip.NewReader(archive, size)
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
	if _, err := io.Copy(file, source); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// httpsOnly returns client, or a client with Crude's network settings (proxy
// and TLS), that refuses a redirect away from https.
func httpsOnly(ctx context.Context, client *http.Client) *http.Client {
	if client == nil {
		client = network.RouteOf(ctx).Client(0)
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
