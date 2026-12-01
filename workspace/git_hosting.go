package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"crude/internal/gitplatform"
	"crude/workspace/fileio"
)

// GitHostingProvider selects the review provider explicitly.
type GitHostingProvider string

const (
	// GitHostingGitHub reads pull requests on github.com.
	GitHostingGitHub GitHostingProvider = "github"
	// GitHostingGitLab reads merge requests on GitLab.com and self-managed hosts.
	GitHostingGitLab GitHostingProvider = "gitlab"
)

// GitHostingTarget identifies a provider project on one named fetch remote.
// Obtain it with HostingTarget before requesting a network read.
type GitHostingTarget struct {
	Remote   string
	Provider GitHostingProvider
	Host     string
	Project  string
}

// GitHostingListRequest selects one page of open reviews. Page defaults to 1.
// Limit defaults to 30 and accepts values from 1 to 100.
type GitHostingListRequest struct {
	Target GitHostingTarget
	Limit  int
	Page   int
}

// GitHostingViewRequest selects a project-local pull or merge request number.
type GitHostingViewRequest struct {
	Target GitHostingTarget
	Number int
}

// GitHostingReview contains review data. Only a detail read populates Body.
// Review text is untrusted provider content, not terminal markup.
type GitHostingReview struct {
	Number           int
	Title, Body, URL string
	State, Author    string
	Head, Base       string
	Draft            bool
	UpdatedAt        time.Time
}

// ErrGitHostingTargetChanged means the requested target is no longer current.
var ErrGitHostingTargetChanged = errors.New("The remote changed. Choose the remote again.")

// HostingTarget resolves the selected remote's first effective fetch URL
// without contacting the provider. Push URLs and upstreams are not considered.
func (s *GitService) HostingTarget(ctx context.Context, remote string, provider GitHostingProvider) (GitHostingTarget, error) {
	if provider != GitHostingGitHub && provider != GitHostingGitLab {
		return GitHostingTarget{}, errors.New("Choose GitHub or GitLab.")
	}
	if err := s.lock(ctx); err != nil {
		return GitHostingTarget{}, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return GitHostingTarget{}, err
	}
	if !validGitRemoteName(remote) {
		return GitHostingTarget{}, errors.New("Choose a valid remote name.")
	}
	raw, err := gitHostingFetchURL(ctx, root, remote)
	if err != nil {
		return GitHostingTarget{}, err
	}
	host, project, ok := gitHostingProject(provider, raw)
	if !ok {
		return GitHostingTarget{}, errors.New("This fetch URL does not identify a project for the selected provider. Choose another remote or provider.")
	}
	return GitHostingTarget{Remote: remote, Provider: provider, Host: host, Project: project}, ctx.Err()
}

func gitHostingFetchURL(ctx context.Context, root, remote string) (string, error) {
	defer observeGit([]string{"remote"}, time.Now())
	cmd := exec.CommandContext(ctx, "git", append(gitplatform.Args(), "--no-pager", "-C", root, "remote", "get-url", "--", remote)...)
	// Git settings may provide insteadOf rules, but inherited Git command
	// overrides must not resolve the remote in a different repository.
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(key) {
		case "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM":
			cmd.Env = append(cmd.Env, pair)
		default:
			if !strings.HasPrefix(strings.ToUpper(key), "GIT_") {
				cmd.Env = append(cmd.Env, pair)
			}
		}
	}
	cmd.WaitDelay = time.Second
	out := gitBoundedOutput{limit: 8 << 10}
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrGitNotInstalled
	}
	if err != nil || out.overflow {
		// A bad remote can contain credentials. Do not copy Git diagnostics.
		return "", errors.New("Could not read the fetch URL. Check the selected Git remote.")
	}
	return strings.TrimSuffix(strings.TrimSuffix(out.String(), "\n"), "\r"), nil
}

var (
	gitHostingDNSLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	gitHostingPathPart = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
	gitHostingSCP      = regexp.MustCompile(`^(?:[A-Za-z0-9_.-]+@)?([A-Za-z0-9.-]+):([^:]+)$`)
)

func gitHostingProject(provider GitHostingProvider, remoteURL string) (host, project string, ok bool) {
	if strings.ContainsFunc(remoteURL, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", "", false
	}
	if strings.Contains(remoteURL, "://") {
		u, err := url.Parse(remoteURL)
		if err != nil || u.Opaque != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(remoteURL, "#") {
			return "", "", false
		}
		host = strings.ToLower(u.Hostname())
		if strings.HasSuffix(u.Host, ":") || u.RawPath != "" || strings.Contains(u.EscapedPath(), "%") {
			return "", "", false
		}
		switch u.Scheme {
		case "https":
			if u.Port() != "" && u.Port() != "443" {
				return "", "", false
			}
		case "ssh":
			if u.Port() != "" {
				port, err := strconv.ParseUint(u.Port(), 10, 16)
				if err != nil || port == 0 {
					return "", "", false
				}
			}
			if provider == GitHostingGitHub && host == "ssh.github.com" && u.Port() == "443" {
				host = "github.com"
			}
		default:
			return "", "", false
		}
		project = strings.TrimPrefix(u.Path, "/")
	} else {
		match := gitHostingSCP.FindStringSubmatch(remoteURL)
		if match == nil {
			return "", "", false
		}
		host, project = strings.ToLower(match[1]), strings.TrimPrefix(match[2], "/")
	}
	if len(host) > 253 || !strings.Contains(host, ".") || !strings.ContainsAny(host[strings.LastIndexByte(host, '.')+1:], "abcdefghijklmnopqrstuvwxyz") {
		return "", "", false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !gitHostingDNSLabel.MatchString(label) {
			return "", "", false
		}
	}
	project = strings.TrimSuffix(strings.TrimSuffix(project, "/"), ".git")
	parts := strings.Split(project, "/")
	if len(parts) < 2 || len(project) > 1024 {
		return "", "", false
	}
	for _, part := range parts {
		if !gitHostingPathPart.MatchString(part) || strings.HasSuffix(part, ".") {
			return "", "", false
		}
	}
	switch provider {
	case GitHostingGitHub:
		if host != "github.com" || len(parts) != 2 {
			return "", "", false
		}
	case GitHostingGitLab:
		if host == "github.com" || strings.HasSuffix(host, ".github.com") {
			return "", "", false
		}
	default:
		return "", "", false
	}
	return host, project, true
}

// ListHostingReviews reads one page of open reviews from the exact selected
// target. It does not discover a project from the current branch or upstream.
func (s *GitService) ListHostingReviews(ctx context.Context, req GitHostingListRequest) ([]GitHostingReview, error) {
	limit, page := req.Limit, req.Page
	if limit == 0 {
		limit = 30
	}
	if page == 0 {
		page = 1
	}
	if limit < 1 || limit > 100 || page < 1 {
		return nil, errors.New("Choose a page number above zero and a page size from 1 to 100.")
	}
	data, err := s.readGitHosting(ctx, req.Target, 0, limit, page)
	if err != nil {
		return nil, err
	}
	var rows []gitHostingJSON
	if err := json.Unmarshal(data, &rows); err != nil || rows == nil || len(rows) > limit {
		return nil, errGitHostingResponse
	}
	reviews := make([]GitHostingReview, 0, len(rows))
	for _, row := range rows {
		review, err := row.review(req.Target, 0)
		if err != nil || review.State != "open" {
			return nil, errGitHostingResponse
		}
		reviews = append(reviews, review)
	}
	return reviews, ctx.Err()
}

// ViewHostingReview reads one review from the exact selected target.
func (s *GitService) ViewHostingReview(ctx context.Context, req GitHostingViewRequest) (GitHostingReview, error) {
	if req.Number < 1 {
		return GitHostingReview{}, errors.New("Choose a review number above zero.")
	}
	data, err := s.readGitHosting(ctx, req.Target, req.Number, 0, 0)
	if err != nil {
		return GitHostingReview{}, err
	}
	var row gitHostingJSON
	if err := json.Unmarshal(data, &row); err != nil {
		return GitHostingReview{}, errGitHostingResponse
	}
	return row.review(req.Target, req.Number)
}

func (s *GitService) readGitHosting(ctx context.Context, target GitHostingTarget, number, limit, page int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	current, err := s.HostingTarget(ctx, target.Remote, target.Provider)
	if err != nil {
		return nil, err
	}
	if current != target {
		return nil, ErrGitHostingTargetChanged
	}
	cli, endpoint, state := "gh", "repos/"+target.Project+"/pulls", "open"
	if target.Provider == GitHostingGitLab {
		cli, endpoint, state = "glab", "projects/"+url.PathEscape(target.Project)+"/merge_requests", "opened"
	}
	if number > 0 {
		endpoint += "/" + strconv.Itoa(number)
	} else {
		endpoint += fmt.Sprintf("?state=%s&per_page=%d&page=%d", state, limit, page)
	}
	executable, err := exec.LookPath(cli)
	if err != nil {
		return nil, fmt.Errorf("Could not start %s. Install %s on the machine that runs Crude's core, then try again", cli, cli)
	}
	if !filepath.IsAbs(executable) {
		return nil, fmt.Errorf("Could not start %s. Use an absolute directory for %s in PATH", cli, cli)
	}
	// Do not let a repository-local CLI configuration select a new API host,
	// alter credentials, or change the project. The explicit endpoint and host
	// make a checkout unnecessary. Clean up only the empty directory we own.
	dir, err := os.MkdirTemp("", "crude-git-hosting-")
	if err != nil {
		return nil, errors.New("Could not prepare to read reviews. Check that the temporary folder is writable.")
	}
	defer func() { _ = os.Remove(dir) }()
	out, err := fileio.RunOwnedCommand(ctx, fileio.OwnedCommand{
		Executable:  executable,
		Arguments:   []string{"api", "--hostname", target.Host, "--method", "GET", endpoint},
		Directory:   dir,
		Environment: gitHostingEnv(os.Environ(), filepath.Dir(dir)),
		OutputLimit: 4 << 20,
	})
	if err != nil {
		var unverified *fileio.CommandTreeUnverifiedError
		if errors.As(err, &unverified) {
			return nil, fmt.Errorf("Could not confirm that %s stopped", cli)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// CLI diagnostics can contain URLs, credentials, or provider text. Do
		// not forward them to the UI or to logs.
		return nil, fmt.Errorf("Could not read reviews with %s. Check the connection and your access to this project", cli)
	}
	if out.Truncated {
		return nil, errors.New("The review response is too large. For a list, try a smaller page size.")
	}
	return out.Output, ctx.Err()
}

func gitHostingEnv(inherited []string, ceiling string) []string {
	env := make([]string, 0, len(inherited)+12)
	for _, pair := range inherited {
		key, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(key) {
		case "GH_REPO", "GITLAB_REPO", "GITLAB_API_HOST", "GITLAB_SUBFOLDER", "GH_FORCE_TTY", "GLAB_FORCE_TTY", "COLUMNS":
			continue
		case "GH_DEBUG", "DEBUG", "GLAB_DEBUG", "GLAB_TRACE", "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_DISCOVERY_ACROSS_FILESYSTEM":
			continue
		}
		env = append(env, pair)
	}
	// Keep host-bound credential settings intact. Rebinding GITLAB_HOST to a
	// selected remote would also rebind any inherited unscoped GitLab token.
	return append(env, "GIT_CEILING_DIRECTORIES="+ceiling, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never",
		"GH_PROMPT_DISABLED=1", "GLAB_PROMPT_DISABLED=1", "NO_PROMPT=1", "GH_NO_UPDATE_NOTIFIER=1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "GLAB_CHECK_UPDATE=false", "CHECK_UPDATE=false",
		"GLAB_ENABLE_CI_AUTOLOGIN=false", "NO_COLOR=1", "GLAB_COLOR=never", "GH_PAGER=cat", "PAGER=cat")
}

var errGitHostingResponse = errors.New("Could not read the review response for this project.")

type gitHostingJSON struct {
	Number, IID              int
	Title, Body, Description string
	State                    string
	HTMLURL                  string     `json:"html_url"`
	WebURL                   string     `json:"web_url"`
	SourceBranch             string     `json:"source_branch"`
	TargetBranch             string     `json:"target_branch"`
	UpdatedAt                time.Time  `json:"updated_at"`
	MergedAt                 *time.Time `json:"merged_at"`
	Draft                    bool
	WorkInProgress           bool `json:"work_in_progress"`
	Head, Base               struct{ Ref string }
	User                     struct{ Login string }
	Author                   struct{ Username string }
}

func (row gitHostingJSON) review(target GitHostingTarget, number int) (GitHostingReview, error) {
	result := GitHostingReview{Number: row.Number, Title: row.Title, Body: row.Body, State: row.State,
		Author: row.User.Login, Head: row.Head.Ref, Base: row.Base.Ref, Draft: row.Draft, UpdatedAt: row.UpdatedAt}
	link, section := row.HTMLURL, "/pull/"
	if target.Provider == GitHostingGitLab {
		link, section = row.WebURL, "/-/merge_requests/"
		result.Number, result.Body = row.IID, row.Description
		result.Author, result.Head, result.Base = row.Author.Username, row.SourceBranch, row.TargetBranch
		result.Draft = row.Draft || row.WorkInProgress
		if result.State == "opened" || result.State == "reopened" {
			result.State = "open"
		}
	} else if result.State == "closed" && row.MergedAt != nil {
		result.State = "merged"
	}
	if result.Number < 1 || (number != 0 && result.Number != number) || result.Title == "" {
		return GitHostingReview{}, errGitHostingResponse
	}
	switch result.State {
	case "open", "closed", "merged", "locked":
	default:
		return GitHostingReview{}, errGitHostingResponse
	}
	path := "/" + target.Project + section + strconv.Itoa(result.Number)
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, target.Host) || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || !gitHostingPathMatches(target.Provider, u.Path, path) {
		return GitHostingReview{}, errGitHostingResponse
	}
	result.URL = "https://" + target.Host + u.Path
	if number == 0 {
		result.Body = ""
	}
	return result, nil
}

func gitHostingPathMatches(provider GitHostingProvider, actual, expected string) bool {
	if provider == GitHostingGitHub {
		return strings.EqualFold(actual, expected)
	}
	return actual == expected
}
