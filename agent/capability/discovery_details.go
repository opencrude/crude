package capability

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/PuerkitoBio/goquery"

	"crude/agent/skills"
	captypes "crude/types/capability"
)

// DiscoveryDetails reads publisher information for one explicitly opened
// public result. It never writes to the candidate cache: an install still
// resolves and reviews its own exact source, revision and launch settings.
func (s *Service) DiscoveryDetails(ctx context.Context, id string) (captypes.Entry, error) {
	s.mu.RLock()
	candidate, ok := s.candidates[id]
	source := s.settings.Sources[candidate.Entry.Source]
	s.mu.RUnlock()
	if !ok || !candidate.publicCatalog || !source.PublicCatalog() {
		return captypes.Entry{}, errors.New("the source changed. Search again")
	}
	slug := publicRepository(candidate.Entry.Repository)
	if slug == "" {
		return candidate.Entry, nil
	}
	ctx, cancel := context.WithTimeout(s.route.Context(ctx), 12*time.Second)
	defer cancel()
	return repositoryDetails(ctx, candidate, slug, fetchCatalogFile)
}

// A repository link is not a request URL. Use only its two name segments
// with fixed public hosts and no credentials, arbitrary paths or queries.
var repositoryName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,99}$`)

func publicRepository(repository string) string {
	slug, ok := strings.CutPrefix(repository, "https://github.com/")
	if !ok {
		return ""
	}
	owner, repo, ok := githubSlug(strings.TrimSuffix(strings.TrimSuffix(slug, "/"), ".git"))
	if !ok || !repositoryName.MatchString(owner) || !repositoryName.MatchString(repo) {
		return ""
	}
	return owner + "/" + repo
}

type catalogFetch func(context.Context, string, string, int64) ([]byte, error)

func fetchCatalogFile(ctx context.Context, address, accept string, limit int64) ([]byte, error) {
	var data bytes.Buffer
	err := fetchDocument(ctx, address, accept, 10*time.Second, limit, &data, false)
	return data.Bytes(), err
}

// Repository statistics are optional. An unavailable avatar or a missing
// README must not hide a registry description or prevent an install.
func repositoryDetails(ctx context.Context, candidate Candidate, slug string, fetch catalogFetch) (captypes.Entry, error) {
	entry := candidate.Entry
	api := "https://api.github.com/repos/" + slug
	var wg sync.WaitGroup
	wg.Go(func() {
		data, err := fetch(ctx, api, "application/json", 128<<10)
		var metadata struct {
			Stars int64 `json:"stargazers_count"`
			Owner struct {
				ID int64 `json:"id"`
			} `json:"owner"`
		}
		if err != nil || json.Unmarshal(data, &metadata) != nil {
			return
		}
		entry.Stars = max(0, metadata.Stars)
		if metadata.Owner.ID > 0 && entry.Picture == "" {
			avatar := fmt.Sprintf("https://avatars.githubusercontent.com/u/%d?s=96", metadata.Owner.ID)
			if data, err := fetch(ctx, avatar, "image/*", 96<<10); err == nil {
				if mime := http.DetectContentType(data); strings.HasPrefix(mime, "image/") {
					entry.Picture = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
				}
			}
		}
	})
	if entry.Kind == captypes.KindSkill {
		if skill, err := publicSkill(ctx, candidate, slug, fetch); err == nil {
			entry.Description, entry.Document = skill.Description, skill.Instructions
		}
	} else if data, err := fetch(ctx, api+"/readme", "application/vnd.github.raw+json", 128<<10); err == nil && utf8.Valid(data) {
		entry.Document = string(data)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil && (errors.Is(err, context.Canceled) || entry.Document == "" && entry.Picture == "" && entry.Stars == 0) {
		return captypes.Entry{}, err
	}
	if entry.Kind == captypes.KindSkill && entry.Description == "" && entry.Document == "" {
		return entry, errors.New("could not read SKILL.md. Open the repository to see the skill")
	}
	return entry, nil
}

func publicSkill(ctx context.Context, candidate Candidate, slug string, fetch catalogFetch) (skills.Skill, error) {
	if candidate.Entry.Source == captypes.SkillsDirectorySourceID {
		return directoryPage(ctx, slug, candidate.SkillID, fetch)
	}
	file := strings.TrimPrefix(candidate.Subpath+"/SKILL.md", "/")
	if path.Clean(file) != file || strings.HasPrefix(file, "../") {
		return skills.Skill{}, skills.ErrUnsafePath
	}
	raw := url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + slug + "/" + candidate.Entry.Version + "/" + file}
	data, err := fetch(ctx, raw.String(), "text/plain", skills.MaxDefinitionBytes)
	if err != nil {
		return skills.Skill{}, err
	}
	return skills.ParseDefinition(data, path.Base(candidate.Subpath))
}

// skills.sh search returns a name and count, not the description. Its public
// page contains the summary and rendered SKILL.md, including for listings
// whose name is not the GitHub folder name. Never infer an install path here.
func directoryPage(ctx context.Context, slug, skillID string, fetch catalogFetch) (skills.Skill, error) {
	if !repositoryName.MatchString(skillID) {
		return skills.Skill{}, skills.ErrInvalid
	}
	address := "https://www.skills.sh/" + slug + "/" + skillID
	data, err := fetch(ctx, address, "text/html", 1<<20)
	if err != nil {
		return skills.Skill{}, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(data))
	if err != nil {
		return skills.Skill{}, err
	}
	blocks := doc.Find(".prose")
	if blocks.Length() == 0 || strings.TrimSpace(doc.Find("h1").First().Text()) != skillID {
		return skills.Skill{}, skills.ErrInvalid
	}
	var skill skills.Skill
	var body []string
	for i := range min(blocks.Length(), 2) {
		block := blocks.Eq(i)
		if i == 0 {
			skill.Description = strings.Join(strings.Fields(block.Find("p").First().Text()), " ")
			block.Find("p").First().Remove()
		}
		markdown, err := htmltomarkdown.ConvertNode(block.Get(0), converter.WithContext(ctx), converter.WithDomain(address))
		if err != nil {
			return skills.Skill{}, err
		}
		body = append(body, strings.TrimSpace(string(markdown)))
	}
	skill.Instructions = strings.TrimSpace(strings.Join(body, "\n\n"))
	if len(skill.Description) > skills.MaxFrontmatterBytes || len(skill.Instructions) > 128<<10 {
		return skills.Skill{}, skills.ErrLimit
	}
	return skill, nil
}
