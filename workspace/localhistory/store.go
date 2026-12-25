package localhistory

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"crude/workspace/fileio"

	_ "crude/internal/sqlitedriver"
	"github.com/gofrs/flock"
	"github.com/restic/chunker"
)

const (
	chunkMagic         = "CRLHCH01"
	chunkMin           = 256 * 1024
	chunkMax           = 8 * 1024 * 1024
	defaultMaxFileSize = 100 * 1024 * 1024
	chunkPolynomial    = chunker.Pol(0x3DA3358B4DC173)
)

var chunkBufferPool = sync.Pool{New: func() any { buffer := make([]byte, chunkMax); return &buffer }}

type Store struct {
	mu                  sync.Mutex
	opMu                sync.Mutex
	opWg                sync.WaitGroup
	closing             bool
	root                string
	workspaceRoot       string
	workspaceInfo       os.FileInfo
	db                  *sql.DB
	processLock         *flock.Flock
	instanceLock        *flock.Flock
	beforeApply         func(index int, change Change) error
	beforeDirectoryMode func(change Change) error
	// stats caches file content identities from the last scan, keyed by
	// relative path, so unchanged files are not re-read and re-hashed.
	statCache map[string]statEntry
	statMu    sync.Mutex
	// verified holds file objects whose chunks this Store has already read
	// and hash-checked, and verifiedSnapshots the protected snapshots whose
	// complete evidence it checked. Manifests and objects are content-addressed
	// and immutable, and this Store's GC never deletes what a protected
	// snapshot references, so retention reuses the proof instead of
	// decompressing every protected snapshot on each prune.
	verified          map[string]FileObject
	verifiedSnapshots map[string]bool
	verifiedMu        sync.Mutex
	// captures holds SnapshotIfChanged requests that wait for the store.
	// The next caller that holds mu serves all of them with one scan.
	captures   []*captureRequest
	capturesMu sync.Mutex
	// events remembers which paths each snapshot changed, so the History
	// panel reads every immutable manifest once per Store, not per view.
	events eventIndex
}

// statEntry is a file's observed metadata and the content it had then.
// Like Git's index, a match on size, modification time and identity means
// unchanged content; entries observed within racyWindow of their own
// modification are always re-read.
type statEntry struct {
	size     int64
	modTime  int64
	change   int64
	identity string
	scanned  int64
	stored   bool
	entry    Entry
}

const racyWindow = 2 * time.Second

func Open(storeRoot, workspaceRoot string) (*Store, error) {
	root, err := filepath.Abs(storeRoot)
	if err != nil {
		return nil, fmt.Errorf("localhistory: resolve store root: %w", err)
	}
	workspace, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("localhistory: resolve workspace root: %w", err)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(workspace); resolveErr == nil {
		workspace = resolved
	}
	if sameOrInside(root, workspace) {
		return nil, errors.New("localhistory: store must be outside workspace")
	}
	workspaceInfo, err := os.Stat(workspace)
	if err != nil || !workspaceInfo.IsDir() {
		return nil, errors.New("localhistory: workspace root is unavailable or not a directory")
	}
	// Retain handle-derived identity: Windows path-based Stat defers ID lookup,
	// which would otherwise identify a later replacement at the same path.
	workspaceHandle, err := os.Open(workspace)
	if err != nil {
		return nil, fmt.Errorf("localhistory: open workspace root: %w", err)
	}
	openedInfo, statErr := workspaceHandle.Stat()
	closeErr := workspaceHandle.Close()
	if statErr != nil || closeErr != nil || !os.SameFile(workspaceInfo, openedInfo) {
		return nil, errors.New("localhistory: workspace root changed while opening")
	}
	workspaceInfo = openedInfo
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("localhistory: create store root: %w", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("localhistory: resolve created store root: %w", err)
	}
	if sameOrInside(resolvedRoot, workspace) {
		return nil, errors.New("localhistory: store must be outside workspace")
	}
	root = resolvedRoot
	for _, dir := range []string{
		filepath.Join(root, "objects", "chunks"),
		filepath.Join(root, "objects", "files"),
		filepath.Join(root, "manifests"),
		filepath.Join(root, "plans"),
		filepath.Join(root, "tmp"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("localhistory: create store: %w", err)
		}
	}
	instanceLock, err := acquireInstanceLock(root)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "history.db"))
	if err != nil {
		_ = instanceLock.Unlock()
		return nil, fmt.Errorf("localhistory: open metadata: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := migrateMetadata(db); err != nil {
		_ = db.Close()
		_ = instanceLock.Unlock()
		return nil, err
	}
	store := &Store{root: root, workspaceRoot: workspace, workspaceInfo: workspaceInfo, db: db, processLock: flock.New(filepath.Join(root, "mutation.lock")), instanceLock: instanceLock}
	if err := store.recoverManifestIndex(); err != nil {
		_ = db.Close()
		_ = instanceLock.Unlock()
		return nil, err
	}
	if err := store.recoverPlanIndex(); err != nil {
		_ = db.Close()
		_ = instanceLock.Unlock()
		return nil, err
	}
	if err := store.MarkInterruptedScopes(time.Now()); err != nil {
		_ = db.Close()
		_ = instanceLock.Unlock()
		return nil, fmt.Errorf("localhistory: recover interrupted scopes: %w", err)
	}
	if err := store.markPreparedOperationsAmbiguous(); err != nil {
		_ = db.Close()
		_ = instanceLock.Unlock()
		return nil, fmt.Errorf("localhistory: reconcile prepared operations: %w", err)
	}
	if err := store.recoverInterruptedRestores(); err != nil {
		_ = db.Close()
		_ = instanceLock.Unlock()
		return nil, fmt.Errorf("localhistory: recover interrupted restore: %w", err)
	}
	store.loadStatCache()
	return store, nil
}

// statCacheFile keeps the stat cache from one Store to the next, so the first
// capture after a core restart reads only the files that changed. It is only
// a cache: a missing, damaged or older file is ignored, and each entry must
// match the file and still have its object, exactly like an entry kept in
// memory between two scans.
const statCacheFile = "stat-cache.json"

type savedStats struct {
	Version int         `json:"version"`
	Entries []savedStat `json:"entries"`
}

type savedStat struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	ModTime  int64  `json:"mtime"`
	Change   int64  `json:"change,omitempty"`
	Identity string `json:"identity,omitempty"`
	Scanned  int64  `json:"scanned"`
	Entry    Entry  `json:"entry"`
}

func (s *Store) loadStatCache() {
	data, err := os.ReadFile(filepath.Join(s.root, statCacheFile))
	if err != nil {
		return
	}
	var saved savedStats
	if json.Unmarshal(data, &saved) != nil || saved.Version != FormatVersion {
		return
	}
	cache := make(map[string]statEntry, len(saved.Entries))
	for _, stat := range saved.Entries {
		cache[stat.Path] = statEntry{size: stat.Size, modTime: stat.ModTime, change: stat.Change,
			identity: stat.Identity, scanned: stat.Scanned, stored: true, entry: stat.Entry}
	}
	s.statMu.Lock()
	s.statCache = cache
	s.statMu.Unlock()
}

func (s *Store) saveStatCache() error {
	saved := savedStats{Version: FormatVersion}
	s.statMu.Lock()
	for rel, stat := range s.statCache {
		if stat.stored {
			saved.Entries = append(saved.Entries, savedStat{Path: rel, Size: stat.size, ModTime: stat.modTime,
				Change: stat.change, Identity: stat.identity, Scanned: stat.scanned, Entry: stat.entry})
		}
	}
	s.statMu.Unlock()
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return writeBytesAtomic(filepath.Join(s.root, statCacheFile), data, 0o600)
}

func (s *Store) Root() string          { return s.root }
func (s *Store) WorkspaceRoot() string { return s.workspaceRoot }

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	s.opMu.Lock()
	if s.closing {
		s.opMu.Unlock()
		return nil
	}
	s.closing = true
	s.opMu.Unlock()
	s.opWg.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	// A cache that cannot be saved only costs the next Store a full read.
	_ = s.saveStatCache()
	err := s.db.Close()
	if s.instanceLock != nil {
		if unlockErr := s.instanceLock.Unlock(); err == nil {
			err = unlockErr
		}
	}
	return err
}

func (s *Store) beginOperation() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closing {
		return errors.New("localhistory: store is closing")
	}
	s.opWg.Add(1)
	return nil
}

func (s *Store) endOperation() { s.opWg.Done() }

func (s *Store) validateWorkspaceRoot() error {
	info, err := os.Stat(s.workspaceRoot)
	if err != nil || !info.IsDir() || !os.SameFile(s.workspaceInfo, info) {
		return errors.New("localhistory: workspace root identity changed; reopen the workspace before continuing")
	}
	return nil
}

func (s *Store) lockMutation(ctx context.Context) (func(), error) {
	if s.processLock == nil {
		return func() {}, nil
	}
	locked, err := s.processLock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, ctx.Err()
	}
	return func() { _ = s.processLock.Unlock() }, nil
}

func sameOrInside(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

func objectPath(root, kind, hash, suffix string) (string, error) {
	if len(hash) != sha256.Size*2 {
		return "", errors.New("localhistory: invalid object hash")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", errors.New("localhistory: invalid object hash")
	}
	return filepath.Join(root, "objects", kind, hash[:2], hash+suffix), nil
}

func (s *Store) storeRegularFile(ctx context.Context, path string) (Entry, error) {
	f, err := fileio.OpenReadSharedDelete(path)
	if err != nil {
		return Entry{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Entry{}, err
	}
	if info.Size() <= chunkMin {
		data, err := io.ReadAll(f)
		if err != nil {
			return Entry{}, err
		}
		obj := FileObject{Version: FormatVersion, Hash: sha256Hex(data), Size: int64(len(data))}
		if len(data) > 0 {
			hash := sha256Hex(data)
			if err := s.writeChunk(hash, data); err != nil {
				return Entry{}, err
			}
			obj.Chunks = []ChunkRef{{Hash: hash, Size: int64(len(data))}}
		}
		if err := s.writeFileObject(obj); err != nil {
			return Entry{}, err
		}
		return Entry{Type: EntryFile, Mode: storedMode(info.Mode()), Hash: obj.Hash, Size: obj.Size}, nil
	}
	chnkr := chunker.New(f, chunkPolynomial, chunker.WithBoundaries(chunkMin, chunkMax))
	buffer := chunkBufferPool.Get().(*[]byte)
	buf := *buffer
	defer chunkBufferPool.Put(buffer)
	whole := sha256.New()
	obj := FileObject{Version: FormatVersion}
	for {
		if err := ctx.Err(); err != nil {
			return Entry{}, err
		}
		chunk, err := chnkr.Next(buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Entry{}, fmt.Errorf("chunk %s: %w", path, err)
		}
		data := append([]byte(nil), chunk.Data...)
		if _, err := whole.Write(data); err != nil {
			return Entry{}, err
		}
		hash := sha256Hex(data)
		if err := s.writeChunk(hash, data); err != nil {
			return Entry{}, err
		}
		obj.Chunks = append(obj.Chunks, ChunkRef{Hash: hash, Size: int64(len(data))})
		obj.Size += int64(len(data))
	}
	obj.Hash = hex.EncodeToString(whole.Sum(nil))
	if err := s.writeFileObject(obj); err != nil {
		return Entry{}, err
	}
	return Entry{Type: EntryFile, Mode: storedMode(info.Mode()), Hash: obj.Hash, Size: obj.Size}, nil
}

func (s *Store) writeChunk(hash string, data []byte) error {
	path, err := objectPath(s.root, "chunks", hash, "")
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeAtomic(path, 0o600, func(w io.Writer) error {
		if _, err := io.WriteString(w, chunkMagic); err != nil {
			return err
		}
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(data)))
		if _, err := w.Write(size[:]); err != nil {
			return err
		}
		zw, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
		if err != nil {
			return err
		}
		if _, err := zw.Write(data); err != nil {
			_ = zw.Close()
			return err
		}
		return zw.Close()
	})
}

func (s *Store) readChunk(hash string) ([]byte, error) {
	path, err := objectPath(s.root, "chunks", hash, "")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	magic := make([]byte, len(chunkMagic))
	if _, err := io.ReadFull(f, magic); err != nil || string(magic) != chunkMagic {
		return nil, errors.New("localhistory: corrupt chunk header")
	}
	var size [8]byte
	if _, err := io.ReadFull(f, size[:]); err != nil {
		return nil, errors.New("localhistory: corrupt chunk size")
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("localhistory: corrupt chunk compression: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(zr, int64(binary.BigEndian.Uint64(size[:]))+1))
	closeErr := zr.Close()
	if readErr != nil || closeErr != nil || uint64(len(data)) != binary.BigEndian.Uint64(size[:]) || sha256Hex(data) != hash {
		return nil, errors.New("localhistory: chunk hash mismatch")
	}
	return data, nil
}

func (s *Store) writeFileObject(obj FileObject) error {
	path, err := objectPath(s.root, "files", obj.Hash, ".json")
	if err != nil {
		return err
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	if existing, err := os.ReadFile(path); err == nil {
		if sha256Hex(existing) == sha256Hex(data) {
			return nil
		}
		return errors.New("localhistory: file object collision")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeBytesAtomic(path, data, 0o600)
}

func (s *Store) readFileObject(hash string) (FileObject, error) {
	path, err := objectPath(s.root, "files", hash, ".json")
	if err != nil {
		return FileObject{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return FileObject{}, err
	}
	var obj FileObject
	if err := json.Unmarshal(data, &obj); err != nil || obj.Version != FormatVersion || obj.Hash != hash {
		return FileObject{}, errors.New("localhistory: corrupt file object")
	}
	whole := sha256.New()
	var size int64
	for _, ref := range obj.Chunks {
		chunk, err := s.readChunk(ref.Hash)
		if err != nil {
			return FileObject{}, err
		}
		if int64(len(chunk)) != ref.Size {
			return FileObject{}, errors.New("localhistory: chunk size mismatch")
		}
		_, _ = whole.Write(chunk)
		size += int64(len(chunk))
	}
	if size != obj.Size || hex.EncodeToString(whole.Sum(nil)) != obj.Hash {
		return FileObject{}, errors.New("localhistory: file object hash mismatch")
	}
	return obj, nil
}

// verifiedFileObject is readFileObject for retention evidence checks: the
// first use reads and hash-checks every chunk, later uses reuse that proof.
// Explicit Verify/VerifyAll and every restore still read content.
func (s *Store) verifiedFileObject(hash string) (FileObject, error) {
	s.verifiedMu.Lock()
	obj, ok := s.verified[hash]
	s.verifiedMu.Unlock()
	if ok {
		return obj, nil
	}
	obj, err := s.readFileObject(hash)
	if err != nil {
		return FileObject{}, err
	}
	s.verifiedMu.Lock()
	if s.verified == nil {
		s.verified = make(map[string]FileObject)
	}
	s.verified[hash] = obj
	s.verifiedMu.Unlock()
	return obj, nil
}

func (s *Store) snapshotEvidenceVerified(id string) bool {
	s.verifiedMu.Lock()
	defer s.verifiedMu.Unlock()
	return s.verifiedSnapshots[id]
}

func (s *Store) markSnapshotEvidenceVerified(id string) {
	s.verifiedMu.Lock()
	if s.verifiedSnapshots == nil {
		s.verifiedSnapshots = make(map[string]bool)
	}
	s.verifiedSnapshots[id] = true
	s.verifiedMu.Unlock()
}

// retainVerifiedObjects drops proofs for objects garbage collection did not
// keep.
func (s *Store) retainVerifiedObjects(keep map[string]bool) {
	s.verifiedMu.Lock()
	for hash := range s.verified {
		if !keep[hash] {
			delete(s.verified, hash)
		}
	}
	s.verifiedMu.Unlock()
}

func (s *Store) forgetVerifiedSnapshots(ids []string) {
	s.verifiedMu.Lock()
	for _, id := range ids {
		delete(s.verifiedSnapshots, id)
	}
	s.verifiedMu.Unlock()
}

func (s *Store) materializeFile(hash, path string) error {
	obj, err := s.readFileObject(hash)
	if err != nil {
		return err
	}
	return writeAtomic(path, 0o600, func(w io.Writer) error {
		for _, ref := range obj.Chunks {
			chunk, err := s.readChunk(ref.Hash)
			if err != nil {
				return err
			}
			if _, err := w.Write(chunk); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) readFileBytes(hash string) ([]byte, error) {
	obj, err := s.readFileObject(hash)
	if err != nil {
		return nil, err
	}
	data := make([]byte, 0, obj.Size)
	for _, ref := range obj.Chunks {
		chunk, err := s.readChunk(ref.Hash)
		if err != nil {
			return nil, err
		}
		data = append(data, chunk...)
	}
	return data, nil
}

func (s *Store) storeBytes(ctx context.Context, data []byte, mode os.FileMode) (Entry, error) {
	tmp, err := os.CreateTemp(filepath.Join(s.root, "tmp"), "merge-*")
	if err != nil {
		return Entry{}, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return Entry{}, err
	}
	if err := tmp.Close(); err != nil {
		return Entry{}, err
	}
	entry, err := s.storeRegularFile(ctx, name)
	entry.Mode = storedMode(mode)
	return entry, err
}

func storedMode(mode os.FileMode) uint32 {
	if mode.IsDir() {
		return uint32(fileio.MutationDirectoryMode(mode))
	}
	return uint32(fileio.MutationFileMode(mode))
}

func writeBytesAtomic(path string, data []byte, mode os.FileMode) error {
	return writeAtomic(path, mode, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

func writeImmutable(path string, data []byte, mode os.FileMode) error {
	if existing, err := os.ReadFile(path); err == nil {
		if string(existing) == string(data) {
			return nil
		}
		return errors.New("localhistory: immutable object collision")
	} else if !os.IsNotExist(err) {
		return err
	}
	return writeBytesAtomic(path, data, mode)
}

func writeAtomic(path string, mode os.FileMode, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".crude-history-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if err := write(tmp); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := fileio.CommitAtomicFile(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func acquireInstanceLock(root string) (*flock.Flock, error) {
	instanceLock := flock.New(filepath.Join(root, "instance.lock"))
	locked, err := instanceLock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("localhistory: acquire instance lock: %w", err)
	}
	if !locked {
		return nil, errors.New("localhistory: workspace history is already open in another process")
	}
	return instanceLock, nil
}

// LockDataUpdate holds the same instance lock as an open history store.
// A schema change and manifest verification must exclude capture and pruning.
func LockDataUpdate(path string) (func() error, error) {
	l, err := acquireInstanceLock(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	return l.Unlock, nil
}
