package releaseupdate

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"crude/app/internal/desktop"
	"crude/internal/buildinfo"
)

// The staged test image implements only the production version probe.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(buildinfo.VersionString())
		return
	}
	os.Exit(m.Run())
}

func fixturePayload(t *testing.T, readme string, extra ...string) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	hash := strings.Repeat("a", 64)
	pins := setupPins{GUID: "{9f2b6c53-6a1e-4c31-9f0a-2b7d5c8e4a11}", FontSource: "https://raw.githubusercontent.com/test", ProfileFace: "JetBrainsMono NF, Crude RTL", ProfileSize: 12, FontSHA256: map[string]string{}, GitAsset: "PortableGit-2.56.0.4-64-bit.7z.exe", GitReleaseURL: "https://github.com/git-for-windows/git/releases/download/v2.56.0.windows.4", GitSHA256: hash}
	for _, name := range nerdFiles {
		pins.FontSHA256[name] = hash
	}
	names := []string{"setup.json", "README.md", "LICENSE-APACHE", "LICENSE-MIT", "crude-icon.ico", "fonts/CrudeRTL-Regular.ttf", "fonts/CrudeRTL-Bold.ttf", "fonts/LICENSE-DejaVu", "fonts/LICENSE-Vazir-Code", "licenses/vendor/LICENSE"}
	for _, name := range append(names, extra...) {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "setup.json" {
			err = json.NewEncoder(f).Encode(pins)
		} else {
			_, err = f.Write([]byte(readme))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// The release job supplies the real overlay, including redistribution notices
// and the PowerShell-derived pins. This path does not touch the user's setup.
func TestPackagedSetup(t *testing.T) {
	if setupPayload == "" {
		t.Skip("requires the Windows release overlay")
	}
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "Crude", "bin")
	pins, err := installProgram(bin, source, setupPayload, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if pins.ProfileFace != "JetBrainsMono NF, Crude RTL" || pins.ProfileSize != 12 {
		t.Fatalf("unexpected release font: %q, %d", pins.ProfileFace, pins.ProfileSize)
	}
	for _, name := range []string{"licenses/BUILD.txt", "licenses/CRUDE-NOTICE", "fonts/CrudeRTL-Regular.ttf", "fonts/CrudeRTL-Bold.ttf", "crude-icon.ico"} {
		if info, err := os.Stat(filepath.Join(bin, name)); err != nil || info.Size() == 0 {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
}

func TestNativeInstallVerifiesAndRollsBack(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "Crude under test", "bin")
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	commit := func(dir string) error {
		if dir != bin {
			t.Fatalf("unexpected PATH: %q", dir)
		}
		return nil
	}
	pins, err := installProgram(bin, source, fixturePayload(t, "first"), commit)
	if err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(bin, "crude.exe")
	if err := verifyProgram(installed); err != nil {
		t.Fatal(err)
	}
	if _, err := installProgram(bin, installed, fixturePayload(t, "second"), commit); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("PATH changed")
	if _, err := installProgram(bin, source, fixturePayload(t, "third"), func(string) error { return denied }); !errors.Is(err, denied) {
		t.Fatalf("failed PATH not reported: %v", err)
	}
	if err := verifyProgram(installed); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"README.md", "fonts/CrudeRTL-Regular.ttf", "licenses/vendor/LICENSE"} {
		b, err := os.ReadFile(filepath.Join(bin, name))
		if err != nil || string(b) != "second" {
			t.Fatalf("rollback: %s = %s (%v)", name, b, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(bin, ".crude-install-*")); len(left) != 0 {
		t.Fatalf("left: %v", left)
	}
	profile := filepath.Join(t.TempDir(), "Crude", "crude.json")
	if err := writeProfile(profile, bin, pins); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Profiles []struct {
			Commandline string
			Elevate     *bool
			Font        struct {
				Face string
				Size int
			}
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil || len(doc.Profiles) != 1 {
		t.Fatalf("profile: %s, %v", data, err)
	}
	row := doc.Profiles[0]
	if row.Commandline != `"`+installed+`"` || row.Elevate == nil || *row.Elevate || row.Font.Face != "JetBrainsMono NF, Crude RTL" || row.Font.Size != 12 {
		t.Fatalf("wrong profile %s", data)
	}
	link := filepath.Join(t.TempDir(), "Crude.lnk")
	if err := writeShortcut(link, source, bin, pins.GUID); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(link)
	if err != nil || len(data) < 76 || data[0] != 76 {
		t.Fatalf("invalid shortcut: %v", err)
	}
}

func TestNativeSetupRefusesUnexpectedMaterial(t *testing.T) {
	for _, name := range []string{"../outside", "fonts/../../outside", "fonts/CON", "crude.exe", "SETUP.json", "fonts/CrudeRTL-Bold.ttf"} {
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = unpackSetup(root, "work", fixturePayload(t, "v1", name))
		root.Close()
		if err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestUserRegistrationPreservesPathTypeAndOtherFonts(t *testing.T) {
	path := fmt.Sprintf(`Software\CrudeSetupTest-%x`, sha256.Sum256([]byte(t.TempDir())))
	key, existing, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil || existing {
		t.Fatalf("create test key: %v", err)
	}
	defer func() {
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	}()
	defer key.Close()
	const before = `%USERPROFILE%\local;C:\existing`
	if err := key.SetExpandStringValue("Path", before); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "folder with spaces")
	for range 2 {
		if err := appendPath(key, bin); err != nil {
			t.Fatal(err)
		}
	}
	if got, kind, err := key.GetStringValue("Path"); err != nil || kind != registry.EXPAND_SZ || got != before+";"+bin {
		t.Fatalf("PATH = %q,%d,%v", got, kind, err)
	}
	if err := desktop.RegisterFace(key, "JetBrainsMonoNerdFont-Regular", "other.ttf", false); err != nil {
		t.Fatal(err)
	}
	if err := desktop.RegisterFace(key, "JetBrainsMonoNerdFont-Regular", "new.ttf", false); err == nil {
		t.Fatal("overwrote a user font")
	}
	if got, _, _ := key.GetStringValue("JetBrainsMonoNerdFont-Regular (TrueType)"); got != "other.ttf" {
		t.Fatal(got)
	}
}

func TestNativeSetupNeverPublishesUnverifiedFont(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("wrong")) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "Regular.ttf")
	work := t.TempDir()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("real")))
	err := desktop.InstallFace(work, path, hash, func(temp string) error { return fetchPinned(t.Context(), server.URL, temp, hash, 1024) })
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bad font published: %v", err)
	}
}

func TestFontLoadNameResolvesToVerifiedLongPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("deep", 48), strings.Repeat("nested", 16))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "CrudeRTL-Regular.ttf")
	if err := os.WriteFile(path, []byte("verified"), 0600); err != nil {
		t.Fatal(err)
	}
	name, err := desktop.FontLoadPath(path)
	if errors.Is(err, windows.ERROR_FILENAME_EXCED_RANGE) {
		t.Skip("short file names are unavailable on this volume")
	}
	if err != nil {
		t.Fatal(err)
	}
	native := windows.UTF16PtrToString(name)
	if len(native) >= windows.MAX_PATH {
		t.Fatalf("GDI cannot load %s", native)
	}
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := os.Stat(native)
	if err != nil || !os.SameFile(original, opened) {
		t.Fatalf("short path changed the selected font: %v", err)
	}
}
