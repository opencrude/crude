package sessionimport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The fixtures under testdata are session files that the agents themselves
// wrote. Each agent ran two prompts against a local test model: the model
// ran a command that prints 65,530 "x" and then "THEEND" (65,536 bytes),
// answered, and then got a second prompt with a 4x4 red PNG where the agent
// takes images from its command line. testdata/README.md says how they were
// made and what was removed from them.

// redPNG is the image that the second prompt attached.
var redPNG = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

const fullOutputSize = 65536

type fixture struct {
	source    string
	sessionID string
	// roles is the order of the messages that are not Meta.
	roles []Role
	// output is the size of the complete tool output that the source keeps.
	output int
	// image reports whether the source keeps the attached image's bytes.
	image bool
	model string
	// provider is the provider that the source records, or empty.
	provider string
	// incomplete is a part of the text that Session.Incomplete must hold,
	// or empty when the session must be complete.
	incomplete string
}

var fixtures = []fixture{
	{source: "claude-code", sessionID: "008b1ba5-d343-4ace-81ab-4127bdb0c03f",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant, RoleUser, RoleAssistant}, output: fullOutputSize, image: true, model: "claude-stub"},
	{source: "codex", sessionID: "01a2a9ab-df4f-77f0-9be6-038fba984216",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant, RoleUser, RoleAssistant}, output: fullOutputSize, image: true, model: "stub-model", provider: "stub"},
	{source: "gemini-cli", sessionID: "9c5e63ae-aaca-4d06-908b-b509aa4178b0",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant, RoleUser, RoleAssistant}, output: fullOutputSize, model: "stub-model"},
	{source: "opencode", sessionID: "ses_d564c0bcaffeH8MWfcRHXDrQfF",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant, RoleUser, RoleAssistant}, output: fullOutputSize, image: true, model: "stub-model", provider: "stub"},
	{source: "pi", sessionID: "01a2a9b7-247e-73e0-9cc1-aefd167ce5d9",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant, RoleUser, RoleAssistant}, output: fullOutputSize, image: true, model: "stub-model", provider: "stub"},
	{source: "kimi", sessionID: "session_2511aced-342a-4a41-a26b-da83e5e3c205",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant, RoleUser, RoleAssistant}, output: fullOutputSize, model: "stub-model", provider: "openai"},
	// Droid keeps 32 KiB of a long output in its session file and does not
	// say so; the import keeps that and says that it may be part.
	{source: "droid", sessionID: "b762f5f4-0e20-4eb8-8594-de9d86eb1f3e",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant, RoleUser, RoleAssistant}, output: 32 << 10, model: "custom:Stub-0", incomplete: "Droid may have kept only part"},
	// Cursor needs a Cursor account, so its fixture follows the format of
	// Cursor's database instead of being written by Cursor.
	{source: "cursor", sessionID: "5d0a7c1e-2b4f-4a8e-9f3e-0c6b1d2e3f40",
		roles: []Role{RoleUser, RoleAssistant, RoleTool, RoleAssistant}, output: fullOutputSize, model: "stub-model", incomplete: "does not record the project folder"},
}

// fixtureCatalog copies a fixture to a new folder and returns a catalog whose
// home is that copy, and the copy's root.
func fixtureCatalog(t *testing.T, source string) (*Catalog, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", source))); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(root, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pi saves complete outputs in the system's temporary folder; the
	// snapshot of a database is made there too.
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	return &Catalog{Env: Environment{Home: filepath.Join(root, "home"), GOOS: "linux", Getenv: func(string) string { return "" }}, Sources: Sources()}, root
}

// checksums returns the SHA-256 of every file under root, except the
// temporary folder that the test gives Crude.
func checksums(t *testing.T, root string) map[string]string {
	t.Helper()
	sums := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if rel == "tmp" && path != root {
				return fs.SkipDir
			}
			sums[rel+"/"] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		sums[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sums
}

func sameSums(t *testing.T, before, after map[string]string) {
	t.Helper()
	for path, sum := range before {
		if after[path] != sum {
			t.Errorf("the source changed: %s", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("a file appeared in the source: %s", path)
		}
	}
}

func TestFixturesReadWholeAndLeaveTheSourceUnchanged(t *testing.T) {
	for _, want := range fixtures {
		t.Run(want.source, func(t *testing.T) {
			catalog, root := fixtureCatalog(t, want.source)
			// The Pi fixture's temporary folder is part of its source.
			sourceRoot := root
			before := checksums(t, sourceRoot)
			ctx := context.Background()
			page, err := catalog.Page(ctx, Query{Sources: []string{want.source}, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Problems) > 0 {
				t.Fatalf("problems: %+v", page.Problems)
			}
			var entry *Entry
			for i := range page.Entries {
				if page.Entries[i].ID == want.sessionID || strings.HasSuffix(page.Entries[i].Locator, want.sessionID) {
					entry = &page.Entries[i]
				}
			}
			if entry == nil {
				t.Fatalf("session %s is not listed: %+v", want.sessionID, page.Entries)
			}
			if entry.Title == "" {
				t.Errorf("the listing has no title: %+v", entry)
			}
			session, err := catalog.Read(ctx, *entry)
			if err != nil {
				t.Fatal(err)
			}
			checkFixture(t, want, session)
			sameSums(t, before, checksums(t, sourceRoot))
		})
	}
}

func checkFixture(t *testing.T, want fixture, s *Session) {
	t.Helper()
	if s.ID != want.sessionID || s.Source != want.source {
		t.Errorf("session %s from %s, want %s from %s", s.ID, s.Source, want.sessionID, want.source)
	}
	if want.source != "cursor" && !strings.HasSuffix(s.Workspace, "/proj") {
		t.Errorf("workspace %q", s.Workspace)
	}
	if s.Created.IsZero() || s.Updated.Before(s.Created) {
		t.Errorf("times %v .. %v", s.Created, s.Updated)
	}
	var roles []Role
	var last time.Time
	calls := map[string]bool{}
	var output, image int
	for _, m := range s.Messages {
		if len(m.Raw) == 0 && m.Role != RoleTool {
			t.Errorf("message %s keeps no source record", m.ID)
		}
		if m.Meta {
			continue
		}
		roles = append(roles, m.Role)
		if m.Time.IsZero() {
			t.Errorf("message %s has no time, but the source records one", m.ID)
		}
		if m.Time.Before(last) {
			t.Errorf("message %s at %v is before the message before it (%v)", m.ID, m.Time, last)
		}
		last = m.Time
		if m.Role == RoleAssistant {
			if m.Model != want.model {
				t.Errorf("assistant %s model %q, want %q", m.ID, m.Model, want.model)
			}
			if want.provider != "" && m.Provider != want.provider {
				t.Errorf("assistant %s provider %q, want %q", m.ID, m.Provider, want.provider)
			}
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case PartToolCall:
				if p.ToolID == "" || len(p.Input) == 0 {
					t.Errorf("tool call without id or input: %+v", p)
				}
				calls[p.ToolID] = true
			case PartToolResult:
				if !calls[p.ToolID] {
					t.Errorf("tool result %s has no call before it", p.ToolID)
				}
				if len(p.Text) > output {
					output = len(p.Text)
					if want.output == fullOutputSize && !strings.HasSuffix(p.Text, "THEEND") {
						t.Errorf("the complete output does not end with THEEND")
					}
				}
			case PartImage:
				if !bytes.HasPrefix(p.Data, redPNG) || p.MimeType != "image/png" {
					t.Errorf("image %q with %d bytes is not the attached PNG", p.MimeType, len(p.Data))
				}
				image++
			}
		}
	}
	if !slices.Equal(roles, want.roles) {
		t.Errorf("roles %v, want %v", roles, want.roles)
	}
	if output != want.output {
		t.Errorf("largest tool output %d bytes, want %d", output, want.output)
	}
	if want.image != (image > 0) {
		t.Errorf("images %d, want image %v", image, want.image)
	}
	usage := 0
	for _, m := range s.Messages {
		if m.Usage != nil && m.Usage.Output != nil && *m.Usage.Output > 0 {
			usage++
		}
	}
	if usage == 0 {
		t.Errorf("no message keeps the usage that the source records")
	}
	joined := strings.Join(s.Incomplete, "\n")
	if want.incomplete == "" && joined != "" {
		t.Errorf("unexpected incomplete report: %s", joined)
	}
	if want.incomplete != "" && !strings.Contains(joined, want.incomplete) {
		t.Errorf("incomplete report %q does not say %q", joined, want.incomplete)
	}
}
