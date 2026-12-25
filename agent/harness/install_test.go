package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
)

const fakeProgram = "#!/bin/sh\necho agent\n"

func installServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var downloads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent":
			downloads.Add(1)
			_, _ = w.Write([]byte(fakeProgram))
		case "/moved":
			http.Redirect(w, r, "http://"+r.Host+"/agent", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, &downloads
}

func programSum() string {
	sum := sha256.Sum256([]byte(fakeProgram))
	return hex.EncodeToString(sum[:])
}

func TestInstallRunsOnlyAVerifiedDownload(t *testing.T) {
	server, downloads := installServer(t)
	agent := Agent{ID: "fake", Name: "Fake", Version: "1.0.0"}
	newInstaller := func() *Installer { return &Installer{Dir: t.TempDir(), Client: server.Client()} }

	missing := BinaryTarget{Archive: server.URL + "/agent", Cmd: "agent"}
	if _, err := newInstaller().install(context.Background(), agent, missing); err == nil || !strings.Contains(err.Error(), "no checksum") {
		t.Fatalf("a download with no checksum: %v", err)
	}
	if downloads.Load() != 0 {
		t.Fatal("Crude downloaded an archive that it cannot verify")
	}

	wrong := BinaryTarget{Archive: server.URL + "/agent", Cmd: "agent", SHA256: strings.Repeat("0", 64)}
	if _, err := newInstaller().install(context.Background(), agent, wrong); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("a download with a wrong checksum: %v", err)
	}

	moved := BinaryTarget{Archive: server.URL + "/moved", Cmd: "agent", SHA256: programSum()}
	if _, err := newInstaller().install(context.Background(), agent, moved); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Fatalf("a redirect away from https: %v", err)
	}

	good := BinaryTarget{Archive: server.URL + "/agent", Cmd: "agent", SHA256: programSum()}
	installer := newInstaller()
	program, err := installer.install(context.Background(), agent, good)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := installer.installed(agent, good); !ok || got != program {
		t.Fatalf("the verified install is not used: %q %v", got, ok)
	}
	// A changed program is not run: Crude installs the archive again.
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := installer.installed(agent, good); ok {
		t.Fatal("a changed program passed the check")
	}
	other := good
	other.SHA256 = strings.Repeat("1", 64)
	if _, ok := installer.installed(agent, other); ok {
		t.Fatal("an install from another archive passed the check")
	}
	before := downloads.Load()
	if _, err := installer.install(context.Background(), agent, good); err != nil {
		t.Fatal(err)
	}
	if downloads.Load() != before+1 {
		t.Fatal("the changed program was not installed again")
	}
	if data, _ := os.ReadFile(program); string(data) != fakeProgram {
		t.Fatalf("program after the new install: %q", data)
	}
}

// A program that Crude installed comes before one that a terminal finds, which
// can be years older. The terminal's program works until Crude installs one.
func TestInstalledProgramComesBeforeTheTerminals(t *testing.T) {
	server, _ := installServer(t)
	target := BinaryTarget{Archive: server.URL + "/agent", Cmd: "agent", SHA256: programSum()}
	agent := Agent{ID: "fake", Name: "Fake", Version: "1.0.0", Distribution: Distribution{Binary: map[string]BinaryTarget{PlatformKey(): target}}}
	installer := &Installer{
		Dir: t.TempDir(), Client: server.Client(), Catalog: &Catalog{Dir: t.TempDir(), URL: server.URL, Client: server.Client()},
		LookPath: func(string) (string, error) { return "from-the-terminal", nil },
	}
	installer.Catalog.current = &Registry{Agents: []Agent{agent}}
	resolve := func() string {
		t.Helper()
		command, err := installer.Resolve(context.Background(), provider.AgentAddress{Registry: "fake"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return command.Path
	}
	if got := resolve(); got != "from-the-terminal" {
		t.Fatalf("before the install: %q", got)
	}
	program, err := installer.install(context.Background(), agent, target)
	if err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got != program {
		t.Fatalf("after the install: %q, want %q", got, program)
	}
}
