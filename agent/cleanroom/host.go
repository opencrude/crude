package cleanroom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/agent/harness"
	"crude/agent/provider"
)

// GuestVsockPort is the guest's vsock port of the model relay.
const GuestVsockPort = 47011

// GuestRelayPort is the guest's loopback port of the model relay.
const GuestRelayPort = 47011

// modelSeparator joins an account and a model in the model option of Crude's
// ACP agent (agent/acpserver): accountID::model.
const modelSeparator = "::"

// Grant is what one start of a clean room may use: its accounts, and the
// base address of each one for Crude in the clean room.
type Grant struct {
	// Accounts lists the saved accounts; the first is the main agent's.
	Accounts []string
	// Bases maps each account to its relay address in the guest.
	Bases map[string]string
}

// GuestConfigFunc builds Crude's configuration for a clean room: the host's
// configuration with only the granted accounts, each without credentials and
// pointed at the model relay.
type GuestConfigFunc func(grant Grant) ([]byte, error)

// ModelsFunc lists the models of a saved account.
type ModelsFunc func(ctx context.Context, accountID string) ([]provider.ModelInfo, error)

// Host is the trampoline: the host's authority over every clean room. It
// implements harness.CleanRooms.
type Host struct {
	// Dir holds one folder per clean room and the staged guest programs.
	Dir         string
	Runtime     Runtime
	Pins        Pins
	Connection  ConnectionFunc
	GuestConfig GuestConfigFunc
	// AccountModels lists the models of a saved account.
	AccountModels ModelsFunc
	Guest         *GuestPrograms
	// Labels names an account in model lists. Nil uses the account id.
	Labels func(accountID string) string
	// StopTimeout bounds a machine stop when the last agent of a room ends.
	StopTimeout time.Duration

	mu    sync.Mutex
	rooms map[string]*liveRoom
}

var _ harness.CleanRooms = (*Host)(nil)

// liveRoom is a clean room whose virtual machine runs for at least one
// agent process.
type liveRoom struct {
	start sync.Mutex // serializes start and stop of this room

	id, name, dir string
	agents        int
	audit         *Audit
	listener      net.Listener
	models        *ModelRelay
	grant         Grant
	processes     map[*Process]bool
}

// networkFile records, in a room's folder, the network policy that its
// virtual machine was made with.
const networkFile = "network"

// networkOf is the policy and allowed hosts of an address, as one line.
func networkOf(address provider.CleanRoomAddress) string {
	line := address.NetworkPolicy()
	if len(address.Allow) > 0 {
		hosts := slices.Clone(address.Allow)
		slices.Sort(hosts)
		line += " " + strings.Join(hosts, ",")
	}
	return line
}

// ErrNetworkChanged is the error of a start whose network policy is not the
// one that the clean room was made with.
var ErrNetworkChanged = errors.New("the clean room was made with another network setting. Discard the clean room to use the new setting, or select the setting that it was made with")

// sameNetwork reports whether the room's machine was made with the
// address's network setting. A room made before the record existed matches.
func (h *Host) sameNetwork(room *liveRoom, address provider.CleanRoomAddress) bool {
	recorded, err := os.ReadFile(filepath.Join(room.dir, networkFile))
	if err != nil {
		return true
	}
	return strings.TrimSpace(string(recorded)) == networkOf(address)
}

// grantMore gives a running room's clean room the use of the address's
// accounts that it does not have, and writes the configuration again for
// the next agent process.
func (h *Host) grantMore(room *liveRoom, address provider.CleanRoomAddress) error {
	grants, err := room.models.Grant(address.Accounts)
	if err != nil {
		return err
	}
	grant := Grant{Accounts: slices.Clone(address.Accounts), Bases: map[string]string{}}
	for _, id := range room.grant.Accounts {
		if !slices.Contains(grant.Accounts, id) {
			grant.Accounts = append(grant.Accounts, id)
		}
	}
	for id, token := range grants {
		grant.Bases[id] = GuestBase(GuestRelayPort, token)
	}
	if err := h.writeConfig(room, grant); err != nil {
		return err
	}
	room.grant = grant
	return nil
}

// RoomID identifies the clean room of a workspace folder. A folder has one
// clean room, whatever account its agents use.
func RoomID(workspace string) string {
	folder := filepath.Clean(workspace)
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = resolved
	}
	sum := sha256.Sum256([]byte(folder))
	return hex.EncodeToString(sum[:8])
}

// MachineName is the runtime's name for a room's virtual machine.
func MachineName(id string) string { return "crude-" + id }

func (h *Host) roomDir(id string) string { return filepath.Join(h.Dir, "rooms", id) }

// AuditPath is the audit log of a workspace folder's clean room.
func (h *Host) AuditPath(workspace string) string {
	return filepath.Join(h.roomDir(RoomID(workspace)), "audit.jsonl")
}

func (h *Host) room(id string) *liveRoom {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms == nil {
		h.rooms = make(map[string]*liveRoom)
	}
	room, ok := h.rooms[id]
	if !ok {
		room = &liveRoom{id: id, name: MachineName(id), dir: h.roomDir(id), processes: map[*Process]bool{}}
		h.rooms[id] = room
	}
	return room
}

// Start implements harness.CleanRooms.
func (h *Host) Start(ctx context.Context, request harness.CleanRoom, progress func(string)) (*harness.Transport, error) {
	workspace := request.Workspace
	if !filepath.IsAbs(workspace) {
		return nil, errors.New("the clean room needs the workspace folder")
	}
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("the workspace folder %s is not available", workspace)
	}
	if len(request.Address.Accounts) == 0 {
		return nil, errors.New("the clean room names no account")
	}
	if err := h.Runtime.Ready(ctx, progress); err != nil {
		return nil, err
	}
	room := h.room(RoomID(workspace))
	room.start.Lock()
	defer room.start.Unlock()
	if err := h.prepare(ctx, room, workspace, request.Address, progress); err != nil {
		return nil, err
	}
	process, err := h.Runtime.Exec(ctx, room.name, "", []string{GuestProgram, GuestHelperFlag, GuestServe}, true)
	if err != nil {
		h.releaseLocked(room)
		return nil, fmt.Errorf("start Crude in the clean room: %w", err)
	}
	room.processes[process] = true
	relay := NewRelay(room.audit, process.Stdin, process.Stdout)
	var once sync.Once
	var waitErr error
	wait := func() error {
		once.Do(func() {
			_ = relay.Close()
			waitErr = process.Wait()
			room.start.Lock()
			delete(room.processes, process)
			h.releaseLocked(room)
			room.start.Unlock()
		})
		return waitErr
	}
	return &harness.Transport{
		In: relay.HostIn(), Out: relay.HostOut(), Stderr: process.Stderr,
		Stop:     process.Stop,
		Wait:     wait,
		Root:     GuestWorkspace,
		Name:     "The clean room",
		Refusals: relay.Refusals(),
	}, nil
}

// prepare makes the room's virtual machine run and its relay listen. The
// caller holds room.start.
func (h *Host) prepare(ctx context.Context, room *liveRoom, workspace string, address provider.CleanRoomAddress, progress func(string)) (err error) {
	if room.agents > 0 {
		if !h.sameNetwork(room, address) {
			return ErrNetworkChanged
		}
		if err := h.grantMore(room, address); err != nil {
			return err
		}
		room.agents++
		return nil
	}
	if err := os.MkdirAll(filepath.Join(room.dir, "config"), 0o700); err != nil {
		return err
	}
	audit, err := OpenAudit(filepath.Join(room.dir, "audit.jsonl"))
	if err != nil {
		return fmt.Errorf("open the clean room's audit log: %w", err)
	}
	defer func() {
		if err != nil {
			_ = audit.Close()
		}
	}()
	program, err := h.Guest.Folder(ctx, progress)
	if err != nil {
		return err
	}
	listener, socket, err := listenRelay(room.dir, room.id)
	if err != nil {
		return fmt.Errorf("open the clean room's model relay: %w", err)
	}
	defer func() {
		if err != nil {
			_ = listener.Close()
		}
	}()
	models, grants, err := NewModelRelay(audit, h.Connection, address.Accounts)
	if err != nil {
		return err
	}
	grant := Grant{Accounts: slices.Clone(address.Accounts), Bases: map[string]string{}}
	for id, token := range grants {
		grant.Bases[id] = GuestBase(GuestRelayPort, token)
	}
	if err := h.writeConfig(room, grant); err != nil {
		return err
	}
	state, err := h.Runtime.State(ctx, room.name)
	if err != nil {
		return err
	}
	if state != MachineMissing && !h.sameNetwork(room, address) {
		return ErrNetworkChanged
	}
	switch state {
	case MachineMissing:
		spec := h.machineSpec(room, workspace, program, socket, address)
		if err := h.Runtime.Create(ctx, spec, progress); err != nil {
			return err
		}
		if err := writeReplacing(filepath.Join(room.dir, networkFile), []byte(networkOf(address)+"\n"), 0o600); err != nil {
			return err
		}
		_ = audit.Record(AuditRecord{Direction: Lifecycle, Kind: "create", Decision: Allowed, Reason: "network " + address.NetworkPolicy()})
	case MachineStopped:
		if progress != nil {
			progress("Starting the clean room's virtual machine…")
		}
		if err := h.Runtime.Start(ctx, room.name); err != nil {
			return err
		}
		_ = audit.Record(AuditRecord{Direction: Lifecycle, Kind: "start", Decision: Allowed})
	}
	go models.Serve(listener)
	room.audit, room.listener, room.models, room.grant = audit, listener, models, grant
	room.agents = 1
	return nil
}

// machineSpec describes a room's new virtual machine. The project, the guest
// program and the room's configuration enter through read-only mounts.
func (h *Host) machineSpec(room *liveRoom, workspace, program, socket string, address provider.CleanRoomAddress) MachineSpec {
	return MachineSpec{
		Name:     room.name,
		Image:    h.Pins.Image,
		CPUs:     h.Pins.CPUs,
		Memory:   h.Pins.Memory,
		RootDisk: h.Pins.RootDisk,
		Mounts: []Mount{
			{Host: program, Guest: GuestBin},
			{Host: filepath.Join(room.dir, "config"), Guest: GuestConfig},
			{Host: workspace, Guest: GuestSource},
		},
		Vsock:   []VsockRoute{{Host: socket, Port: GuestVsockPort}},
		Network: address.NetworkPolicy(),
		Allow:   slices.Clone(address.Allow),
		Labels:  map[string]string{"crude.clean-room": room.id},
	}
}

// writeConfig writes the room description and Crude's configuration for the
// guest. A start always writes them again: the host decides each time which
// accounts the clean room may use.
func (h *Host) writeConfig(room *liveRoom, grant Grant) error {
	config, err := h.GuestConfig(grant)
	if err != nil {
		return fmt.Errorf("prepare the clean room's configuration: %w", err)
	}
	description, err := json.Marshal(RoomFile{Version: RoomVersion, RelayPort: GuestRelayPort, VsockPort: GuestVsockPort})
	if err != nil {
		return err
	}
	dir := filepath.Join(room.dir, "config")
	if err := writeReplacing(filepath.Join(dir, GuestConfigFile), config, 0o600); err != nil {
		return err
	}
	return writeReplacing(filepath.Join(dir, RoomFileName), description, 0o600)
}

// releaseLocked ends one agent's use of a room. The last one stops the
// virtual machine, which keeps its disk, and closes the relay. The caller
// holds room.start.
func (h *Host) releaseLocked(room *liveRoom) {
	if room.agents == 0 {
		return
	}
	room.agents--
	if room.agents > 0 {
		return
	}
	timeout := h.StopTimeout
	if timeout <= 0 {
		timeout = stopTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	stopErr := h.Runtime.Stop(ctx, room.name)
	record := AuditRecord{Direction: Lifecycle, Kind: "stop", Decision: Allowed}
	if stopErr != nil {
		record.Reason = stopErr.Error()
	}
	_ = room.audit.Record(record)
	if room.models != nil {
		_ = room.models.Close()
	}
	if room.listener != nil {
		_ = room.listener.Close()
	}
	_ = room.audit.Close()
	room.audit, room.listener, room.models = nil, nil, nil
}

// Models implements harness.CleanRooms: the models of the room's accounts,
// named as Crude in the clean room names them.
func (h *Host) Models(ctx context.Context, address provider.CleanRoomAddress) ([]provider.ModelInfo, error) {
	var out []provider.ModelInfo
	var errs []error
	for _, id := range address.Accounts {
		listed, err := h.AccountModels(ctx, id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		label := id
		if h.Labels != nil {
			label = h.Labels(id)
		}
		for _, model := range listed {
			name := model.Name
			if name == "" {
				name = model.ID
			}
			if len(address.Accounts) > 1 {
				name = label + " · " + name
			}
			entry := model
			entry.ID, entry.Name = id+modelSeparator+model.ID, name
			out = append(out, entry)
		}
	}
	if len(out) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// RoomState reports a workspace folder's clean room: whether its machine
// exists and runs. It never installs the runtime.
func (h *Host) RoomState(ctx context.Context, workspace string) (MachineState, error) {
	if err := h.Runtime.Check(); err != nil {
		return MachineMissing, err
	}
	if !h.Runtime.Installed() {
		return MachineMissing, nil
	}
	if err := h.Runtime.Ready(ctx, nil); err != nil {
		return MachineMissing, err
	}
	return h.Runtime.State(ctx, MachineName(RoomID(workspace)))
}

// Changes asks the clean room of a workspace folder for its changes. The
// answer is untrusted: Validate checks every entry.
func (h *Host) Changes(ctx context.Context, workspace string) (ChangeSet, error) {
	if !h.Runtime.Installed() {
		return ChangeSet{}, ErrNoRoom
	}
	if err := h.Runtime.Ready(ctx, nil); err != nil {
		return ChangeSet{}, err
	}
	id := RoomID(workspace)
	room := h.room(id)
	room.start.Lock()
	defer room.start.Unlock()
	state, err := h.Runtime.State(ctx, room.name)
	if err != nil {
		return ChangeSet{}, err
	}
	if state == MachineMissing {
		return ChangeSet{}, ErrNoRoom
	}
	if state == MachineStopped {
		// A review of a stopped clean room starts its machine for the
		// question and stops it again when no agent uses it.
		if err := h.Runtime.Start(ctx, room.name); err != nil {
			return ChangeSet{}, err
		}
		defer func() {
			if room.agents == 0 {
				stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
				defer cancel()
				_ = h.Runtime.Stop(stopCtx, room.name)
			}
		}()
	}
	process, err := h.Runtime.Exec(ctx, room.name, "", []string{GuestProgram, GuestHelperFlag, GuestChanges}, false)
	if err != nil {
		return ChangeSet{}, fmt.Errorf("ask the clean room for its changes: %w", err)
	}
	stderr := &limitedBuffer{limit: 64 << 10}
	go func() { _, _ = io.Copy(stderr, process.Stderr) }()
	data, readErr := io.ReadAll(io.LimitReader(process.Stdout, MaxChangeSetBytes+1))
	if int64(len(data)) > MaxChangeSetBytes {
		_ = process.Stop()
		_ = process.Wait()
		return ChangeSet{}, fmt.Errorf("the clean room's changes are larger than %d MiB", MaxChangeSetBytes>>20)
	}
	if err := process.Wait(); err != nil {
		detail := lastLines(stderr.String(), 4)
		if detail == "" {
			detail = err.Error()
		}
		return ChangeSet{}, fmt.Errorf("the clean room could not list its changes: %s", detail)
	}
	if readErr != nil {
		return ChangeSet{}, readErr
	}
	var set ChangeSet
	if err := json.Unmarshal(data, &set); err != nil {
		return ChangeSet{}, fmt.Errorf("read the clean room's changes: %w", err)
	}
	if err := set.Validate(); err != nil {
		return ChangeSet{}, err
	}
	return set, nil
}

// ErrNoRoom reports a workspace folder that has no clean room.
var ErrNoRoom = errors.New("this folder has no clean room")

// Discard stops every agent of a workspace folder's clean room and deletes
// its virtual machine with its disk. The audit log stays.
func (h *Host) Discard(ctx context.Context, workspace string) error {
	if !h.Runtime.Installed() {
		return ErrNoRoom
	}
	if err := h.Runtime.Ready(ctx, nil); err != nil {
		return err
	}
	id := RoomID(workspace)
	room := h.room(id)
	room.start.Lock()
	processes := make([]*Process, 0, len(room.processes))
	for process := range room.processes {
		processes = append(processes, process)
	}
	room.start.Unlock()
	for _, process := range processes {
		_ = process.Stop()
	}
	room.start.Lock()
	defer room.start.Unlock()
	state, err := h.Runtime.State(ctx, room.name)
	if err != nil {
		return err
	}
	if state != MachineMissing {
		if err := h.Runtime.Remove(ctx, room.name); err != nil {
			return err
		}
	}
	audit, err := OpenAudit(filepath.Join(room.dir, "audit.jsonl"))
	if err == nil {
		_ = audit.Record(AuditRecord{Direction: Lifecycle, Kind: "discard", Decision: Allowed})
		_ = audit.Close()
	}
	_ = os.Remove(filepath.Join(room.dir, networkFile))
	return os.RemoveAll(filepath.Join(room.dir, "config"))
}

// RoomNetwork returns the network policy that a workspace folder's clean
// room was made with, or "" when no record exists.
func (h *Host) RoomNetwork(workspace string) string {
	recorded, err := os.ReadFile(filepath.Join(h.roomDir(RoomID(workspace)), networkFile))
	if err != nil {
		return ""
	}
	policy, _, _ := strings.Cut(strings.TrimSpace(string(recorded)), " ")
	return policy
}

// Validate checks a change set from the guest: version, paths, kinds,
// digests and sizes. The first problem refuses the whole set.
func (s ChangeSet) Validate() error {
	if s.Version != RoomVersion {
		return fmt.Errorf("the clean room's changes have version %d; this Crude reads version %d", s.Version, RoomVersion)
	}
	seen := make(map[string]bool, len(s.Changes))
	for _, change := range s.Changes {
		if err := ValidPath(change.Path); err != nil {
			return fmt.Errorf("the clean room listed a change Crude cannot accept: %w", err)
		}
		key := strings.ToLower(change.Path)
		if seen[key] {
			return fmt.Errorf("the clean room listed %s two times", change.Path)
		}
		seen[key] = true
		switch change.Kind {
		case ChangeAdd:
			if change.Base != "" {
				return fmt.Errorf("the clean room listed a new file %s with an earlier version", change.Path)
			}
		case ChangeModify, ChangeDelete:
			if !validDigest(change.Base) {
				return fmt.Errorf("the clean room listed %s without a valid digest of its earlier bytes", change.Path)
			}
		default:
			return fmt.Errorf("the clean room listed %s with an unknown kind of change", change.Path)
		}
		if change.Kind == ChangeDelete && len(change.Data) > 0 {
			return fmt.Errorf("the clean room listed a removed file %s with content", change.Path)
		}
		if len(change.Data) > MaxChangeFileBytes {
			return fmt.Errorf("the clean room listed %s with more than %d MiB", change.Path, MaxChangeFileBytes>>20)
		}
	}
	return nil
}

func validDigest(sum string) bool {
	if len(sum) != 64 {
		return false
	}
	_, err := hex.DecodeString(sum)
	return err == nil
}

var defaultHost struct {
	sync.RWMutex
	host *Host
}

// SetDefault installs the core's clean room host, for the workspace's clean
// room commands.
func SetDefault(host *Host) {
	defaultHost.Lock()
	defaultHost.host = host
	defaultHost.Unlock()
}

// Default returns the core's clean room host, or nil outside a core.
func Default() *Host {
	defaultHost.RLock()
	defer defaultHost.RUnlock()
	return defaultHost.host
}

// Backup keeps a copy of host files before changes come back over them,
// when the workspace keeps no Local History. It returns the copy's folder.
func (h *Host) Backup(workspace string, files map[string][]byte) (string, error) {
	dir := filepath.Join(h.roomDir(RoomID(workspace)), "backups", time.Now().UTC().Format("20060102T150405.000000000Z"))
	for name, content := range files {
		if err := ValidPath(name); err != nil {
			return "", err
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, content, 0o600); err != nil {
			return "", err
		}
	}
	return dir, nil
}
