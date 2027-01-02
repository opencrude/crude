package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/agent/harness"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
	"crude/agent/tools"
	"crude/types/toolresult"
)

// HistoryDigest identifies what a read of another agent's session holds. An
// import saves only the session that the person previewed: the digest of the
// preview must match the digest of the session that is saved.
func HistoryDigest(record *sessionimport.Session) string {
	data, err := json.Marshal(record)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ErrHistoryChanged reports that the source session changed after the
// person previewed it.
var ErrHistoryChanged = errors.New("the session changed since its preview; review it again before you import it")

// HistoryImported reports a source session that Crude already holds.
type HistoryImported struct {
	// Session is the Crude session that holds the source session.
	Session string
	// Changed reports that the source has changed since that import.
	Changed bool
}

func (e *HistoryImported) Error() string {
	if e.Changed {
		return "this session is already in Crude, and it has changed since then; import it again as a new session to keep both"
	}
	return "this session is already in Crude"
}

// importLedger records which source sessions are in which Crude sessions, in
// the sessions folder. A pending entry names the Crude session that an
// import is writing, so that a retry after a crash finishes or redoes that
// import instead of making a second one.
type importLedger struct {
	Entries map[string]importLedgerEntry `json:"entries"`
}

// importStamp is only a listing hint. Saving still verifies the full record.
type importStamp struct {
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Updated  time.Time `json:"updated"`
}

func stampOf(e sessionimport.Entry) *importStamp {
	if e.Store == "" {
		return nil
	}
	modified := e.Modified
	if e.Size == 0 {
		modified = e.Updated // a session in a database has only its own time
	}
	return &importStamp{Size: e.Size, Modified: modified.UTC(), Updated: e.Updated.UTC()}
}

type importLedgerEntry struct {
	Stamp   *importStamp `json:"stamp,omitempty"`
	Session string       `json:"session"`
	Digest  string       `json:"digest"`
	Pending bool         `json:"pending,omitempty"`
	At      int64        `json:"at"`
}

const (
	importLedgerName = "imports.json"
	importLockName   = "imports.lock"
	importStaging    = ".importing"
)

// importMu orders the imports of this process; the lock file orders them
// across processes that share a sessions folder.
var importMu sync.Mutex

// lockImports takes the sessions folder's import lock. A lock that is older
// than staleImportLock is left over by a process that ended during an import.
func lockImports(ctx context.Context, dir string) (func(), error) {
	importMu.Lock()
	path := filepath.Join(dir, importLockName)
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(file, "%d\n", os.Getpid())
			_ = file.Close()
			return func() { _ = os.Remove(path); importMu.Unlock() }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			importMu.Unlock()
			return nil, err
		}
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > staleImportLock {
			_ = os.Remove(path)
			continue
		}
		select {
		case <-ctx.Done():
			importMu.Unlock()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

const staleImportLock = 10 * time.Minute

func readImportLedger(dir string) (importLedger, error) {
	ledger := importLedger{Entries: map[string]importLedgerEntry{}}
	data, err := os.ReadFile(filepath.Join(dir, importLedgerName))
	if errors.Is(err, os.ErrNotExist) {
		return ledger, nil
	}
	if err != nil {
		return ledger, err
	}
	if err := json.Unmarshal(data, &ledger); err != nil {
		return ledger, fmt.Errorf("the record of imported sessions is damaged: %w", err)
	}
	if ledger.Entries == nil {
		ledger.Entries = map[string]importLedgerEntry{}
	}
	return ledger, nil
}

func writeImportLedger(dir string, ledger importLedger) error {
	data, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, importLedgerName+".*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, importLedgerName))
}

func importKey(source, id string) string { return source + "\x00" + id }

func sessionSaved(dir, id string) bool {
	_, err := os.Stat(filepath.Join(dir, id+".db"))
	return err == nil
}

// FindImportedHistory returns the Crude session in dir that holds a source
// session, with the digest that it was imported with.
func FindImportedHistory(dir, source, id string) (crudeSession, digest string, ok bool) {
	ledger, err := readImportLedger(dir)
	if err != nil {
		return "", "", false
	}
	entry, found := ledger.Entries[importKey(source, id)]
	if !found || entry.Pending || !sessionSaved(dir, entry.Session) {
		return "", "", false
	}
	return entry.Session, entry.Digest, true
}

func storeImportKey(source, id, store string) string { return importKey(source, id) + "\x00" + store }

// MarkImportedHistory annotates only exact source, ID and store matches in
// this workspace. The shared index never stores workspace session IDs.
func MarkImportedHistory(dir string, entries []sessionimport.Entry) {
	ledger, err := readImportLedger(dir)
	if err != nil {
		return
	}
	for n := range entries {
		e := &entries[n]
		e.Imported = ""
		if old, ok := ledger.Entries[storeImportKey(e.Source, e.ID, e.Store)]; ok && !old.Pending && sessionSaved(dir, old.Session) && (old.Stamp == nil || *old.Stamp == *stampOf(*e) || harness.Default().Bindings.OwnsOriginal(old.Session)) {
			e.Imported = old.Session
		}
	}
}

// WithoutOwnHistory removes the sessions that a chat of Crude in dir already
// shows: Crude ran them in the agent program, and the program saved them too.
func WithoutOwnHistory(dir string, entries []sessionimport.Entry) []sessionimport.Entry {
	started := harness.Default().Bindings.Started()
	return slices.DeleteFunc(entries, func(e sessionimport.Entry) bool {
		owner := started[e.ID]
		return e.Imported == "" && owner != "" && sessionSaved(dir, owner)
	})
}

// ForgetImportedHistory removes a deleted Crude session from the record of
// imports, so that its source session can be imported again.
func ForgetImportedHistory(dir, crudeSession string) error {
	unlock, err := lockImports(context.Background(), dir)
	if err != nil {
		return err
	}
	defer unlock()
	ledger, err := readImportLedger(dir)
	if err != nil {
		return err
	}
	changed := false
	for key, entry := range ledger.Entries {
		if entry.Session == crudeSession {
			delete(ledger.Entries, key)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeImportLedger(dir, ledger)
}

// ImportHistory saves a session that another agent keeps as a new Crude
// session in dir, and returns its id. digest is the HistoryDigest of the
// preview that the person confirmed; the import fails with ErrHistoryChanged
// when the session differs from it. A source session that is already in
// Crude is not imported twice: the import returns *HistoryImported, unless
// again is set, which keeps the earlier import and adds a new one.
//
// The new session is written in a staging folder and moved into dir only
// when it is complete, so a cancelled or failed import leaves nothing
// behind, and the import record is updated under a lock, so two imports of
// the same session at once make one Crude session.
func ImportHistory(ctx context.Context, cfg *Config, home, dir, workDir string, record *sessionimport.Session, digest string, again bool) (string, error) {
	return importHistory(ctx, cfg, home, dir, workDir, record, digest, again, sessionimport.Entry{})
}

// SaveOpenedHistory uses the same durable staging and duplicate check as a
// reviewed import. The store distinguishes equal IDs in different homes.
func SaveOpenedHistory(ctx context.Context, cfg *Config, home, dir, workDir string, record *sessionimport.Session, opened sessionimport.Entry) (string, bool, error) {
	if opened.Store == "" || record == nil || opened.Source != record.Source || opened.ID != record.ID {
		return "", false, sessionimport.ErrSourceChanged
	}
	id, err := importHistory(ctx, cfg, home, dir, workDir, record, "", false, opened)
	if held, ok := errors.AsType[*HistoryImported](err); ok && !held.Changed {
		return held.Session, true, nil
	}
	return id, false, err
}

func importHistory(ctx context.Context, cfg *Config, home, dir, workDir string, record *sessionimport.Session, digest string, again bool, opened sessionimport.Entry) (string, error) {
	store := opened.Store
	if cfg == nil {
		return "", errors.New("session configuration is unavailable")
	}
	if record == nil || len(record.Messages) == 0 {
		return "", errors.New("the session has no messages")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if store != "" {
		digest = actual
	}
	if actual != digest {
		return "", ErrHistoryChanged
	}
	source, ok := sessionimport.SourceByID(record.Source)
	if !ok {
		// An agent program that replayed the session over ACP names itself.
		if record.SourceName == "" {
			return "", fmt.Errorf("unknown source %q", record.Source)
		}
		source = sessionimport.Source{ID: record.Source, Name: record.SourceName}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	unlock, err := lockImports(ctx, dir)
	if err != nil {
		return "", err
	}
	defer unlock()
	ledger, err := readImportLedger(dir)
	if err != nil {
		return "", err
	}
	key := importKey(record.Source, record.ID)
	if store != "" {
		scoped := storeImportKey(record.Source, record.ID, store)
		// Only bind an older unscoped import if the complete record, including
		// source file paths, agrees. Never match a different home by ID alone.
		if old, ok := ledger.Entries[key]; ok && old.Digest == digest && sessionSaved(dir, old.Session) {
			if _, found := ledger.Entries[scoped]; !found {
				old.Pending = false
				old.Stamp = stampOf(opened)
				ledger.Entries[scoped] = old
				if err := writeImportLedger(dir, ledger); err != nil {
					return "", err
				}
			}
		}
		key = scoped
	} else if !again {
		for k, old := range ledger.Entries {
			if strings.HasPrefix(k, key+"\x00") && old.Digest == digest && !old.Pending && sessionSaved(dir, old.Session) {
				return "", &HistoryImported{Session: old.Session}
			}
		}
	}

	if entry, found := ledger.Entries[key]; found && sessionSaved(dir, entry.Session) {
		if entry.Pending {
			// The import was moved into place but not recorded.
			entry.Pending = false
			ledger.Entries[key] = entry
			if err := writeImportLedger(dir, ledger); err != nil {
				return "", err
			}
		}
		if store != "" {
			// Keep the duplicate check and the decision to save a new revision
			// under the same lock. Concurrent saves of that revision reuse it.
			if entry.Digest == digest {
				stamp := stampOf(opened)
				if entry.Stamp == nil || *entry.Stamp != *stamp {
					entry.Stamp = stamp
					ledger.Entries[key] = entry
					if err := writeImportLedger(dir, ledger); err != nil {
						return "", err
					}
				}
				return "", &HistoryImported{Session: entry.Session}
			}
			if harness.Default().Bindings.OwnsOriginal(entry.Session) {
				return "", &HistoryImported{Session: entry.Session}
			}
		} else if !again {
			return "", &HistoryImported{Session: entry.Session, Changed: entry.Digest != digest}
		}
	}
	staging, err := os.MkdirTemp(filepath.Join(dir), importStaging+"-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	id, err := buildImportedSession(ctx, cfg, home, staging, workDir, source, record, digest, data)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ledger.Entries[key] = importLedgerEntry{Stamp: stampOf(opened), Session: id, Digest: digest, Pending: true, At: time.Now().UnixNano()}
	if err := writeImportLedger(dir, ledger); err != nil {
		return "", err
	}
	// The session folder goes first and the database last: a session exists
	// when its database does.
	if _, err := os.Stat(filepath.Join(staging, id)); err == nil {
		if err := os.Rename(filepath.Join(staging, id), filepath.Join(dir, id)); err != nil {
			return "", err
		}
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(filepath.Join(staging, id+".db"+suffix)); err == nil {
			if err := os.Rename(filepath.Join(staging, id+".db"+suffix), filepath.Join(dir, id+".db"+suffix)); err != nil {
				return "", err
			}
		}
	}
	if err := os.Rename(filepath.Join(staging, id+".db"), filepath.Join(dir, id+".db")); err != nil {
		_ = os.RemoveAll(filepath.Join(dir, id))
		return "", err
	}
	entry := ledger.Entries[key]
	entry.Pending = false
	ledger.Entries[key] = entry
	if err := writeImportLedger(dir, ledger); err != nil {
		return "", err
	}
	return id, nil
}

func buildImportedSession(ctx context.Context, cfg *Config, home, staging, workDir string, source sessionimport.Source, record *sessionimport.Session, digest string, data []byte) (string, error) {
	projection := projectHistory(record, false)
	if len(projection.messages) == 0 {
		return "", errors.New("the session has no messages that Crude can show")
	}
	s, err := NewWithSessionDir("", cfg, home, staging)
	if err != nil {
		return "", err
	}
	defer s.Close()
	s.SetWorkDir(workDir)
	if err := s.appendHistory(projection); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	incomplete, _ := json.Marshal(append([]string{}, record.Incomplete...))
	links := make([]sessiondb.ImportedMessage, len(projection.messages))
	for i, message := range projection.messages {
		links[i] = sessiondb.ImportedMessage{InternalID: message.InternalID, Position: i, SourceMessageID: projection.sources[i], TimeKnown: !projection.times[i].IsZero()}
	}
	err = sessiondb.SaveImported(ctx, s.db, sessiondb.ImportedSource{
		SessionID: s.SessionID(), Source: source.ID, SourceName: source.Name, SourceSessionID: record.ID,
		Title: record.Title, Workspace: record.Workspace,
		CreatedAt: unixNano(record.Created), UpdatedAt: unixNano(record.Updated), ImportedAt: time.Now().UnixNano(),
		Digest: digest, IncompleteJSON: string(incomplete),
	}, data, links)
	if err != nil {
		return "", err
	}
	if record.Title != "" {
		if err := sessiondb.UpdateFirstPrompt(s.db, s.SessionID(), record.Title); err != nil {
			return "", err
		}
	}
	return s.SessionID(), nil
}

func unixNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

// historyProjection is an imported session as transcript messages.
type historyProjection struct {
	messages []provider.ChatMessage
	// times are the source times of the messages, zero when the source did
	// not record one.
	times []time.Time
	// providers and models name what wrote each message, as the source
	// recorded it.
	providers, models []string
	// sources are the source message ids.
	sources []string
	// base is the session's start, for messages before the first known time.
	base time.Time
}

func (p *historyProjection) add(message provider.ChatMessage, at time.Time, providerName, model, sourceID string) {
	message.InternalID = newMessageID()
	p.messages = append(p.messages, message)
	p.times = append(p.times, at)
	p.providers = append(p.providers, providerName)
	p.models = append(p.models, model)
	p.sources = append(p.sources, sourceID)
}

// projectHistory turns a source session into transcript messages. Messages
// that the agent added for itself (Meta) stay in the source record only. A
// tool call gets its result right after the message that made it; a call
// whose source has no result gets one that says so, and a result whose source
// has no call gets the call, because a model's context needs both.
func projectHistory(record *sessionimport.Session, partial bool) historyProjection {
	p := historyProjection{base: record.Created}
	ids := newToolIDs()
	open := map[string]bool{}
	var openOrder []string
	closeOpen := func(at time.Time) {
		if partial {
			clear(open)
			openOrder = nil
			return
		}
		for _, id := range openOrder {
			if !open[id] {
				continue
			}
			result := provider.NewTextMessage("tool", "The source session has no result for this tool call.")
			result.ToolCallID = id
			result.Origin = provider.OriginTool
			result.ToolError = true
			result.ToolOutcome = &toolresult.Outcome{State: toolresult.Cancelled}
			p.add(result, at, "", "", "")
			open[id] = false
		}
		openOrder = nil
	}
	for _, m := range record.Messages {
		if m.Meta {
			continue
		}
		switch m.Role {
		case sessionimport.RoleUser:
			closeOpen(m.Time)
			message := historyUserMessage(m)
			if message.Content.String() == "" && len(message.Content.Parts()) == 0 {
				continue
			}
			p.add(message, m.Time, "", "", m.ID)
		case sessionimport.RoleAssistant:
			closeOpen(m.Time)
			message := provider.NewTextMessage("assistant", partsText(m.Parts, sessionimport.PartText))
			message.Origin = provider.OriginAssistant
			message.ReasoningContent = partsText(m.Parts, sessionimport.PartThinking)
			var plans []string
			for _, part := range m.Parts {
				switch part.Kind {
				case sessionimport.PartToolCall:
					id := ids.call(part.ToolID)
					message.ToolCalls = append(message.ToolCalls, historyToolCall(id, part.ToolName, part.Input, part.Diffs))
					open[id] = true
					openOrder = append(openOrder, id)
				case sessionimport.PartPlan:
					id := ids.call("")
					entries := make([]map[string]string, 0, len(part.Plan))
					for _, entry := range part.Plan {
						entries = append(entries, map[string]string{"step": entry.Step, "status": entry.Status})
					}
					input, _ := json.Marshal(map[string]any{"plan": entries})
					message.ToolCalls = append(message.ToolCalls, historyToolCall(id, "plan", input, nil))
					plans = append(plans, id)
				}
			}
			if message.Content.String() == "" && message.ReasoningContent == "" && len(message.ToolCalls) == 0 {
				continue
			}
			p.add(message, m.Time, m.Provider, m.Model, m.ID)
			for _, id := range plans {
				result := provider.NewTextMessage("tool", "The agent recorded this plan.")
				result.ToolCallID = id
				result.Origin = provider.OriginTool
				result.ToolOutcome = &toolresult.Outcome{State: toolresult.Succeeded}
				p.add(result, m.Time, "", "", m.ID)
			}
		case sessionimport.RoleTool:
			var media []provider.ContentPart
			for _, part := range m.Parts {
				if image, ok := historyMedia(part); ok {
					media = append(media, image)
				}
			}
			for i, part := range m.Parts {
				if part.Kind != sessionimport.PartToolResult {
					continue
				}
				id := ids.result(part.ToolID)
				if !open[id] {
					if partial {
						continue
					}
					// The source has the result without its call.
					call := provider.NewTextMessage("assistant", "")
					call.Origin = provider.OriginAssistant
					call.ToolCalls = []provider.ToolCall{historyToolCall(id, part.ToolName, nil, nil)}
					p.add(call, m.Time, "", "", "")
				}
				open[id] = false
				var result provider.ChatMessage
				if i == firstResult(m.Parts) && len(media) > 0 {
					parts := append([]provider.ContentPart{{Type: "text", Text: part.Text}}, media...)
					result = provider.NewMultiPartMessage("tool", parts)
				} else {
					result = provider.NewTextMessage("tool", part.Text)
				}
				result.ToolCallID = id
				result.Origin = provider.OriginTool
				result.ToolError = part.Failed
				state := toolresult.Succeeded
				if part.Failed {
					state = toolresult.Failed
				}
				result.ToolOutcome = &toolresult.Outcome{State: state}
				p.add(result, m.Time, "", "", m.ID)
			}
		}
	}
	closeOpen(record.Updated)
	for i := range p.messages {
		if p.messages[i].ToolOutcome != nil {
			outcome := *p.messages[i].ToolOutcome
			outcome.CallID = p.messages[i].InternalID
			p.messages[i].ToolOutcome = &outcome
		}
	}
	return p
}

func firstResult(parts []sessionimport.Part) int {
	for i, part := range parts {
		if part.Kind == sessionimport.PartToolResult {
			return i
		}
	}
	return -1
}

func historyUserMessage(m sessionimport.Message) provider.ChatMessage {
	var parts []provider.ContentPart
	text := partsText(m.Parts, sessionimport.PartText)
	for _, part := range m.Parts {
		if media, ok := historyMedia(part); ok {
			parts = append(parts, media)
		}
	}
	var message provider.ChatMessage
	if len(parts) == 0 {
		message = provider.NewTextMessage("user", text)
	} else {
		if text != "" {
			parts = append([]provider.ContentPart{{Type: "text", Text: text}}, parts...)
		}
		message = provider.NewMultiPartMessage("user", parts)
	}
	message.Origin = provider.OriginHuman
	return message
}

// historyMedia keeps an image, audio clip or file with its bytes. A part
// that the source names only by its location becomes a line of text, since
// Crude does not fetch it.
func historyMedia(part sessionimport.Part) (provider.ContentPart, bool) {
	switch part.Kind {
	case sessionimport.PartImage, sessionimport.PartAudio, sessionimport.PartFile:
	default:
		return provider.ContentPart{}, false
	}
	if len(part.Data) == 0 {
		where := cmpOr(part.URI, part.Name, "an attachment")
		return provider.ContentPart{Type: "text", Text: "[The source session names " + where + " without its contents.]"}, true
	}
	kind := "file"
	switch part.Kind {
	case sessionimport.PartImage:
		kind = "image"
	case sessionimport.PartAudio:
		kind = "audio"
	}
	return provider.ContentPart{Type: kind, MimeType: part.MimeType, Filename: part.Name, Data: part.Data}, true
}

func cmpOr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func partsText(parts []sessionimport.Part, kind sessionimport.PartKind) string {
	var out []string
	for _, part := range parts {
		if part.Kind == kind && part.Text != "" {
			out = append(out, part.Text)
		}
	}
	return strings.Join(out, "\n")
}

// historyToolCall is a transcript tool call of another agent. The name is
// the external tool kind that Crude shows; the agent's own tool name and its
// complete input stay in the arguments.
func historyToolCall(id, name string, input json.RawMessage, diffs []sessionimport.Diff) provider.ToolCall {
	args := map[string]any{"title": name, "kind": tools.ExternalToolKind(name), "tool": name}
	if len(input) > 0 && json.Valid(input) {
		args["input"] = json.RawMessage(input)
	}
	if len(diffs) > 0 {
		args["diffs"] = diffs
	}
	data, err := json.Marshal(args)
	if err != nil {
		data = []byte(`{}`)
	}
	call := provider.ToolCall{ID: id, Type: "function", InternalID: newMessageID()}
	call.Function.Name = tools.ExternalToolPrefix + tools.ExternalToolKind(name)
	call.Function.Arguments = string(data)
	return call
}

// toolIDs gives source tool ids the form that model APIs accept (letters,
// digits, "_" and "-") and keeps a call and its result on the same id.
type toolIDs struct {
	byCall map[string]string
	used   map[string]bool
	next   int
}

func newToolIDs() *toolIDs { return &toolIDs{byCall: map[string]string{}, used: map[string]bool{}} }

func (t *toolIDs) call(source string) string {
	if source != "" {
		if id, ok := t.byCall[source]; ok && !t.used[id+"#open"] {
			return id
		}
	}
	t.next++
	id := "imported_" + sanitizeToolID(source)
	if source == "" || t.used[id] {
		id = fmt.Sprintf("imported_%d_%s", t.next, sanitizeToolID(source))
	}
	t.used[id] = true
	if source != "" {
		t.byCall[source] = id
	}
	return id
}

func (t *toolIDs) result(source string) string {
	if id, ok := t.byCall[source]; ok {
		return id
	}
	return t.call(source)
}

func sanitizeToolID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// appendHistory records an imported session's messages in a new session's
// transcript, with the times, providers and models that the source
// recorded. A transcript row needs a time; a message whose source recorded
// none gets the time of the message before it (or of the session), only to
// keep its place, and its import link says that the time is not known.
// Imported messages name no Crude account, so they are not billed or counted
// as Crude's usage.
func (s *Session) appendHistory(p historyProjection) error {
	if !s.turnGate.TryLock() {
		return errors.New("stop the active turn before importing")
	}
	defer s.turnGate.Unlock()
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	if len(s.msgs) > 0 {
		return errors.New("only a new session can hold an imported conversation")
	}
	deltas, err := p.deltas(s.turnNumber, s.sessionID)
	if err != nil {
		return err
	}
	if _, err := s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: deltas}}); err != nil {
		return err
	}
	for i, message := range p.messages {
		s.msgs = append(s.msgs, message)
		s.msgTurns = append(s.msgTurns, deltas[i].Turn)
		s.displayMetas = append(s.displayMetas, deltas[i].Meta)
		s.createdAts = append(s.createdAts, deltas[i].CreatedAt)
	}
	s.turnNumber = deltas[len(deltas)-1].Turn
	return nil
}

// placeholderTimes gives each message without a source time the time before
// it, so that rows keep their order; the first ones take the first known time
// or base.
func placeholderTimes(times []time.Time, base time.Time) []time.Time {
	out := make([]time.Time, len(times))
	last := time.Time{}
	for _, t := range times {
		if !t.IsZero() {
			last = t
			break
		}
	}
	if last.IsZero() {
		last = base
	}
	if last.IsZero() {
		last = time.Now()
	}
	for i, t := range times {
		if !t.IsZero() {
			last = t
		}
		out[i] = last
	}
	return out
}

// importedLastMessage returns the transcript identity of the last message of
// an imported session.
func importedLastMessage(ctx context.Context, dir, id string) (string, error) {
	db, err := sessiondb.OpenReader(filepath.Join(dir, id+".db"), 1)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	links, err := sessiondb.LoadImportedMessages(ctx, db)
	if err != nil {
		return "", err
	}
	last, position := "", -1
	for _, link := range links {
		if link.Position > position {
			last, position = link.InternalID, link.Position
		}
	}
	if last == "" {
		return "", errors.New("the imported session has no messages")
	}
	return last, nil
}

// HistoryRows derives provisional display records with the same projection
// as the eventual saved transcript, without creating any session or agent.
func HistoryRows(record *sessionimport.Session, partial bool) ([]sessiondb.MessageWithMeta, error) {
	p := projectHistory(record, partial)
	deltas, err := p.deltas(1, "")
	if err != nil {
		return nil, err
	}
	rows := make([]sessiondb.MessageWithMeta, len(deltas))
	for n, d := range deltas {
		rows[n] = sessiondb.MessageWithMeta{Msg: p.messages[n], Meta: d.Meta, Turn: d.Turn, CreatedAt: d.CreatedAt}
	}
	return rows, nil
}

func (p historyProjection) deltas(initial int, id string) ([]sessiondb.ContextMessageDelta, error) {
	names := make(map[string]string)
	rawArgs := toolCallArgsIndex(p.messages)
	for _, message := range p.messages {
		for _, call := range message.ToolCalls {
			names[call.ID] = call.Function.Name
		}
	}
	times := placeholderTimes(p.times, p.base)
	turn := max(initial, 1)
	started := false
	deltas := make([]sessiondb.ContextMessageDelta, 0, len(p.messages))
	for i := range p.messages {
		message := &p.messages[i]
		var meta sessiondb.DisplayMeta
		switch message.Role {
		case "user":
			if started {
				turn++
			}
			meta.DisplayRole = "user"
		case "assistant":
			meta.DisplayRole = "assistant"
			if message.ReasoningContent != "" {
				meta.DisplayRole = "thinking"
			}
			meta.ProviderID, meta.ModelID = p.providers[i], p.models[i]
		case "tool":
			meta.ToolName = names[message.ToolCallID]
			meta.ToolStatus = persistedToolStatus(*message, "")
		default:
			return nil, errors.New("an imported message has an unknown role")
		}
		started = true
		meta = canonicalizeDisplayMeta(*message, meta, rawArgs[toolResultKey(*message)], i, times[i])
		deltas = append(deltas, contextDelta(*message, meta, turn, times[i], id))
	}

	return deltas, nil
}
