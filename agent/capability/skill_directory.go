package capability

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/agent/skills"
	captypes "crude/types/capability"
)

type skillDirectoryResult struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	SkillID     string `json:"skillId"`
	Name        string `json:"name"`
	Installs    int64  `json:"installs"`
	Description string `json:"description"`
}

func discoverSkillDirectory(ctx context.Context, source captypes.SourceConfig, query string, limit int) ([]Candidate, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	endpoint, err := url.Parse(source.Location)
	if err != nil {
		return nil, err
	}
	values := endpoint.Query()
	values.Set("q", query)
	values.Set("limit", strconv.Itoa(min(100, max(20, limit))))
	endpoint.RawQuery = values.Encode()
	data, err := boundedFetch(ctx, endpoint.String(), 4<<20)
	if err != nil {
		return nil, err
	}
	var response struct {
		Skills []skillDirectoryResult `json:"skills"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	candidates := make([]Candidate, 0, min(limit, len(response.Skills)))
	for _, result := range response.Skills {
		owner, repository, ok := githubSlug(result.Source)
		if !ok || result.SkillID == "" || result.ID == "" {
			continue
		}
		name := result.Name
		if name == "" {
			name = result.SkillID
		}
		repositoryURL := "https://github.com/" + owner + "/" + repository
		entry := captypes.Entry{
			ID: source.ID + ":" + result.ID, Kind: captypes.KindSkill, Name: name,
			Source: source.ID, Publisher: result.Source, Origin: source.Scope,
			State: "not acquired", Managed: true, Repository: repositoryURL,
			Website: "https://skills.sh/" + result.ID, Popularity: max(0, result.Installs),
			Description: result.Description,
		}
		candidates = append(candidates, Candidate{
			Entry: entry, Repository: repositoryURL, SkillID: result.SkillID,
			Requirements: []string{"Crude installs the exact version that you see here."},
		})
		if len(candidates) >= limit {
			break
		}
	}
	return candidates, nil
}

func githubSlug(value string) (string, string, bool) {
	parts := strings.Split(strings.Trim(value, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" ||
		strings.ContainsAny(parts[0]+parts[1], "?#\\") {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func resolveSkillDirectoryCandidate(ctx context.Context, candidate Candidate, settings captypes.AcquisitionSettings) (Candidate, error) {
	if candidate.Repository == "" || candidate.SkillID == "" || candidate.ArchiveURL != "" {
		return candidate, nil
	}
	slug := publicRepository(candidate.Repository)
	if slug == "" {
		return candidate, errors.New("skill directory result is not a supported GitHub repository")
	}
	if settings.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(settings.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	api := "https://api.github.com/repos/" + slug
	commitData, err := boundedFetch(ctx, api+"/commits/HEAD", 2<<20)
	if err != nil {
		return candidate, err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(commitData, &commit); err != nil {
		return candidate, err
	}
	if _, err := hex.DecodeString(commit.SHA); err != nil || len(commit.SHA) != 40 {
		return candidate, errors.New("skill repository did not return an exact commit identity")
	}
	treeData, err := boundedFetch(ctx, api+"/git/trees/"+commit.SHA+"?recursive=1", 8<<20)
	if err != nil {
		return candidate, err
	}
	var tree struct {
		Truncated bool `json:"truncated"`
		Entries   []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			Mode string `json:"mode"`
			Size int64  `json:"size"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(treeData, &tree); err != nil {
		return candidate, err
	}
	candidate.Entry.Version = commit.SHA
	candidate.ArchiveURL = "https://codeload.github.com/" + slug + "/tar.gz/" + commit.SHA

	// A folder is a hint, never a proof of identity. For the common case
	// (an exact folder or a single definition) read only one pinned file.
	var hint directoryMatch
	if !tree.Truncated {
		for _, entry := range tree.Entries {
			if entry.Type == "blob" && entry.Mode != "120000" && entry.Size <= skills.MaxDefinitionBytes && path.Base(entry.Path) == "SKILL.md" {
				hint.consider(entry.Path, candidate.SkillID, skills.Skill{})
			}
		}
		if hint.file == "" {
			return candidate, missingDirectorySkill(candidate.SkillID)
		}
		if !hint.ambiguous {
			if !filepath.IsLocal(hint.file) || path.Clean(hint.file) != hint.file || strings.Contains(hint.file, "\\") {
				return candidate, skills.ErrUnsafePath
			}
			raw := url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + slug + "/" + commit.SHA + "/" + hint.file}
			data, err := fetchCatalogFile(ctx, raw.String(), "text/plain", skills.MaxDefinitionBytes)
			if err != nil {
				return candidate, err
			}
			if skill, err := skills.ParseDefinition(data, candidate.SkillID); err == nil {
				return candidate.withDirectorySkill(hint.file, skill), nil
			} else if hint.count == 1 {
				return candidate, err
			}
		}
	}

	// For renamed folders, read one pinned archive instead of making a
	// request per definition. Nothing is extracted or saved during review.
	err = readDocument(ctx, candidate.ArchiveURL, "application/octet-stream", 0, settings.MaxDownloadBytes, false, func(body io.Reader) error {
		var err error
		candidate, err = reviewDirectoryArchive(ctx, body, candidate)
		return err
	})
	return candidate, err
}

func (candidate Candidate) withDirectorySkill(file string, skill skills.Skill) Candidate {
	directory, _ := path.Split(file)
	candidate.Subpath = strings.TrimSuffix(directory, "/")
	candidate.Entry.Path = candidate.Subpath
	candidate.Entry.Description = skill.Description
	skill.Instructions = ""
	candidate.directorySkill = &skill
	return candidate
}

type directoryMatch struct {
	file      string
	skill     skills.Skill
	count     int
	rank      int
	ambiguous bool
}

// Prefer the shallowest exact folder, but do not guess between equally
// ranked definitions. A root SKILL.md must match just like any other.
func (m *directoryMatch) consider(file, skillID string, skill skills.Skill) {
	m.count++
	rank := math.MaxInt
	if strings.EqualFold(path.Base(path.Dir(file)), skillID) {
		rank = strings.Count(file, "/")
	}
	if m.file == "" || rank < m.rank {
		m.file, m.skill, m.rank, m.ambiguous = file, skill, rank, false
	} else if rank == m.rank {
		m.ambiguous = true
	}
}

func missingDirectorySkill(id string) error {
	return fmt.Errorf("the repository does not contain a valid skill named %q. Search again", id)
}

func reviewDirectoryArchive(ctx context.Context, body io.Reader, candidate Candidate) (Candidate, error) {
	var match directoryMatch
	digest := sha256.New()
	err := walkSkillArchive(ctx, io.TeeReader(body, digest), func(file string, header *tar.Header, data io.Reader) error {
		if header.Typeflag != tar.TypeReg || path.Base(file) != "SKILL.md" || header.Size > skills.MaxDefinitionBytes {
			return nil
		}
		definition, err := io.ReadAll(data)
		if err != nil {
			return err
		}
		if skill, err := skills.ParseDefinition(definition, candidate.SkillID); err == nil {
			match.consider(file, candidate.SkillID, skill)
		}
		return nil
	})
	if err != nil {
		return candidate, err
	}
	if match.file == "" {
		return candidate, missingDirectorySkill(candidate.SkillID)
	}
	if match.ambiguous {
		return candidate, fmt.Errorf("more than one folder declares the skill %q. Check the repository before you choose a folder", candidate.SkillID)
	}
	candidate.Entry.Digest = hex.EncodeToString(digest.Sum(nil))
	return candidate.withDirectorySkill(match.file, match.skill), nil
}
