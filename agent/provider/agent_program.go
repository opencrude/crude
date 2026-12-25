package provider

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/template"

	"github.com/tailscale/hujson"

	"crude/types/usertext"
)

//go:embed agent_programs.json
var agentProgramData []byte

// agentProgram is what Crude knows about one agent program beyond the agent
// registry: how to make it ask Crude for approval, and how to give it the
// models of a Crude account. All of it is data in agent_programs.json.
//
// Text in Args, Env and Files is a Go template over agentModelValues. An Env
// value or a file can also be a JSON object: its texts are templates, and two
// objects for one variable are merged. An empty Env value is left out.
type agentProgram struct {
	// ID is the name of the agent in the registry.
	ID string `json:"id"`
	// AskMode is the mode in which the agent asks before each action that
	// changes something. Crude's own approval mode then decides.
	AskMode string `json:"ask_mode"`
	// OwnReads is a program that must read files itself: it takes Crude's
	// answer for a file that does not exist as a failure, and then cannot
	// make a new file.
	OwnReads bool `json:"own_reads"`
	// NoPictures is a program that says it takes pictures but drops the ones
	// in a prompt. Its model opens them from their files.
	NoPictures bool           `json:"no_pictures"`
	Env        map[string]any `json:"env"`
	// Unset names variables that the agent must not inherit from Crude.
	Unset []string `json:"unset"`
	// ToolFile is a program that takes tool servers only from its settings.
	ToolFile *AgentToolFile `json:"tool_file"`
	// Models are the ways to use a Crude account. The first one that fits
	// the account applies.
	Models []agentModelRoute `json:"models"`
}

// AgentToolFile is the settings file from which a program reads its tool
// servers, when it does not use the ones that a client sends. Each session then
// gets a program and a file of its own, because the file names one session.
type AgentToolFile struct {
	// Env names the variable that holds the path of the file.
	Env string `json:"env"`
	// Private names variables that get a path of their own beside the file, for
	// what the program shares with its other running copies.
	Private []string `json:"private"`
	// Text is the content of the file, a template over the server's Name and
	// URL.
	Text map[string]any `json:"text"`
}

// Render returns the content of the file for a tool server.
func (f *AgentToolFile) Render(name, address string) ([]byte, error) {
	text, err := json.Marshal(f.Text)
	if err != nil {
		return nil, err
	}
	quote := func(value string) string {
		quoted, _ := json.Marshal(value)
		return strings.Trim(string(quoted), `"`)
	}
	return []byte(strings.NewReplacer("{{.Name}}", quote(name), "{{.URL}}", quote(address)).Replace(string(text))), nil
}

// agentModelRoute connects an agent program to the models of an account.
type agentModelRoute struct {
	// API and Auth limit the route to accounts with one of these wire
	// protocols and sign-in types. Empty fits every account.
	API   []string       `json:"api"`
	Auth  []string       `json:"auth"`
	Args  []string       `json:"args"`
	Env   map[string]any `json:"env"`
	Unset []string       `json:"unset"`
	Files map[string]any `json:"files"`
	Home  *agentHome     `json:"home"`
}

// agentHome is the person's own folder for a program, such as ~/.gemini, when
// a setting in it decides about the sign-in and nothing else can overrule it.
// The program then gets a folder of its own: the changed files in it are
// Crude's, and everything else is a link to the person's file or folder, so
// that their extensions, skills, memory and sessions stay.
type agentHome struct {
	// Env names the variable that holds the parent of the folder.
	Env string `json:"env"`
	// Dir is the name of the folder.
	Dir string `json:"dir"`
	// Files are the fields that Crude sets in the JSON files of the folder.
	Files map[string]any `json:"files"`
}

// agentModelValues are the values that a route can use.
type agentModelValues struct {
	// Name is the account's name.
	Name string
	// Root is the server address without its version, V1 the address with it.
	Root, V1 string
	// Origin and Path are the two parts of Root.
	Origin, Path string
	Key, Model   string
	// HeaderLines holds the account's extra headers as "Name: value" lines.
	HeaderLines string
	// Dir is the folder of the route's files.
	Dir string

	headers map[string]string
}

var agentPrograms = sync.OnceValue(func() map[string]agentProgram {
	var data struct {
		Agents []agentProgram `json:"agents"`
	}
	decoder := json.NewDecoder(bytes.NewReader(agentProgramData))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		panic(fmt.Sprintf("provider: agent_programs.json: %v", err))
	}
	programs := make(map[string]agentProgram, len(data.Agents))
	for _, program := range data.Agents {
		if _, exists := programs[program.ID]; exists || !validTemplateID(program.ID) {
			panic(fmt.Sprintf("provider: agent_programs.json: bad or repeated id %q", program.ID))
		}
		programs[program.ID] = program
	}
	return programs
})

// AgentTakesAccount reports whether Crude can give the agent program at an
// address the models of another account. A program that Crude does not know
// can use them in its env values.
func AgentTakesAccount(address AgentAddress) bool {
	return address.Command != "" || len(agentPrograms()[address.Registry].Models) > 0
}

// LendsModels reports whether an agent program can use this account's
// models: the account calls an HTTP model API and does not sign in through a
// browser, because such a sign-in belongs to Crude.
func (a Account) LendsModels() bool {
	protocol, ok := canonicalProtocolID(a.Connection.APIStandard)
	return ok && protocol != AgentProtocolID && protocol != DrivenProtocolID &&
		a.OAuth == nil && a.Connection.AuthType != AuthChatGPT && a.Connection.ProviderURL != ""
}

// AgentSetup is what Crude adds to an agent program when it starts it.
type AgentSetup struct {
	Args []string
	// Env holds NAME=value pairs, sorted by name.
	Env []string
	// Unset names variables that the program must not inherit.
	Unset []string
	// Files are the files in Dir that the program reads. They hold no key.
	Files map[string][]byte
	Dir   string
	// Home is the person's folder that the program sees in Dir with changes,
	// or nil.
	Home *AgentHome
	// AskMode is the agent's mode in which it asks before each action that
	// changes something, or empty when Crude knows none.
	AskMode string
	// OwnReads is a program that Crude offers no file reads.
	OwnReads bool
	// NoPictures is a program that drops the pictures of a prompt.
	NoPictures bool
	// ToolFile is where the program reads its tool servers, or nil when it
	// takes them from the client.
	ToolFile *AgentToolFile
}

// AgentHome is a folder of the person that an agent program sees with changes.
type AgentHome struct {
	// Env names the variable that holds the parent of the folder.
	Env string
	// Name is the name of the folder.
	Name string
	// Changes are the fields that Crude sets in the folder's JSON files.
	Changes map[string]map[string]any
}

// ChangeAgentFile sets the fields of changes in a JSON file, which can hold
// comments. A file that is not JSON gives only the changes.
func ChangeAgentFile(data []byte, changes map[string]any) ([]byte, error) {
	object := map[string]any{}
	if standard, err := hujson.Standardize(slices.Clone(data)); err == nil {
		decoder := json.NewDecoder(bytes.NewReader(standard))
		decoder.UseNumber()
		if decoder.Decode(&object) != nil || object == nil {
			object = map[string]any{}
		}
	}
	mergeAgentObject(object, changes)
	return json.MarshalIndent(object, "", "  ")
}

// AgentModels returns the account that gives an agent program its models. It
// returns nil when the agent uses its own sign-in.
func (p *Provider) AgentModels() (*Provider, error) {
	address, err := p.AgentAddress()
	if err != nil || address.Account == "" {
		return nil, err
	}
	binding := p.boundAccount()
	if binding == nil {
		return nil, usertext.InputError("Save the account first. Then its agent can use the models of another account.")
	}
	account, ok := binding.manager.Account(address.Account)
	if !ok {
		return nil, usertext.InputError("The account that gives this agent its models no longer exists. Select another one in Settings > Accounts.")
	}
	if !account.LendsModels() {
		return nil, usertext.InputError(fmt.Sprintf("The agent cannot use the models of the account %q. Select an account that has an API key in Settings > Accounts.", account.Label))
	}
	source := &Provider{ID: account.ProviderID, Name: account.Label}
	if err := account.Connection.Apply(source); err != nil {
		return nil, fmt.Errorf("account %q: %w", account.Label, err)
	}
	if err := binding.manager.Bind(source, account.ID); err != nil {
		return nil, err
	}
	source.Name = account.Label
	return source, nil
}

// errAgentModel tells the person that an agent with another account's models
// needs a model.
func errAgentModel(source string) error {
	return usertext.InputError(fmt.Sprintf("Select a model. This agent uses the models of the account %q.", source))
}

// OwnAgentSetup returns how to start an agent program with its own sign-in.
func OwnAgentSetup(address AgentAddress) (AgentSetup, error) {
	return agentSetup(address, nil, "", "")
}

// AgentSetup returns how to start the agent program of an account for a
// model. dir is the folder in which each setup gets its own folder for files.
func (p *Provider) AgentSetup(model, dir string) (AgentSetup, error) {
	address, err := p.AgentAddress()
	if err != nil {
		return AgentSetup{}, err
	}
	source, err := p.AgentModels()
	if err != nil {
		return AgentSetup{}, err
	}
	return agentSetup(address, source, model, dir)
}

func agentSetup(address AgentAddress, source *Provider, model, dir string) (AgentSetup, error) {
	program := agentPrograms()[address.Registry]
	setup := AgentSetup{AskMode: program.AskMode, OwnReads: program.OwnReads, NoPictures: program.NoPictures, Unset: slices.Clone(program.Unset), ToolFile: program.ToolFile}
	env, err := renderAgentObject(program.Env, agentModelValues{})
	if err != nil {
		return AgentSetup{}, err
	}
	if source != nil {
		if strings.TrimSpace(model) == "" {
			return AgentSetup{}, errAgentModel(source.Name)
		}
		account, err := source.boundAccount().snapshot()
		if err != nil {
			return AgentSetup{}, err
		}
		values, err := agentValues(source, account, model)
		if err != nil {
			return AgentSetup{}, err
		}
		route, err := agentRoute(program, address, source)
		if err != nil {
			return AgentSetup{}, err
		}
		if err := setup.apply(route, values, env, dir); err != nil {
			return AgentSetup{}, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(env)) {
		text, err := agentEnvText(env[name])
		if err != nil {
			return AgentSetup{}, err
		}
		if text != "" {
			setup.Env = append(setup.Env, name+"="+text)
		}
	}
	return setup, nil
}

// agentRoute selects how a program uses the models of source.
func agentRoute(program agentProgram, address AgentAddress, source *Provider) (agentModelRoute, error) {
	if address.Command != "" {
		// The person's own program: its env values say where the account's
		// values go.
		route := agentModelRoute{Env: make(map[string]any, len(address.Env))}
		for name, value := range address.Env {
			route.Env[name] = value
		}
		return route, nil
	}
	for _, route := range program.Models {
		if (len(route.API) == 0 || slices.Contains(route.API, source.ProtocolID())) &&
			(len(route.Auth) == 0 || slices.Contains(route.Auth, source.authType)) {
			return route, nil
		}
	}
	return agentModelRoute{}, usertext.InputError("Crude cannot give this agent the models of another account. Select the agent's own sign-in in Settings > Accounts.")
}

func (s *AgentSetup) apply(route agentModelRoute, values agentModelValues, env map[string]any, dir string) error {
	files, err := renderAgentObject(route.Files, values)
	if err != nil {
		return err
	}
	if route.Home != nil {
		s.Home = &AgentHome{Env: route.Home.Env, Name: route.Home.Dir, Changes: map[string]map[string]any{}}
		changes, err := renderAgentObject(route.Home.Files, values)
		if err != nil {
			return err
		}
		for name, change := range changes {
			fields, ok := change.(map[string]any)
			if !ok {
				return fmt.Errorf("agent home file %s holds no object", name)
			}
			s.Home.Changes[name] = fields
		}
	}
	if len(files) > 0 || s.Home != nil {
		s.Files = make(map[string][]byte, len(files))
		digest := sha256.New()
		if s.Home != nil {
			data, err := json.Marshal(s.Home)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(digest, "home:%s;", data)
		}
		for _, name := range slices.Sorted(maps.Keys(files)) {
			data, err := json.MarshalIndent(files[name], "", "  ")
			if err != nil {
				return err
			}
			s.Files[name] = data
			_, _ = fmt.Fprintf(digest, "%s:%d:%s;", name, len(data), data)
		}
		s.Dir = filepath.Join(dir, hex.EncodeToString(digest.Sum(nil)[:8]))
		values.Dir = filepath.ToSlash(s.Dir)
	}
	for _, arg := range route.Args {
		text, err := renderAgentText(arg, values)
		if err != nil {
			return err
		}
		s.Args = append(s.Args, text)
	}
	s.Unset = append(s.Unset, route.Unset...)
	added, err := renderAgentObject(route.Env, values)
	if err != nil {
		return err
	}
	mergeAgentObject(env, added)
	if s.Home != nil {
		env[s.Home.Env] = filepath.FromSlash(values.Dir)
	}
	return nil
}

// agentVersion matches the version at the end of a server address.
var agentVersion = regexp.MustCompile(`/v[0-9]+[a-z0-9]*$`)

func agentValues(source *Provider, account Account, model string) (agentModelValues, error) {
	address := strings.TrimRight(source.BaseURL, "/")
	if source.ProtocolID() == (&OllamaStandard{}).Info().ID {
		// Ollama serves the common model APIs beside its own.
		address = strings.TrimSuffix(address, "/api")
	}
	values := agentModelValues{
		Name: source.Name, Key: account.APIKey, Model: model, headers: account.Connection.Headers,
		Root: agentVersion.ReplaceAllString(address, ""), V1: address,
	}
	if values.Root == address {
		values.V1 = address + "/v1"
	}
	root, err := url.Parse(values.Root)
	if err != nil {
		return values, fmt.Errorf("the server address of the account %q is not valid", source.Name)
	}
	values.Path = strings.Trim(root.Path, "/")
	root.Path, root.RawPath = "", ""
	values.Origin = root.String()
	if values.Key == "" {
		// Agent programs refuse to start without a key. A server that needs
		// none ignores it.
		values.Key = "none"
	}
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(values.headers)) {
		lines = append(lines, name+": "+values.headers[name])
	}
	values.HeaderLines = strings.Join(lines, "\n")
	return values, nil
}

// agentHeaders is the text that stands for the account's headers as a JSON
// object. Without headers its field is left out.
const agentHeaders = "{{headers}}"

func renderAgentObject(object map[string]any, values agentModelValues) (map[string]any, error) {
	out := make(map[string]any, len(object))
	for name, value := range object {
		if value == agentHeaders {
			if len(values.headers) > 0 {
				out[name] = values.headers
			}
			continue
		}
		key, err := renderAgentText(name, values)
		if err != nil {
			return nil, err
		}
		if out[key], err = renderAgentValue(value, values); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func renderAgentValue(value any, values agentModelValues) (any, error) {
	switch value := value.(type) {
	case string:
		return renderAgentText(value, values)
	case map[string]any:
		return renderAgentObject(value, values)
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			rendered, err := renderAgentValue(item, values)
			if err != nil {
				return nil, err
			}
			out[i] = rendered
		}
		return out, nil
	}
	return value, nil
}

func renderAgentText(text string, values agentModelValues) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	parsed, err := template.New("agent").Option("missingkey=error").Parse(text)
	if err != nil {
		return "", errAgentTemplate
	}
	var out strings.Builder
	if err := parsed.Execute(&out, values); err != nil {
		return "", errAgentTemplate
	}
	return out.String(), nil
}

// errAgentTemplate does not name the text: an env value can hold a secret.
var errAgentTemplate = errors.New("an env value of the agent address is not valid: use {{.Key}}, {{.Model}}, {{.Root}} or {{.V1}} for the values of the account")

// mergeAgentObject adds the fields of added to object. Two objects in one
// field are merged; else the added value wins.
func mergeAgentObject(object, added map[string]any) {
	for name, value := range added {
		inner, isObject := value.(map[string]any)
		before, wasObject := object[name].(map[string]any)
		if isObject && wasObject {
			mergeAgentObject(before, inner)
			continue
		}
		object[name] = value
	}
}

func agentEnvText(value any) (string, error) {
	if text, ok := value.(string); ok {
		return text, nil
	}
	data, err := json.Marshal(value)
	return string(data), err
}
