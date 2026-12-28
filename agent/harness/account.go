package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/network"
)

// launch says which agent program an account needs and how it starts.
type launch struct {
	address provider.AgentAddress
	setup   provider.AgentSetup
	// route is how the workspace reaches the network, and proxy its choice
	// when the program was asked for.
	route *network.Route
	proxy network.Proxy
	// toolsIn is the folder for the private folders of programs that read their
	// tool servers from a file.
	toolsIn string
	// key names the running program: accounts with the same key share it. An
	// account whose key, model or proxy changes gets a new program.
	key string
}

// accountsDir is the folder for the files of agents that use the models of a
// Crude account.
func (in *Installer) accountsDir() string {
	if in.Dir == "" {
		return filepath.Join(os.TempDir(), "crude-agent-accounts")
	}
	return filepath.Join(filepath.Dir(in.Dir), "accounts")
}

// launchOf returns how the agent program of an account starts for a model.
func (p *Pool) launchOf(account *provider.Provider, model string) (launch, error) {
	address, err := account.AgentAddress()
	if err != nil {
		return launch{}, err
	}
	if model == DefaultModel {
		model = ""
	}
	setup, err := account.AgentSetup(model, p.Installer.accountsDir())
	if err != nil {
		return launch{}, err
	}
	want := launch{address: address, setup: setup, toolsIn: p.Installer.accountsDir(), key: address.String()}.via(account.Route())
	if address.Account != "" {
		digest := sha256.New()
		for _, part := range slices.Concat(setup.Args, setup.Env, []string{setup.Dir}) {
			_, _ = fmt.Fprintf(digest, "%d:%s;", len(part), part)
		}
		want.key += "#" + hex.EncodeToString(digest.Sum(nil)[:12])
	}
	return want, nil
}

// via starts the program for a workspace. The program uses an account, so it
// follows the proxy also when other programs do not. Workspaces with different
// proxies never share a running program.
func (l launch) via(route *network.Route) launch {
	l.route, l.proxy = route, route.Proxy()
	l.proxy.DirectPrograms = false
	if l.proxy.Mode != network.ProxyModeEnvironment {
		digest := sha256.Sum256([]byte(strings.Join(l.proxy.Environ(nil), "\n")))
		l.key += "#proxy-" + hex.EncodeToString(digest[:12])
	}
	return l
}

// forSession gives a program that reads its tool servers from a file to one
// session only.
func (l launch) forSession(session, agent string) launch {
	if l.setup.ToolFile != nil {
		l.key += "#" + session + "#" + agent
	}
	return l
}

// launchOwn returns how the agent program of an account starts for its own
// history, which needs no model.
func (p *Pool) launchOwn(account *provider.Provider) (launch, error) {
	address, err := account.AgentAddress()
	if err != nil {
		return launch{}, err
	}
	address.Account = ""
	setup, err := provider.OwnAgentSetup(address)
	if err != nil {
		return launch{}, err
	}
	return launch{address: address, setup: setup, key: address.String()}.via(account.Route()), nil
}

// sessionHolders knows which running program holds each agent session. An
// account whose key or model changed gets a new program; the session must
// leave the one before, or that program would later continue an old state.
type sessionHolders struct {
	mu   sync.Mutex
	held map[string]*process
}

// take gives an agent session to proc. It closes the session in the program
// that held it before.
func (h *sessionHolders) take(ctx context.Context, agent string, id acp.SessionId, proc *process) {
	key := agent + "\x00" + string(id)
	h.mu.Lock()
	before := h.held[key]
	for other, holder := range h.held {
		if !holder.alive() {
			delete(h.held, other)
		}
	}
	if h.held == nil {
		h.held = make(map[string]*process)
	}
	h.held[key] = proc
	h.mu.Unlock()
	if before == nil || before == proc || !before.alive() {
		return
	}
	if before.init.AgentCapabilities.SessionCapabilities.Close != nil {
		ctx, cancel := context.WithTimeout(ctx, cancelGrace)
		defer cancel()
		_, _ = before.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: id})
	}
	before.client.forget(id)
}

// prepare adds the setup to the command of the agent program and writes the
// files that it reads.
func (l launch) prepare(command *Command) error {
	command.Args = append(command.Args, l.setup.Args...)
	command.Env = append(command.Env, l.setup.Env...)
	command.Proxy = l.proxy
	command.Unset, command.OwnReads, command.NoPictures = l.setup.Unset, l.setup.OwnReads, l.setup.NoPictures
	if file := l.setup.ToolFile; file != nil && l.toolsIn != "" {
		if err := os.MkdirAll(l.toolsIn, 0o700); err != nil {
			return err
		}
		dir, err := os.MkdirTemp(l.toolsIn, toolDirPrefix)
		if err != nil {
			return err
		}
		command.ToolFile, command.ToolDir = file, dir
		command.Env = append(command.Env, file.Env+"="+filepath.Join(dir, toolFileName))
		for _, name := range file.Private {
			command.Env = append(command.Env, name+"="+filepath.Join(dir, strings.ToLower(name)))
		}
		if err := writeFileAtomic(filepath.Join(dir, toolFileName), []byte("{}"), 0o600); err != nil {
			return err
		}
	}
	if l.setup.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(l.setup.Dir, 0o700); err != nil {
		return err
	}
	for name, data := range l.setup.Files {
		path := filepath.Join(l.setup.Dir, name)
		if _, err := os.Stat(path); err == nil {
			// The folder is named after the content. The agent can have
			// written its own changes to the file since.
			continue
		}
		if err := writeFileAtomic(path, data, 0o600); err != nil {
			return err
		}
	}
	if l.setup.Home != nil {
		return shareHome(*l.setup.Home, l.setup.Dir)
	}
	return nil
}

// agentEnviron is the environment of an agent program: Crude's own without
// the names in unset, and then added, whose values win.
func agentEnviron(environ, unset, added []string) []string {
	same := func(a, b string) bool {
		return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
	}
	out := make([]string, 0, len(environ)+len(added))
	for _, pair := range environ {
		name, _, _ := strings.Cut(pair, "=")
		if name != "" && slices.ContainsFunc(unset, func(gone string) bool { return same(gone, name) }) {
			continue
		}
		out = append(out, pair)
	}
	return append(out, added...)
}

// askForApproval puts the agent session in the mode in which the agent asks
// before each action that changes something. Many agents start in a mode of
// their own that approves actions, or keep the last one a person used in their
// terminal; with it, Crude's Manual, Auto Review and Plan mode decide nothing.
func (r *Runner) askForApproval(ctx context.Context, proc *process, session openedSession, mode string, status func(string)) error {
	if mode == "" {
		return nil
	}
	modes := session.route.sessionModes()
	if len(modes.AvailableModes) > 0 {
		if string(modes.CurrentModeId) == mode {
			return nil
		}
		if slices.ContainsFunc(modes.AvailableModes, func(m acp.SessionMode) bool { return string(m.Id) == mode }) {
			_, err := proc.conn.SetSessionMode(ctx, acp.SetSessionModeRequest{SessionId: session.id, ModeId: acp.SessionModeId(mode)})
			if err != nil {
				return proc.failure("change to the mode that asks for approval", err)
			}
			session.route.setMode(acp.SessionModeId(mode))
			return nil
		}
	}
	option, ok := session.route.option(acp.SessionConfigOptionCategoryMode)
	if ok && string(option.CurrentValue) == mode {
		return nil
	}
	if ok {
		if choice, found := matchOption(option, mode); found {
			response, err := proc.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
				SessionId: session.id, ConfigId: option.Id, Value: choice,
			}})
			if err != nil {
				return proc.failure("change to the mode that asks for approval", err)
			}
			session.route.setConfig(response.ConfigOptions)
			return nil
		}
	}
	if session.fresh {
		status(fmt.Sprintf("This version of %s has no mode that asks for each approval. It can do actions that Crude does not ask you about.", proc.command.displayName()))
	}
	return nil
}

// linkedModels lists the models of the account that gives the agent its
// models, or returns ok false when the agent uses its own.
func linkedModels(ctx context.Context, account *provider.Provider) (models []provider.ModelInfo, ok bool, err error) {
	source, err := account.AgentModels()
	if err != nil {
		return nil, true, turnloop.ExternalSetupError(err)
	}
	if source == nil {
		return nil, false, nil
	}
	models, err = source.ListModels(ctx)
	return models, true, err
}
