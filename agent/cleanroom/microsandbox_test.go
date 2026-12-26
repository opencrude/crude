package cleanroom

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
)

func TestCreateArgsMountsEverythingReadOnly(t *testing.T) {
	spec := MachineSpec{
		Name: "crude-1", Image: "img", CPUs: 2, Memory: "2G", RootDisk: "8G",
		Mounts:  []Mount{{Host: "/h/bin", Guest: GuestBin}, {Host: "/h/project", Guest: GuestSource}},
		Vsock:   []VsockRoute{{Host: "/h/relay.sock", Port: GuestVsockPort}},
		Network: provider.CleanRoomNetworkOff,
		Labels:  map[string]string{"b": "2", "a": "1"},
	}
	args := createArgs(spec, LoadPins())
	line := strings.Join(args, " ")
	for _, want := range []string{
		"create img --name crude-1 --quiet",
		"--cpus 2", "--memory 2G", "--root-disk 8G",
		"--volume /h/bin:/crude/bin:ro", "--volume /h/project:/crude/source:ro",
		"--vsock /h/relay.sock:47011",
		"--no-net",
		"--label a=1 --label b=2",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("%q lacks %q", line, want)
		}
	}
	for i, arg := range args {
		if arg == "--volume" && !strings.HasSuffix(args[i+1], ":ro") {
			t.Errorf("a writable mount: %s", args[i+1])
		}
	}
}

func TestNetworkArgs(t *testing.T) {
	registries := []string{"registry.npmjs.org", "pypi.org"}
	for _, tc := range []struct {
		policy string
		allow  []string
		want   string
	}{
		{provider.CleanRoomNetworkOff, nil, "--no-net"},
		{"", nil, "--no-net"},
		{provider.CleanRoomNetworkOff, []string{"example.com"}, "--no-net --net-rule allow@dns --tls-intercept --net-rule allow@example.com"},
		{provider.CleanRoomNetworkRegistries, nil, "--no-net --net-rule allow@dns --tls-intercept --net-rule allow@registry.npmjs.org --net-rule allow@pypi.org"},
		{provider.CleanRoomNetworkRegistries, []string{"pypi.org", "*.corp.example"}, "--no-net --net-rule allow@dns --tls-intercept --net-rule allow@registry.npmjs.org --net-rule allow@pypi.org --net-rule allow@*.corp.example"},
		{provider.CleanRoomNetworkOpen, nil, "--net public"},
		{provider.CleanRoomNetworkOpen, []string{"git.corp.example"}, "--net public --net-rule allow@git.corp.example"},
	} {
		if got := strings.Join(networkArgs(tc.policy, tc.allow, registries), " "); got != tc.want {
			t.Errorf("networkArgs(%q, %v) = %q, want %q", tc.policy, tc.allow, got, tc.want)
		}
	}
}

func TestParseMachineState(t *testing.T) {
	list := []byte(`[{"name":"crude-a","status":"Running"},{"name":"crude-b","status":"Stopped"},{"name":"crude-c","status":"Draining"},{"name":"crude-d","status":"Crashed"}]`)
	for name, want := range map[string]MachineState{"crude-a": MachineRunning, "crude-b": MachineStopped, "crude-c": MachineRunning, "crude-d": MachineStopped, "crude-z": MachineMissing} {
		got, err := parseMachineState(list, name)
		if err != nil || got != want {
			t.Errorf("%s: %s %v, want %s", name, got, err, want)
		}
	}
	if _, err := parseMachineState([]byte("not json"), "x"); err == nil {
		t.Fatal("a broken list was read")
	}
}

func TestPinsAreComplete(t *testing.T) {
	pins := LoadPins()
	if pins.Microsandbox.Version == "" || !strings.HasPrefix(pins.Microsandbox.Release, "https://github.com/superradcompany/microsandbox/releases/download/v"+pins.Microsandbox.Version+"/") {
		t.Fatalf("release = %q", pins.Microsandbox.Release)
	}
	for _, platform := range []string{"linux-amd64", "linux-arm64", "darwin-arm64", "windows-amd64", "windows-arm64"} {
		bundle, ok := pins.Microsandbox.Bundles[platform]
		if !ok || bundle.File == "" || len(bundle.SHA256) != 64 {
			t.Errorf("%s: %+v", platform, bundle)
		}
	}
	if pins.Image == "" || pins.CPUs <= 0 || pins.Memory == "" || pins.RootDisk == "" || len(pins.Registries) == 0 {
		t.Fatalf("pins = %+v", pins)
	}
	for _, entry := range pins.SecondLook {
		if entry.Path == "" || entry.Reason == "" || !slices.Contains([]string{"name", "name-and-variants", "folder"}, entry.Match) || (entry.Match == "folder") != strings.HasSuffix(entry.Path, "/") {
			t.Errorf("second look entry %+v", entry)
		}
	}
	for _, host := range pins.Registries {
		if strings.Contains(host, "/") || strings.Contains(host, ":") {
			t.Errorf("%q is not a host name", host)
		}
	}
}

func TestAtLeastVersion(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"0.8.7", "0.8.7", true}, {"v0.8.10", "0.8.7", true}, {"0.8.6", "0.8.7", false},
		{"1.0.0-rc1", "0.9", true}, {"microsandbox 0.8.7", "0.8.7", false}, {"", "0.8.7", false},
	} {
		if got := atLeastVersion(tc.a, tc.b); got != tc.want {
			t.Errorf("atLeastVersion(%q, %q) = %t", tc.a, tc.b, got)
		}
	}
}

// pinGrace is how long a newer microsandbox release may wait for review
// before this test fails.
const pinGrace = 30 * 24 * time.Hour

// TestMicrosandboxPinIsCurrent compares the pin with microsandbox's newest
// release and checks every pinned checksum against the release's own
// digests. When it fails, read the release notes, update runtime.json and
// run the clean room's real machine test. It skips with -short or when
// GitHub cannot be reached, because it tests the pin, not the network.
func TestMicrosandboxPinIsCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: the pin check reads GitHub")
	}
	pins := LoadPins()
	var latest struct {
		Tag       string    `json:"tag_name"`
		Published time.Time `json:"published_at"`
	}
	readRelease(t, "https://api.github.com/repos/superradcompany/microsandbox/releases/latest", &latest)
	if latest.Tag != "v"+pins.Microsandbox.Version && atLeastVersion(latest.Tag, pins.Microsandbox.Version) && time.Since(latest.Published) > pinGrace {
		t.Errorf("microsandbox %s came out on %s; the clean room pins %s. Update agent/cleanroom/runtime.json", latest.Tag, latest.Published.Format(time.DateOnly), pins.Microsandbox.Version)
	}
	var pinned struct {
		Assets []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	readRelease(t, "https://api.github.com/repos/superradcompany/microsandbox/releases/tags/v"+pins.Microsandbox.Version, &pinned)
	for platform, bundle := range pins.Microsandbox.Bundles {
		index := slices.IndexFunc(pinned.Assets, func(asset struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		}) bool {
			return asset.Name == bundle.File
		})
		if index < 0 {
			t.Errorf("%s: the release has no %s", platform, bundle.File)
			continue
		}
		if digest := pinned.Assets[index].Digest; digest != "" && digest != "sha256:"+bundle.SHA256 {
			t.Errorf("%s: the release's digest is %s, the pin %s", platform, digest, bundle.SHA256)
		}
	}
}

func readRelease(t *testing.T, url string, into any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	request.Header.Set("Accept", "application/vnd.github+json")
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Skipf("GitHub is not reachable: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusTooManyRequests {
		t.Skipf("GitHub limits requests now: %s", response.Status)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("%s: %s", url, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		t.Skipf("could not read %s: %v", url, err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
}
