package harness

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/types/conversation"
)

// keptCommandLists is how many command lists stay on disk. A folder can add
// commands of its own, so each agent has one list for each folder.
const keptCommandLists = 200

// CommandLists keeps the slash commands of agent programs in one JSON file. An
// agent tells its commands only after it opened a session; with the list of
// the last time, the person sees them before the first message.
type CommandLists struct {
	Path string

	mu     sync.Mutex
	loaded bool
	items  map[string]commandList
}

type commandList struct {
	Commands  []conversation.AgentCommand `json:"commands"`
	UpdatedAt time.Time                   `json:"updated_at"`
}

func commandsKey(agent, cwd string) string { return agent + "\x00" + cwd }

func (c *CommandLists) loadLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	c.items = make(map[string]commandList)
	if c.Path == "" {
		return
	}
	data, err := os.ReadFile(c.Path)
	if err != nil {
		return
	}
	var file struct {
		Lists map[string]commandList `json:"lists"`
	}
	if json.Unmarshal(data, &file) == nil && file.Lists != nil {
		c.items = file.Lists
	}
}

// Get returns the commands that an agent last offered in a folder, or in any
// other folder when it did not work in this one yet.
func (c *CommandLists) Get(agent, cwd string) []conversation.AgentCommand {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	if list, ok := c.items[commandsKey(agent, cwd)]; ok {
		return slices.Clone(list.Commands)
	}
	var newest commandList
	for key, list := range c.items {
		if strings.HasPrefix(key, agent+"\x00") && list.UpdatedAt.After(newest.UpdatedAt) {
			newest = list
		}
	}
	return slices.Clone(newest.Commands)
}

// Put records the commands that an agent offers in a folder.
func (c *CommandLists) Put(agent, cwd string, commands []conversation.AgentCommand) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	key := commandsKey(agent, cwd)
	if old, ok := c.items[key]; ok && slices.Equal(old.Commands, commands) {
		return
	}
	c.items[key] = commandList{Commands: slices.Clone(commands), UpdatedAt: time.Now().UTC()}
	for len(c.items) > keptCommandLists {
		oldest := ""
		for key, list := range c.items {
			if oldest == "" || list.UpdatedAt.Before(c.items[oldest].UpdatedAt) {
				oldest = key
			}
		}
		delete(c.items, oldest)
	}
	if c.Path == "" {
		return
	}
	data, err := json.Marshal(map[string]any{"lists": c.items})
	if err != nil {
		return
	}
	// The list is a convenience: without it the commands show after the
	// agent's first answer.
	_ = writeFileAtomic(c.Path, data, 0o600)
}

// agentCommands reads the commands that an agent reports.
func agentCommands(commands []acp.AvailableCommand) []conversation.AgentCommand {
	out := make([]conversation.AgentCommand, 0, len(commands))
	for _, command := range commands {
		name := strings.TrimPrefix(strings.TrimSpace(command.Name), "/")
		if name == "" || strings.ContainsAny(name, " \t\r\n") {
			continue
		}
		description, _, _ := strings.Cut(strings.TrimSpace(command.Description), "\n")
		item := conversation.AgentCommand{Name: name, Description: strings.TrimSpace(description)}
		if command.Input != nil && command.Input.Unstructured != nil {
			item.Hint = strings.TrimSpace(command.Input.Unstructured.Hint)
			if item.Hint == "" {
				item.Hint = "text"
			}
		}
		out = append(out, item)
	}
	return out
}

// Commands returns the slash commands that the agent program of an account
// offers in a folder. It starts nothing.
func (h *Harness) Commands(p *provider.Provider, cwd string) []conversation.AgentCommand {
	address, err := p.AgentAddress()
	if err != nil {
		return nil
	}
	return h.Runner.Commands.Get(address.ID(), cwd)
}

// commandLine returns the person's input and the command that it names, when
// the input is only one line of command form. An agent reads a command only at
// the start of a prompt, so nothing may come before it. Input that follows a
// conversation which the agent did not see is never a command: the agent needs
// the conversation first.
func commandLine(messages []provider.ChatMessage, from int) (text, name string, ok bool) {
	if from < 0 || from > len(messages) {
		return "", "", false
	}
	for _, message := range messages[from:] {
		switch message.EffectiveOrigin() {
		case provider.OriginHuman, provider.OriginHumanSteering:
			if text != "" || len(message.Content.Parts()) > 1 {
				return "", "", false
			}
			text = strings.TrimSpace(contentText(message))
		case provider.OriginRuntimeContext:
		default:
			return "", "", false
		}
	}
	name, ok = strings.CutPrefix(text, "/")
	if index := strings.IndexAny(name, " \t\r\n"); index >= 0 {
		name = name[:index]
	}
	return text, name, ok && name != ""
}

// commandInput returns the person's input when it is one command of the agent.
func commandInput(messages []provider.ChatMessage, from int, commands []conversation.AgentCommand) (string, bool) {
	text, name, ok := commandLine(messages, from)
	if !ok {
		return "", false
	}
	return text, slices.ContainsFunc(commands, func(command conversation.AgentCommand) bool { return strings.EqualFold(command.Name, name) })
}

// commandsWait is how long the first command of a session waits for the agent
// to tell its commands. Agents tell them right after they open a session.
const commandsWait = 3 * time.Second

// followCommands records the commands of a session for the picker. When the
// input of the turn can be a command, it waits until the agent told them. It
// returns the commands that the agent takes now: until the agent tells them,
// those of the last time.
func (r *Runner) followCommands(ctx context.Context, route *sessionRoute, agent, cwd string, messages []provider.ChatMessage, from int) func() []conversation.AgentCommand {
	known := func() []conversation.AgentCommand {
		if commands := route.sessionCommands(); commands != nil || r.Commands == nil {
			return commands
		}
		return r.Commands.Get(agent, cwd)
	}
	told := make(chan struct{})
	var once sync.Once
	route.onCommands(func(commands []conversation.AgentCommand) {
		if r.Commands != nil {
			r.Commands.Put(agent, cwd, commands)
		}
		once.Do(func() { close(told) })
	})
	if _, _, ok := commandLine(messages, from); !ok {
		return known
	}
	timer := time.NewTimer(commandsWait)
	defer timer.Stop()
	select {
	case <-told:
	case <-timer.C:
	case <-ctx.Done():
	}
	return known
}
