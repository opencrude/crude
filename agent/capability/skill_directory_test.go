package capability

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	captypes "crude/types/capability"
)

func TestDirectoryReviewUsesPinnedDefinitionNotFolderOrDisplayName(t *testing.T) {
	const skillID = "vercel-react-best-practices"
	const id = "team:vercel-labs/agent-skills/" + skillID
	const definition = "---\nname: " + skillID + "\ndescription: Review React code.\ncompatibility: Needs a project.\nallowed-tools: read_file\n---\nReview.\n"
	const wrong = "---\nname: other\ndescription: A different skill.\n---\nOther.\n"
	archive := skillArchive(t,
		archiveFixtureEntry{name: "repo/SKILL.md", body: wrong},
		archiveFixtureEntry{name: "repo/skills/" + skillID + "/SKILL.md", body: wrong},
		archiveFixtureEntry{name: "repo/skills/react-best-practices/SKILL.md", body: definition},
	)
	service, _, _ := capabilityFixture(t)
	candidate := Candidate{
		Entry:   captypes.Entry{ID: id, Kind: captypes.KindSkill, Name: "other", Source: "team", Version: strings.Repeat("a", 40)},
		SkillID: skillID, ArchiveURL: "https://codeload.github.com/vercel-labs/agent-skills/tar.gz/" + strings.Repeat("a", 40),
	}
	resolved, err := reviewDirectoryArchive(t.Context(), bytes.NewReader(archive), candidate)
	if err != nil {
		t.Fatal(err)
	}
	service.candidates = map[string]Candidate{id: resolved}
	preview, err := service.PreviewAcquisition(t.Context(), id, captypes.ScopeWorkspace, "install")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive)
	if preview.Token == "" || preview.Candidate.Version != candidate.Entry.Version || preview.Candidate.Digest != hex.EncodeToString(sum[:]) ||
		preview.Candidate.Path != "skills/react-best-practices" || resolved.Subpath != preview.Candidate.Path ||
		!slices.Contains(preview.RequestedAccess, "read_file") || !slices.Contains(preview.Requirements, "Needs a project.") {
		t.Fatalf("wrong review: %+v", preview)
	}
	if len(service.Snapshot().Entries) != 0 || resolved.directorySkill.Instructions != "" {
		t.Fatal("review installed the skill or retained its instructions")
	}
}

func TestDirectoryReviewMatchesRootAndRejectsAmbiguousDefinitions(t *testing.T) {
	const valid = "---\nname: guide\ndescription: Read files.\n---\nExample.\n"
	root := archiveFixtureEntry{name: "repo/SKILL.md", body: valid}
	alias := archiveFixtureEntry{name: "repo/renamed/SKILL.md", body: valid}
	for _, test := range []struct {
		name    string
		files   []archiveFixtureEntry
		wantErr bool
	}{
		{"root", []archiveFixtureEntry{root, {name: "repo/elsewhere/SKILL.md", body: "invalid"}}, false},
		{"wrong-root", []archiveFixtureEntry{{name: root.name, body: strings.Replace(valid, "guide", "other", 1)}}, true},
		{"root-and-alias", []archiveFixtureEntry{alias, root}, true},
		{"duplicate-exact", []archiveFixtureEntry{{name: "repo/a/guide/SKILL.md", body: valid}, {name: "repo/b/guide/SKILL.md", body: valid}}, true},
		{"link", []archiveFixtureEntry{{name: root.name, kind: tar.TypeSymlink}}, true},
		{"unsafe", []archiveFixtureEntry{{name: "repo/../guide/SKILL.md", body: valid}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := reviewDirectoryArchive(t.Context(), bytes.NewReader(skillArchive(t, test.files...)), Candidate{SkillID: "guide"})
			if (err != nil) != test.wantErr || err == nil && (got.Subpath != "" || got.directorySkill.Name != "guide") {
				t.Fatalf("review: %+v, %v", got, err)
			}
		})
	}
}

func TestLiveSkillDirectoryPreview(t *testing.T) {
	if os.Getenv("CRUDE_LIVE_SKILL_PREVIEW") != "1" {
		t.Skip("set CRUDE_LIVE_SKILL_PREVIEW=1 to review public listings without installing")
	}
	service, _, _ := capabilityFixture(t)
	if err := service.Configure(t.Context(), captypes.WithDefaults(captypes.Settings{})); err != nil {
		t.Fatal(err)
	}
	before := service.Snapshot()
	for _, test := range []struct{ query, listing, path string }{
		{"react", "vercel-labs/agent-skills/vercel-react-best-practices", "skills/react-best-practices"},
		{"ghidra-reverse", "zhaoxuya520/reverse-skill/ghidra-reverse", "skills/ghidra-reverse"},
	} {
		t.Run(test.query, func(t *testing.T) {
			entries, err := service.DiscoverSource(t.Context(), test.query, captypes.KindSkill, 20, captypes.SkillsDirectorySourceID)
			if err != nil {
				t.Fatal(err)
			}
			id := captypes.SkillsDirectorySourceID + ":" + test.listing
			for _, entry := range entries {
				if entry.ID != id {
					continue
				}
				preview, err := service.PreviewAcquisition(t.Context(), id, captypes.ScopeApplication, "install")
				if err != nil {
					t.Fatal(err)
				}
				if preview.Token == "" || preview.Candidate.ID != id || len(preview.Candidate.Version) != 40 || preview.Candidate.Path != test.path {
					t.Fatalf("wrong review: %+v", preview)
				}
				resolved := service.candidates[id]
				if resolved.ArchiveURL != "https://codeload.github.com/"+entry.Publisher+"/tar.gz/"+preview.Candidate.Version ||
					resolved.Subpath != test.path || resolved.directorySkill == nil || resolved.directorySkill.Name != resolved.SkillID {
					t.Fatal("review did not pin the requested definition and archive")
				}
				t.Logf("%s: %s at %s", id, preview.Candidate.Path, preview.Candidate.Version)
				again, err := service.PreviewAcquisition(t.Context(), id, preview.Scope, preview.Operation)
				if err != nil || again.Token != preview.Token {
					t.Fatalf("review changed: %v", err)
				}
				if _, err := os.Stat(service.cache); !os.IsNotExist(err) {
					t.Fatalf("review touched the artifact cache: %v", err)
				}
				after := service.Snapshot()
				if !reflect.DeepEqual(before.Settings, after.Settings) || !slices.Equal(before.Entries, after.Entries) {
					t.Fatal("review changed settings or registrations")
				}
				return
			}
			t.Fatalf("listing %s missing from search", id)
		})
	}
}
