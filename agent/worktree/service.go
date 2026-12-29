package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"crude/internal/gitplatform"
	"crude/workspace/fileio"
)

// ErrOverlappingStore means that isolated checkouts cannot be kept outside this project.
var ErrOverlappingStore = errors.New("managed store and logical checkout must be disjoint")

type Service struct {
	mu                     sync.Mutex
	root, store            string
	options                Options
	contexts               map[string]Context
	sizes                  map[string]int64
	investigationArtifacts map[string]investigationArtifacts
	evidence               map[string]evidence
	// verified holds decoded evidence for a short time (evidence_cache.go).
	verified   *evidenceCache
	filtersOff []string // Git options from disableFilters, under mu
	// Derived from committed manifests under mu, read without blocking the actor.
	investigationCounts sync.Map
}

// LogicalRoot reports the immutable workspace identity of this store.
func (s *Service) LogicalRoot() string { return s.root }

func (s *Service) manifestPath(id string) string { return filepath.Join(s.store, id+".json") }

func (s *Service) HasPlanInvestigations(sessionID string) bool {
	_, ok := s.investigationCounts.Load(sessionID)
	return ok
}

func (s *Service) countPlanInvestigation(sessionID string, delta int) {
	value, _ := s.investigationCounts.LoadOrStore(sessionID, 0)
	if count := value.(int) + delta; count > 0 {
		s.investigationCounts.Store(sessionID, count)
	} else {
		s.investigationCounts.Delete(sessionID)
	}
}

// Open is passive: it reads only the current-format records, not the project
// files that belong to them. It neither invokes Git nor creates directories, repairs checkouts, unpins crash-left runs or replays setup.
func Open(root, store string, options Options) (*Service, error) {
	r, err := canonical(root)
	if err != nil {
		return nil, err
	}
	a, err := filepath.Abs(store)
	if err != nil {
		return nil, err
	}
	// Resolve existing ancestors so a symlink cannot conceal an in-project store.
	a, err = canonicalFuture(a)
	if err != nil {
		return nil, err
	}
	if within(r, a) || within(a, r) {
		return nil, ErrOverlappingStore
	}
	if options.MaxFiles <= 0 {
		options.MaxFiles = 20000
	}
	if options.MaxBytes <= 0 {
		options.MaxBytes = 256 << 20
	}
	if options.MaxFileBytes <= 0 {
		options.MaxFileBytes = 32 << 20
	}
	s := &Service{root: r, store: a, options: options, contexts: map[string]Context{}, sizes: map[string]int64{}, investigationArtifacts: map[string]investigationArtifacts{}, evidence: map[string]evidence{}}
	s.verified = newEvidenceCache(2*options.MaxBytes + 64<<20)
	entries, err := os.ReadDir(a)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(a, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || fi.Size() > maxRecordBytes {
			return nil, errors.New("unsafe or oversized manifest")
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var saved record
		if err := json.Unmarshal(data, &saved); err != nil {
			return nil, err
		}
		c := saved.Context
		if c.Version != FormatVersion || c.LogicalRoot != r || e.Name() != c.ID+".json" || !validID(c.ID) || !validOwner(c.Owner) {
			return nil, errors.New("invalid current-format worktree manifest")
		}
		if c.Mode != Shared && c.Mode != Isolated {
			return nil, errors.New("invalid resolved mode")
		}
		want := r
		if c.Mode == Isolated {
			want = filepath.Join(a, c.ID, "checkout")
		}
		if c.Mode == Isolated && c.Root != want {
			return nil, errors.New("manifest checkout ownership mismatch")
		}
		for _, pin := range c.Pins {
			if !validOwner(pin) {
				return nil, errors.New("invalid pin identity")
			}
		}
		if c.Investigation != nil {
			if saved.Files != "" || saved.Result != "" {
				return nil, errors.New("invalid Plan investigation manifest")
			}
			if err := s.openInvestigation(&c, saved.ResultDigest); err != nil {
				return nil, err
			}
		} else if err := s.openEvidence(saved); err != nil {
			return nil, err
		}
		s.contexts[c.ID] = c
		s.sizes[c.ID] = fi.Size() + s.evidence[c.ID].bytes
	}
	investigations := map[struct {
		Investigation
		Source string
	}]bool{}
	for _, c := range s.contexts {
		if c.Investigation != nil && !c.Removed {
			key := struct {
				Investigation
				Source string
			}{*c.Investigation, c.SourceContextID}
			if investigations[key] {
				return nil, errors.New("duplicate Plan investigation identity")
			}
			investigations[key] = true
			s.countPlanInvestigation(c.Investigation.SessionID, 1)
		}
		if c.Mode == Shared {
			want := r
			if c.SourceContextID != "" {
				source, ok := s.contexts[c.SourceContextID]
				if !ok || source.ID == c.ID || source.CommonGitDir != c.CommonGitDir {
					return nil, errors.New("invalid shared source ownership")
				}
				want = source.Root
			}
			if c.Root != want {
				return nil, errors.New("manifest shared checkout ownership mismatch")
			}
		}
	}
	return s, nil
}

func canonical(path string) (string, error) {
	a, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(a)
}

func canonicalFuture(path string) (string, error) {
	if _, err := os.Lstat(path); err == nil {
		return canonical(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	p := filepath.Dir(path)
	if p == path {
		return "", errors.New("cannot resolve store")
	}
	r, err := canonicalFuture(p)
	return filepath.Join(r, filepath.Base(path)), err
}

func within(root, path string) bool {
	r, err := filepath.Rel(root, path)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

func validOwner(o Owner) bool {
	return strings.TrimSpace(o.AgentID) != "" && strings.TrimSpace(o.RunID) != ""
}
func validID(id string) bool  { b, err := hex.DecodeString(id); return err == nil && len(b) == 16 }
func hash(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func safeRelative(path string) error {
	if path == "" || strings.Contains(path, "\\") || strings.ContainsRune(path, 0) || filepath.IsAbs(path) || filepath.ToSlash(filepath.Clean(path)) != path {
		return fmt.Errorf("unsafe repository path %q", path)
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return fmt.Errorf("git administration or unsafe path %q", path)
		}
	}
	return nil
}

// boundedOutput prevents Git output from bypassing capture budgets.
type boundedOutput struct {
	bytes.Buffer
	limit int64
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if int64(b.Len()+len(p)) > b.limit {
		return 0, errors.New("git output exceeds worktree budget")
	}
	return b.Buffer.Write(p)
}
func (s *Service) git(ctx context.Context, root string, args ...string) ([]byte, error) {
	return s.gitInput(ctx, root, nil, args...)
}

// disableFilters turns off every Git filter driver, such as Git LFS, for the
// commands of this service. Crude copies the bytes that are on the disk, so a
// filter has nothing to do, and a program that a repository names must not run
// because Crude reads or archives a worktree.
func (s *Service) disableFilters(ctx context.Context, root string) error {
	names, err := s.git(ctx, root, "config", "--name-only", "-z", "--get-regexp", `^filter\.`)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		names = nil // no filter is configured
	}
	var off []string
	seen := map[string]bool{}
	for _, name := range nulPaths(names) {
		driver := name[:max(0, strings.LastIndexByte(name, '.'))]
		if driver == "filter" || driver == "" || seen[driver] {
			continue
		}
		if strings.Contains(driver, "=") {
			return fmt.Errorf("cannot turn off the Git filter %q; rename it without an equals sign", driver)
		}
		seen[driver] = true
		off = append(off, "-c", driver+".clean=", "-c", driver+".smudge=", "-c", driver+".process=", "-c", driver+".required=false")
	}
	s.filtersOff = off
	return nil
}

func (s *Service) gitInput(ctx context.Context, root string, stdin []byte, args ...string) ([]byte, error) {
	argv := append(append(gitplatform.Args(), "-c", "core.hooksPath="+os.DevNull, "-c", "core.fsmonitor=false"), s.filtersOff...)
	argv = append(append(argv, "-C", root), args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var out = boundedOutput{limit: s.options.MaxBytes}
	var stderr = boundedOutput{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, stderr.String())
	}
	return out.Bytes(), nil
}

func (s *Service) save(c Context) error {
	c.StorageBytes = 0
	if c.Investigation != nil {
		return s.saveInvestigation(c)
	}
	return s.saveExecution(c)
}

func clone[T any](v T) T { data, _ := json.Marshal(v); var c T; _ = json.Unmarshal(data, &c); return c }
func (s *Service) Inspect(id string) (Context, error) {
	s.mu.Lock()
	c, ok := s.contexts[id]
	if !ok {
		s.mu.Unlock()
		return Context{}, errors.New("unknown execution context")
	}
	if c.Investigation != nil {
		// The referenced evidence is immutable. An explicit full read must
		// not block unrelated session metadata or pin updates.
		resultDigest := s.investigationArtifacts[id].resultDigest
		s.mu.Unlock()
		return s.inspectInvestigation(c, resultDigest)
	}
	defer s.mu.Unlock()
	if c.Removed {
		data, err := os.ReadFile(filepath.Join(s.store, "archive", c.ID+".json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Context{}, err
		}
		if err == nil {
			var archived Context
			if err := json.Unmarshal(data, &archived); err != nil {
				return Context{}, err
			}
			if archived.ID != c.ID || archived.Owner != c.Owner || !sameInvestigation(archived.Investigation, c.Investigation) ||
				archived.BaselineDigest != c.BaselineDigest || !archived.Removed {
				return Context{}, errors.New("execution archive identity mismatch")
			}
			return archived, nil
		}
	}
	full, err := s.loaded(c)
	if err != nil {
		return Context{}, err
	}
	full.Pins = slices.Clone(full.Pins)
	full.ArchivedResult, err = s.loadedResult(id)
	return full, err
}

func sameInvestigation(a, b *Investigation) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func compactContext(c Context) Context {
	c.Baseline, c.ArchivedResult, c.DocumentRevisions = nil, nil, nil
	c.Pins = slices.Clone(c.Pins)
	if c.Investigation != nil {
		investigation := *c.Investigation
		c.Investigation = &investigation
	}
	if c.Integration != nil {
		integration := *c.Integration
		c.Integration = &integration
	}
	return c
}

// InspectSummary exposes retained-use metadata without exporting the baseline
// or reading the archive. Inspect is the exact evidence reader.
func (s *Service) InspectSummary(id string) (Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.contexts[id]
	if !ok {
		return Context{}, errors.New("unknown execution context")
	}
	return compactContext(c), nil
}

// ValidateOrdinaryMutation blocks normal native tools from aliasing a Plan
// investigation or overwriting the managed store's control data. Ordinary
// managed checkout paths are still governed by the caller's own execution.
func (s *Service) ValidateOrdinaryMutation(targets []string) error {
	for _, target := range targets {
		abs, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		canon, err := canonicalFuture(abs)
		if err != nil {
			return err
		}
		for _, candidate := range []string{abs, canon} {
			if !within(s.store, candidate) && !within(candidate, s.store) {
				continue
			}
			rel, _ := filepath.Rel(s.store, candidate)
			id, _, _ := strings.Cut(rel, string(filepath.Separator))
			s.mu.Lock()
			c, known := s.contexts[id]
			s.mu.Unlock()
			if !known || c.Removed || c.Investigation != nil || !within(c.Root, candidate) {
				return errors.New("ordinary tools cannot change a Plan investigation or the managed checkout store")
			}
		}
	}
	return nil
}

func (s *Service) List() []Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]Context, 0, len(s.contexts))
	for _, c := range s.contexts {
		// Inventory must not export every baseline byte just to show paths/pins.
		c.StorageBytes = s.sizes[c.ID]
		if c.Investigation != nil && !c.Removed {
			artifacts := s.investigationArtifacts[c.ID]
			c.StorageBytes += artifacts.baselineBytes + artifacts.resultBytes
		}
		result = append(result, compactContext(c))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// Create persists a crash-retained pinned identity before worktree creation. A
// failed materialization stays inspectable and must never be resumed as usable.
func (s *Service) Create(ctx context.Context, req Request) (Context, error) {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return Context{}, err
	}
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Context{}, err
	}
	if !validOwner(req.Owner) {
		return Context{}, errors.New("agent and run identity required")
	}
	mode := req.Mode
	if mode == "" {
		mode = Auto
	}
	if mode != Auto && mode != Shared && mode != Isolated {
		return Context{}, errors.New("unknown isolation mode")
	}
	var investigation *Investigation
	if req.Investigation != (Investigation{}) {
		if mode != Isolated || req.Investigation.SessionID == "" || req.Investigation.Cycle == "" {
			return Context{}, errors.New("plan investigation requires explicit worktree isolation and an exact session and cycle")
		}
		value := req.Investigation
		investigation = &value
		// A crash may publish the manifest before the session binds it.
		// Observe that exact checkout; never recapture a changed source or
		// finish interrupted setup under a second identity.
		for _, existing := range s.contexts {
			if existing.Removed || !sameInvestigation(existing.Investigation, investigation) || existing.SourceContextID != req.SourceContextID {
				continue
			}
			if !existing.Ready {
				return compactContext(existing), errors.New("plan investigation preparation did not finish; review the retained checkout for discard")
			}
			return s.pinInvestigation(ctx, existing.ID, value, req.SourceContextID, req.Owner)
		}
	}
	sourceRoot := s.root
	var source *Context
	if req.SourceContextID != "" {
		c, ok := s.contexts[req.SourceContextID]
		if !ok || !c.Ready || c.Removed || c.LogicalRoot != s.root {
			return Context{}, errors.New("source execution context unavailable or foreign")
		}
		if c.Investigation != nil {
			return Context{}, errors.New("a Plan investigation cannot be used as an execution source")
		}
		if err := s.verifyCheckout(ctx, c); err != nil {
			return Context{}, err
		}
		sourceRoot, source = c.Root, &c
		// Parent checkout bytes are authoritative; caller overlays belong only to logical root.
		req.Documents = nil
	}
	// Shared execution is a binding, not a new snapshot. A child sharing an
	// isolated parent pins that existing checkout for its own exact run.
	shared := func(reason string) (Context, error) {
		c := Context{Version: FormatVersion, LogicalRoot: s.root, Root: sourceRoot, Mode: Shared, Reason: reason, Ready: true, Owner: req.Owner}
		if source != nil {
			pinned := *source
			if !slices.Contains(pinned.Pins, req.Owner) {
				pinned.Pins = append(append([]Owner(nil), pinned.Pins...), req.Owner)
				if err := s.save(pinned); err != nil {
					return Context{}, err
				}
			}
			c.ID, c.CommonGitDir = source.ID, source.CommonGitDir
		}
		return c, nil
	}
	if mode == Shared || mode == Auto && !req.Independent {
		return shared("shared checkout; no separate worktree or snapshot")
	}
	gitRoot, gitErr := s.git(ctx, sourceRoot, "rev-parse", "--show-toplevel")
	if err := ctx.Err(); err != nil {
		return Context{}, err
	}
	isGit := gitErr == nil
	if isGit {
		r, err := canonical(strings.TrimSpace(string(gitRoot)))
		if err != nil || r != sourceRoot {
			return Context{}, errors.New("logical root must be repository top-level")
		}
	}
	// A freshly initialized repository has no commit to branch a worktree
	// from. It shares the checkout like a non-Git project until it does.
	unborn := false
	if isGit && source == nil && req.BaseCommit == "" {
		if _, err := s.git(ctx, sourceRoot, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
			unborn = true
		}
	}
	reason := "explicit separate worktree"
	if mode == Auto {
		mode, reason = Shared, "coupled or read-only task"
		if req.Independent && isGit && !unborn {
			mode, reason = Isolated, "independent task isolation"
		}
		if !isGit {
			reason = "non-Git project uses shared checkout"
		}
		if unborn {
			reason = "repository has no commits yet; shared checkout"
		}
	}
	if mode == Isolated && !isGit {
		return Context{}, fmt.Errorf("worktree requires Git: %w", gitErr)
	}
	if mode == Isolated && unborn {
		return Context{}, errors.New("worktree isolation needs at least one commit; commit once or use shared isolation")
	}
	if mode == Shared {
		return shared(reason)
	}
	include, err := s.ignoredFiles(ctx, sourceRoot, req.IncludeIgnored)
	if err != nil {
		return Context{}, err
	}
	req.IncludeIgnored = include
	if source != nil {
		full, err := s.loaded(*source)
		if err != nil {
			return Context{}, err
		}
		for path := range full.Baseline {
			req.IncludeIgnored = append(req.IncludeIgnored, path)
		}
	}
	if err := s.disableFilters(ctx, sourceRoot); err != nil {
		return Context{}, err
	}
	var base, common string
	if isGit {
		if !unborn {
			ref := "HEAD"
			if req.BaseCommit != "" {
				ref = req.BaseCommit
			}
			b, err := s.git(ctx, sourceRoot, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
			if err != nil {
				return Context{}, err
			}
			base = strings.TrimSpace(string(b))
		}
		g, err := s.git(ctx, sourceRoot, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return Context{}, err
		}
		common, err = canonical(strings.TrimSpace(string(g)))
		if err != nil {
			return Context{}, err
		}
		if within(s.store, common) || within(common, s.store) {
			return Context{}, errors.New("store overlaps Git administration")
		}
	}
	if source != nil {
		if common != source.CommonGitDir {
			return Context{}, errors.New("source repository ownership changed")
		}
		if common != "" {
			g, err := s.git(ctx, s.root, "rev-parse", "--path-format=absolute", "--git-common-dir")
			if err != nil {
				return Context{}, err
			}
			logicalCommon, err := canonical(strings.TrimSpace(string(g)))
			if err != nil || logicalCommon != common {
				return Context{}, errors.New("source belongs to another repository")
			}
		}
	}
	baseline, err := s.capture(ctx, sourceRoot, common, req.Documents, req.IncludeIgnored, isGit)
	if err != nil {
		return Context{}, err
	}
	second, err := s.capture(ctx, sourceRoot, common, req.Documents, req.IncludeIgnored, isGit)
	if err != nil {
		return Context{}, err
	}
	if !baselinesEqual(baseline, second) {
		return Context{}, errors.New("source changed during baseline capture")
	}
	if isGit && !unborn {
		head, err := s.git(ctx, sourceRoot, "rev-parse", "HEAD")
		if err != nil {
			return Context{}, err
		}
		if strings.TrimSpace(string(head)) != base {
			return Context{}, errors.New("HEAD changed during baseline capture")
		}
	}
	if req.BaseCommit != "" {
		head, err := s.git(ctx, sourceRoot, "rev-parse", "HEAD")
		if err != nil {
			return Context{}, err
		}
		if strings.TrimSpace(string(head)) != base {
			return Context{}, errors.New("alternate commit baseline is not supported; exact local HEAD required")
		}
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Context{}, err
	}
	if investigation != nil {
		reason = "Plan investigation checkout; not for integration"
	}
	c := Context{Version: FormatVersion, ID: hex.EncodeToString(random[:]), LogicalRoot: s.root, Root: sourceRoot, SourceContextID: req.SourceContextID, CommonGitDir: common, Mode: mode, Reason: reason, BaseCommit: base, Owner: req.Owner, Investigation: investigation, CreatedAt: time.Now().UTC(), Baseline: baseline, Pins: []Owner{req.Owner}}
	c.DocumentRevisions = map[string]uint64{}
	for path, document := range req.Documents {
		c.DocumentRevisions[path] = document.Revision
	}
	if c.Investigation != nil {
		c.BaselineDigest = investigationBaselineDigest(c)
	}
	if mode == Isolated {
		c.Root = filepath.Join(s.store, c.ID, "checkout")
	}
	// Cancellation before the first save leaves nothing to inspect or clean.
	if err := ctx.Err(); err != nil {
		return Context{}, err
	}
	// Preparation-incomplete contexts stay inspectable, never runnable. Readiness
	// is not intentional Keep: a parent can review/discard a failed setup.
	if err := s.save(c); err != nil {
		return Context{}, err
	}
	created := func() Context {
		if c.Investigation != nil {
			return compactContext(c)
		}
		return c
	}
	if mode == Isolated {
		if err := os.MkdirAll(filepath.Dir(c.Root), 0700); err != nil {
			return created(), err
		}
		// No checkout: Git filters and post-checkout hooks must not execute.
		if _, err := s.git(ctx, s.root, "worktree", "add", "--detach", "--no-checkout", c.Root, base); err != nil {
			return created(), err
		}
		if _, err := s.git(ctx, c.Root, "read-tree", base); err != nil {
			return created(), err
		}
		// Remove only known tracked files missing from the accepted baseline in
		// this newly allocated checkout, never anything in the logical checkout.
		tracked, err := s.git(ctx, c.Root, "ls-files", "-z")
		if err != nil {
			return created(), err
		}
		for _, p := range nulPaths(tracked) {
			if err := ctx.Err(); err != nil {
				return created(), err
			}
			if err := safeRelative(p); err != nil {
				return created(), err
			}
			if _, ok := baseline[p]; !ok {
				if err := os.Remove(filepath.Join(c.Root, filepath.FromSlash(p))); err != nil && !errors.Is(err, os.ErrNotExist) {
					return created(), err
				}
			}
		}
		// The checkout is new and private, and an interrupted preparation is
		// never Ready, so per-file atomic replacement and fsync buy nothing.
		// Readiness is published only after every file is written.
		if err := writeBaseline(ctx, c.Root, baseline); err != nil {
			return created(), err
		}
		// read-tree left the index without file times, so every later
		// "git status" hashed each file again. Record them once now; the
		// service runs Git without optional locks, which never saves them.
		if _, err := s.git(ctx, c.Root, "update-index", "-q", "--refresh"); err != nil && ctx.Err() != nil {
			return created(), ctx.Err()
		}
	}
	ready := c
	ready.Ready = true
	if err := s.save(ready); err != nil {
		return created(), err
	}
	if ready.Investigation != nil {
		return compactContext(ready), nil
	}
	return ready, nil
}

// ignoredFiles returns paths with each folder replaced by the files in it that
// Git ignores. The baseline has the other files already.
func (s *Service) ignoredFiles(ctx context.Context, root string, paths []string) ([]string, error) {
	var files []string
	for _, path := range paths {
		path = strings.TrimSuffix(filepath.ToSlash(path), "/")
		if err := safeRelative(path); err != nil {
			return nil, err
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return nil, fmt.Errorf("include_ignored: %s: %w", path, err)
		}
		if !info.IsDir() {
			files = append(files, path)
			continue
		}
		listed, err := s.git(ctx, root, "ls-files", "--others", "--ignored", "--exclude-standard", "-z", "--", ":(literal)"+path)
		if err != nil {
			return nil, err
		}
		files = append(files, nulPaths(listed)...)
	}
	return files, nil
}

func investigationBaselineDigest(c Context) string {
	type fileIdentity struct {
		Type string
		Mode uint32
		Hash string
	}
	metadata := make(map[string]fileIdentity, len(c.Baseline))
	for path, f := range c.Baseline {
		metadata[path] = fileIdentity{f.Type, f.Mode, f.Hash}
	}
	revisions := c.DocumentRevisions
	if len(revisions) == 0 {
		revisions = nil
	}
	data, _ := json.Marshal(struct {
		Commit    string
		Files     map[string]fileIdentity
		Revisions map[string]uint64
	}{c.BaseCommit, metadata, revisions})
	return hash(data)
}

// baselinesEqual compares two captures by content identity. Each File's Hash
// is computed from its Data, so serializing every byte again is not needed.
func baselinesEqual(a, b map[string]File) bool {
	if len(a) != len(b) {
		return false
	}
	for path, left := range a {
		right, ok := b[path]
		if !ok || left.Type != right.Type || left.Mode != right.Mode || left.Hash != right.Hash || left.DocumentRevision != right.DocumentRevision {
			return false
		}
	}
	return true
}

func nulPaths(data []byte) []string {
	parts := strings.Split(string(data), "\x00")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// linkType is the File type of a symbolic link. Data is the target as written;
// Crude never follows it.
const linkType = "symlink"

func (f *File) link() bool { return f != nil && f.Type == linkType }

func (s *Service) read(root, common, path string) (*File, error) {
	return s.readIn(root, common, path, nil)
}

// readIn reads one path. scan, when set, shares the folder checks and the
// byte budget of one capture.
func (s *Service) readIn(root, common, path string, scan *captureScan) (*File, error) {
	if err := safeRelative(path); err != nil {
		return nil, err
	}
	// A folder on the way that is a link is an entry of its own. The files
	// behind it are not part of this checkout.
	if parentLinked(root, path, scan) {
		return nil, nil
	}
	p := filepath.Join(root, filepath.FromSlash(path))
	if common != "" && within(common, p) {
		return nil, errors.New("git administration excluded")
	}
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return nil, err
		}
		if !scan.reserve(path, int64(len(target))) {
			return nil, errBaselineBudget
		}
		return &File{Type: linkType, Mode: 0o777, Hash: hash([]byte(target)), Data: []byte(target)}, nil
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("nonregular state unsupported: %s", path)
	}
	if fi.Size() > s.options.MaxFileBytes {
		return nil, errors.New("file exceeds baseline budget")
	}
	if !scan.reserve(path, fi.Size()) {
		return nil, errBaselineBudget
	}
	if scan == nil {
		scan = newCaptureScan(root)
	}
	if scan.beforeOpen != nil {
		scan.beforeOpen(path)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	if scan.afterOpen != nil {
		scan.afterOpen(path)
	}
	if err := verifyOpened(f, root, path, fi, scan); err != nil {
		f.Close()
		return nil, err
	}
	// A file that grows while it is read counts each new byte before it is
	// kept, so the reads together stay within the budget by at most one
	// read call each.
	var buf bytes.Buffer
	buf.Grow(int(fi.Size()) + bytes.MinRead)
	_, readErr := buf.ReadFrom(&growthReader{r: io.LimitReader(f, s.options.MaxFileBytes+1), scan: scan, path: path, counted: fi.Size()})
	closeErr := f.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	data := buf.Bytes()
	if int64(len(data)) > s.options.MaxFileBytes {
		return nil, errors.New("file grew beyond baseline budget")
	}
	return &File{Type: "file", Mode: uint32(fi.Mode().Perm()), Hash: hash(data), Data: data}, nil
}

// growthReader counts the bytes of a file beyond the size that its capture
// already counted.
type growthReader struct {
	r       io.Reader
	scan    *captureScan
	path    string
	counted int64
}

func (g *growthReader) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	if extra := int64(n) - g.counted; extra > 0 {
		g.counted = 0
		if !g.scan.reserve(g.path, extra) {
			return n, errBaselineBudget
		}
	} else {
		g.counted -= int64(n)
	}
	return n, err
}

// errChangedWhileRead is the error of a path that was replaced while it was
// read, so its bytes may come from outside the checkout.
var errChangedWhileRead = errors.New("a file or folder changed while Crude read it; try again")

// errBaselineBudget is the error of a capture larger than Options.MaxBytes.
var errBaselineBudget = errors.New("baseline byte budget exceeded")

func (s *Service) capture(ctx context.Context, root, common string, docs map[string]Document, include []string, isGit bool) (map[string]File, error) {
	paths, submodules := map[string]bool{}, map[string]bool{}
	if isGit {
		unmerged, err := s.git(ctx, root, "ls-files", "--unmerged", "-z")
		if err != nil {
			return nil, err
		}
		if len(unmerged) != 0 {
			return nil, errors.New("unresolved Git index baseline unsupported")
		}
		// A submodule is another repository. The worktree has its empty folder,
		// as a new clone has; "git submodule update --init" fills it.
		staged, err := s.git(ctx, root, "ls-files", "--stage", "-z")
		if err != nil {
			return nil, err
		}
		for _, entry := range nulPaths(staged) {
			if name, ok := strings.CutPrefix(entry, "160000 "); ok {
				if _, path, ok := strings.Cut(name, "\t"); ok {
					submodules[path] = true
				}
			}
		}
		data, err := s.git(ctx, root, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, err
		}
		for _, p := range nulPaths(data) {
			paths[p] = true
		}
	} else {
		if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == root {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if strings.EqualFold(d.Name(), ".git") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				rel, err := filepath.Rel(root, p)
				if err != nil {
					return err
				}
				paths[filepath.ToSlash(rel)] = true
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	for _, p := range include {
		paths[p] = true
	}
	for p := range docs {
		paths[p] = true
	}
	for p := range submodules {
		delete(paths, p)
	}
	if len(paths) > s.options.MaxFiles {
		return nil, errors.New("baseline file-count budget exceeded")
	}
	read, err := s.readAll(ctx, root, common, slices.Collect(maps.Keys(paths)), docs)
	if err != nil {
		return nil, err
	}
	files := map[string]File{}
	var total int64
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		f := read[p]
		if d, ok := docs[p]; ok {
			if d.Revision == 0 {
				return nil, errors.New("accepted document revision required")
			}
			if !d.Exists {
				f = nil
			} else {
				mode := d.Mode
				if mode == 0 {
					mode = defaultDocumentMode
					if f != nil {
						mode = f.Mode
					}
				}
				f = &File{Type: "file", Mode: mode, Hash: hash(d.Data), Data: append([]byte(nil), d.Data...), DocumentRevision: d.Revision}
			}
		}
		if f != nil {
			total += int64(len(f.Data))
			if int64(len(f.Data)) > s.options.MaxFileBytes || total > s.options.MaxBytes {
				return nil, errBaselineBudget
			}
			files[p] = *f
		}
	}
	return files, nil
}
