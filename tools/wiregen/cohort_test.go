package main

import (
	"bytes"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func putCohortFile(t *testing.T, root, name, text string) {
	t.Helper()
	filename := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func cohortFixture(t *testing.T, reverse bool) string {
	t.Helper()
	root := t.TempDir()
	files := [][2]string{
		{"go.mod", "module fixture\n\ngo 1.25\nreplace example.com/fork => ./third_party/fork\n"},
		{"go.sum", "dependency checksums\n"},
		{"command/run.go", "package command\nfunc Run() string { return \"original semantics\" }\n"},
		{"command/run_linux.go", "//go:build linux\n\npackage command\n"},
		{"command/run_windows.go", "//go:build windows\n\npackage command\n"},
		{"command/custom.go", "//go:build custom_profile\n\npackage command\n"},
		{"command/run_test.go", "package command\n"},
		{"command/wire_gen.go", "package command\n// generated production codec\n"},
		{"coreprotocol/schema_gen.go", "package coreprotocol\nconst Schema = \"wire\"\n"},
		{"coreprotocol/wire_types_gen_test.go", "package coreprotocol\n"},
		{"third_party/fork/go.mod", "module example.com/fork\n"},
		{"third_party/fork/go.sum", "fork checksums\n"},
		{"third_party/fork/fork.go", "package fork\n"},
		{"third_party/fork/fork_windows.go", "package fork\n"},
		{"third_party/fork/impl.s", "native source\n"},
		{"third_party/fork/fork_test.go", "package fork\n"},
		{"third_party/fastwalk/walk.go", "package fastwalk\n"},
		{"third_party/unused/ignored.go", "not a production dependency"},
		{"third_party/libghostty-vt/GHOSTTY_PIN", "GHOSTTY_COMMIT=pin\n"},
		{"third_party/libghostty-vt/GHOSTTY_PIN.ps1", "$GHOSTTY_COMMIT = 'pin'\n"},
		{"third_party/libghostty-vt/huge.go", "excluded native outputs"},
		{"agent/prompt/instructions.go", "package prompt\nconst Instructions = \"policy\"\n"},
		{"agent/prompt/policy.tmpl", "model instructions\n"},
		{"docs/policy.tmpl", "not runtime instructions\n"},
		{"data/embed_windows.go", "//go:build windows\n\npackage data\nimport _ \"embed\"\n//go:embed\t\"runtime data.json\"\nvar data string\n"},
		{"data/runtime data.json", "{\"runtime\":true}"},
		{"data/other.json", "not embedded"},
		{"internal/buildinfo/cohort_gen.go", "ignored own output"},
	}
	if reverse {
		slices.Reverse(files)
	}
	for _, file := range files {
		putCohortFile(t, root, file[0], file[1])
	}
	for _, dir := range []string{".git", ".claude", ".cache", "build", "dist", "artifacts", "tmp", "testdata", "vendor", "node_modules"} {
		putCohortFile(t, root, dir+"/ignored.go", "not source")
	}
	return root
}

func mustCohort(t *testing.T, root string) string {
	t.Helper()
	digest, err := cohortDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("not a full SHA256: %q (%v)", digest, err)
	}
	return digest
}

func TestCohortCanonicalCorpus(t *testing.T) {
	first, second := cohortFixture(t, false), cohortFixture(t, true)
	original := mustCohort(t, first)
	if original != mustCohort(t, second) {
		t.Fatal("digest depends on checkout location or file creation order")
	}
	names, err := cohortFiles(first)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"agent/prompt/instructions.go", "agent/prompt/policy.tmpl",
		"command/custom.go", "command/run.go", "command/run_linux.go", "command/run_windows.go", "command/wire_gen.go",
		"coreprotocol/schema_gen.go", "data/embed_windows.go", "data/runtime data.json",
		"go.mod", "go.sum",
		"third_party/fastwalk/walk.go",
		"third_party/fork/fork.go", "third_party/fork/fork_windows.go", "third_party/fork/go.mod", "third_party/fork/impl.s",
		"third_party/libghostty-vt/GHOSTTY_PIN", "third_party/libghostty-vt/GHOSTTY_PIN.ps1",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("wrong corpus:\n got %q\nwant %q", names, want)
	}
	for _, goos := range []string{"linux", "windows", "darwin"} {
		t.Setenv("GOOS", goos)
		t.Setenv("GOARCH", "arm64")
		t.Setenv("GOFLAGS", "-tags=custom_profile")
		if mustCohort(t, first) != original || mustCohort(t, second) != original {
			t.Fatalf("host-dependent corpus on %s", goos)
		}
	}
}

func TestCohortCanonicalGitCheckout(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is required to test checkout conversion")
	}
	root := cohortFixture(t, false)
	attributes, err := os.ReadFile(filepath.Join("..", "..", ".gitattributes"))
	if err != nil {
		t.Fatal(err)
	}
	putCohortFile(t, root, ".gitattributes", string(attributes))
	putCohortFile(t, root, "data/embed_generic.go", "package data\nimport _ \"embed\"\n//go:embed grammar.lark future_payload binary.dat\nvar resources embed.FS\n")
	putCohortFile(t, root, "data/grammar.lark", "start: item\nitem: \"value\"\n")
	putCohortFile(t, root, "data/future_payload", "unlisted embedded text\n")
	putCohortFile(t, root, "data/binary.dat", "binary\x00\r\nbytes")

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	runGit(root, "init", "-q")
	runGit(root, "-c", "core.autocrlf=false", "add", "--all")
	runGit(root, "-c", "user.name=Cohort Test", "-c", "user.email=cohort@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	parent := t.TempDir()
	checkout := filepath.Join(parent, "checkout")
	runGit(parent, "-c", "core.autocrlf=true", "clone", "-q", "--no-hardlinks", root, checkout)

	want := mustCohort(t, root)
	got := mustCohort(t, checkout)
	if got != want {
		names, err := cohortFiles(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				t.Fatal(err)
			}
			converted, err := os.ReadFile(filepath.Join(checkout, filepath.FromSlash(name)))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(original, converted) {
				t.Errorf("checkout changed cohort input %s", name)
			}
		}
		t.Fatalf("source cohort changed with core.autocrlf=true: got %s, want %s", got, want)
	}
}

func TestCohortSourceChanges(t *testing.T) {
	for _, name := range []string{
		"command/run.go", "command/run_windows.go", "command/custom.go", "command/wire_gen.go", "coreprotocol/schema_gen.go",
		"go.mod", "go.sum", "third_party/fork/fork.go", "third_party/fork/go.mod", "third_party/fork/impl.s",
		"data/runtime data.json", "agent/prompt/instructions.go", "agent/prompt/policy.tmpl",
		"third_party/libghostty-vt/GHOSTTY_PIN", "third_party/libghostty-vt/GHOSTTY_PIN.ps1",
	} {
		t.Run(name, func(t *testing.T) {
			root := cohortFixture(t, false)
			before := mustCohort(t, root)
			filename := filepath.Join(root, filepath.FromSlash(name))
			data, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			putCohortFile(t, root, name, string(data)+"\n// changed semantic input\n")
			if mustCohort(t, root) == before {
				t.Fatal("production-source change did not change cohort")
			}
		})
	}
}

func TestCohortExcludedChanges(t *testing.T) {
	root := cohortFixture(t, false)
	before := mustCohort(t, root)
	for _, name := range []string{"command/run_test.go", "coreprotocol/wire_types_gen_test.go", "third_party/fork/fork_test.go", "internal/buildinfo/cohort_gen.go", "testdata/new.go", "third_party/unused/ignored.go", "dist/new.go", "third_party/libghostty-vt/huge.go", "data/other.json", "docs/policy.tmpl", ".claude/new.go", "third_party/fork/go.sum"} {
		putCohortFile(t, root, name, "ignored edit")
	}
	if mustCohort(t, root) != before {
		t.Fatal("tests, unrelated data, build output, or own generated output changed cohort")
	}
}

func TestCohortCheckIsNonMutating(t *testing.T) {
	root := cohortFixture(t, false)
	if err := writeCohort(root); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(filepath.Join(root, cohortOutput))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCohort(root); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(root, cohortOutput))
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("repeated generation changed output: %v", err)
	}
	t.Chdir(root)
	if err := runMode(true); err != nil {
		t.Fatal(err)
	}
	putCohortFile(t, root, "command/run.go", "package command\nfunc Run() string { return \"changed semantics\" }\n")
	before := snapshotCohortFixture(t, root)
	if err := runMode(true); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("semantic-only edit must reject freshness, got %v", err)
	}
	if after := snapshotCohortFixture(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("-check rewrote or removed files (including generated codecs)")
	}
	putCohortFile(t, root, cohortOutput, "package buildinfo\nconst ProtocolBuild = \"forged\"\n")
	if err := runMode(true); err == nil {
		t.Fatal("incorrect generated constant accepted")
	}
}

func snapshotCohortFixture(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(name)
		if err == nil {
			info, statErr := entry.Info()
			if statErr != nil {
				return statErr
			}
			result[name] = string(data) + info.ModTime().String()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCohortEmbedsAndFailures(t *testing.T) {
	t.Run("directory and all", func(t *testing.T) {
		root := cohortFixture(t, false)
		putCohortFile(t, root, "data/embed.go", "package data\nimport _ \"embed\"\n//go:embed assets all:private\nvar resources embed.FS\n")
		for _, name := range []string{"assets/visible", "assets/.hidden", "assets/_hidden", "private/.hidden", "private/_hidden"} {
			putCohortFile(t, root, "data/"+name, name)
		}
		names, err := cohortFiles(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"data/assets/visible", "data/private/.hidden", "data/private/_hidden"} {
			if !slices.Contains(names, name) {
				t.Errorf("embedded input absent: %s", name)
			}
		}
		for _, name := range []string{"data/assets/.hidden", "data/assets/_hidden"} {
			if slices.Contains(names, name) {
				t.Errorf("hidden input incorrectly embedded: %s", name)
			}
		}
	})
	t.Run("embedded build output", func(t *testing.T) {
		root := cohortFixture(t, false)
		putCohortFile(t, root, "data/page.go", "package data\nimport _ \"embed\"\n//go:embed all:dist assets\nvar page embed.FS\n")
		putCohortFile(t, root, "data/assets/index.html", "page")
		putCohortFile(t, root, "data/dist/.gitkeep", "")
		before := mustCohort(t, root)
		putCohortFile(t, root, "data/dist/client.wasm.gz", "built on this machine")
		if mustCohort(t, root) != before {
			t.Fatal("generated bundle changed cohort")
		}
		names, err := cohortFiles(root)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(names, "data/assets/index.html") || slices.Contains(names, "data/dist/client.wasm.gz") {
			t.Fatalf("embedded inputs = %v", names)
		}
	})
	t.Run("missing embed", func(t *testing.T) {
		root := cohortFixture(t, false)
		putCohortFile(t, root, "data/missing.go", "package data\nimport _ \"embed\"\n//go:embed missing.json\nvar missing string\n")
		if _, err := cohortDigest(root); err == nil {
			t.Fatal("missing embedded input accepted")
		}
	})
	t.Run("external replacement", func(t *testing.T) {
		root := cohortFixture(t, false)
		putCohortFile(t, root, "go.mod", "module fixture\nreplace example.com/fork => ../outside\n")
		if _, err := cohortDigest(root); err == nil {
			t.Fatal("external unportable replacement accepted")
		}
	})
	t.Run("symlink source", func(t *testing.T) {
		root := cohortFixture(t, false)
		if err := os.Symlink(filepath.Join(root, "command/run.go"), filepath.Join(root, "linked.go")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := cohortDigest(root); err == nil {
			t.Fatal("symlinked input accepted")
		}
	})
}
