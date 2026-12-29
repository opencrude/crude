package control

import (
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// StructSchema derives only exported JSON data fields, never methods. Domain
// owners bind their actual RPC DTOs at startup to avoid a protocol import cycle.
func StructSchema(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		if t.PkgPath() == "time" {
			return map[string]any{"type": "string", "format": "date-time"}
		}
		props := map[string]any{}
		var required []string
		for f := range t.Fields() {
			tag := strings.Split(f.Tag.Get("json"), ",")
			name := tag[0]
			if f.PkgPath != "" || name == "-" {
				continue
			}
			if name == "" {
				name = f.Name
			}
			props[name] = StructSchema(f.Type)
			if !strings.Contains(f.Tag.Get("json"), "omitempty") {
				required = append(required, name)
			}
		}
		return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": StructSchema(t.Elem())}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "contentEncoding": "base64"}
		}
		return map[string]any{"type": "array", "items": StructSchema(t.Elem())}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return map[string]any{"type": "integer"}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer", "minimum": 0}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Interface:
		return map[string]any{}
	default:
		return map[string]any{"type": "string"}
	}
}

// Catalog is bounded discovery, not an execution grant. Schemas describe the
// semantic API, not arbitrary core RPC methods. Lookup returns detached values.
// A query matches by its words. Commands containing every word are returned
// when any exist (terms in the command ID rank first); otherwise commands are
// ranked by how many words they contain, so a natural phrase still finds the
// right command instead of requiring one exact substring.
func Catalog(query string) []Descriptor { return catalogMatches(query, MaxPageLimit) }

// CatalogMatches returns all matching descriptors for a paginated consumer.
// Filter permissions before applying the delivery limit.
func CatalogMatches(query string) []Descriptor { return catalogMatches(query, len(commandCatalog())) }

func catalogMatches(query string, limit int) []Descriptor {
	terms := catalogTerms(query)
	type ranked struct {
		descriptor Descriptor
		matched    int
		score      int
	}
	matches := make([]ranked, 0)
	complete := false
	for _, d := range commandCatalog() {
		match := ranked{descriptor: d}
		if len(terms) > 0 {
			id, text := strings.ToLower(d.ID), catalogText(d)
			for _, term := range terms {
				if strings.Contains(text, term) {
					match.matched++
					match.score++
					if strings.Contains(id, term) {
						match.score++
					}
				}
			}
			if match.matched == 0 {
				continue
			}
		}
		complete = complete || match.matched == len(terms)
		matches = append(matches, match)
	}
	if complete {
		matches = slices.DeleteFunc(matches, func(match ranked) bool { return match.matched < len(terms) })
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].matched != matches[j].matched {
			return matches[i].matched > matches[j].matched
		}
		return matches[i].score > matches[j].score
	})
	out := make([]Descriptor, 0, min(len(matches), limit))
	for _, match := range matches[:min(len(matches), limit)] {
		out = append(out, match.descriptor.Clone())
	}
	return out
}

// catalogTerms splits a query into words and reduces simple plurals, so
// "capability" finds "capabilities" and "secrets" finds "secret".
func catalogTerms(query string) []string {
	var terms []string
	for _, word := range strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '_' && r != '-'
	}) {
		switch {
		case strings.HasSuffix(word, "ies") && len(word) > 4:
			word = strings.TrimSuffix(word, "ies")
		case strings.HasSuffix(word, "y") && len(word) > 3:
			word = strings.TrimSuffix(word, "y")
		case strings.HasSuffix(word, "s") && len(word) > 3:
			word = strings.TrimSuffix(word, "s")
		}
		if len(word) > 1 {
			terms = append(terms, word)
		}
	}
	return terms
}

// catalogText is what a query is matched against: the command ID, its
// description and the names and descriptions of its fields. Schema keywords
// such as "additionalProperties" or "string" describe every command, so they
// would make every word like "add" or "string" match everything.
func catalogText(d Descriptor) string {
	var text strings.Builder
	text.WriteString(d.ID)
	var walk func(node any)
	walk = func(node any) {
		object, ok := node.(map[string]any)
		if !ok {
			return
		}
		if description, ok := object["description"].(string); ok {
			text.WriteString(" ")
			text.WriteString(description)
		}
		if properties, ok := object["properties"].(map[string]any); ok {
			for name, property := range properties {
				text.WriteString(" ")
				text.WriteString(name)
				walk(property)
			}
		}
		walk(object["items"])
	}
	var document any
	if json.Unmarshal(d.Input.Document, &document) == nil {
		walk(document)
	}
	return strings.ToLower(text.String())
}

func Lookup(id string) (Descriptor, bool) {
	for _, d := range commandCatalog() {
		if d.ID == id {
			return d.Clone(), true
		}
	}
	return Descriptor{}, false
}

func catalogCommand(id string, scope Scope, effect Effect, description, properties string, required ...string) Descriptor {
	var props map[string]any
	if err := json.Unmarshal([]byte(properties), &props); err != nil {
		panic(err)
	}
	doc, _ := json.Marshal(map[string]any{"type": "object", "description": description, "properties": props, "required": required, "additionalProperties": false})
	return Descriptor{ID: id, Scope: scope, Effect: effect,
		Input:        Schema{ID: id + ".input", Revision: 1, Document: doc},
		Output:       Schema{ID: id + ".output", Revision: 1, Document: json.RawMessage(`{"description":"Exact owner result; failures use the control result fault.","type":["object","array"]}`)},
		Availability: Availability{Available: true}}
}

// commandCatalog is built at its first use: a shell that opens on a phone
// needs no schema yet.
var commandCatalog = sync.OnceValue(func() []Descriptor {
	var out []Descriptor
	add := func(id string, scope Scope, effect Effect, description, properties string, required ...string) {
		out = append(out, catalogCommand(id, scope, effect, description, properties, required...))
	}
	for _, entry := range []struct {
		id    string
		scope Scope
	}{{DomainOutput, Domain}, {ShellOutput, Shell}} {
		add(entry.id, entry.scope, Read, "Continue a large JSON output without repeating the action. Pass the returned next object as page.", `{"page":{"type":"object","properties":{"snapshot_id":{"type":"string"},"view":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"},"max_bytes":{"type":"integer"}},"required":["snapshot_id"],"additionalProperties":false}}`, "page")
	}
	add("lsp.recheck", Domain, Execute, "Get fresh results from the language servers without a restart, as Refresh in Problems does. Only failed servers restart. Then read diagnostics.workspace: old results say rechecking until new ones arrive.", `{}`)
	add("lsp.restart", Domain, Execute, "Restart one language server by its ID from diagnostics.workspace page.view=lsp, or all. Use it when lsp.recheck does not help: the server must read the whole project again. The answer says that the restart began. Read diagnostics.workspace for the result.", `{"server":{"type":"string","description":"Exact server ID from the lsp view, or all."}}`, "server")
	add("settings.get", Domain, Read, "Read settings. Without arguments it lists the sections. path names a setting or a section (editor, agents.Categories, safety.auto_permission). query searches by words (auto review, model, tab size). For another open session set scope to session and give target.session_id. Pass next as the arguments for more.", `{"scope":{"type":"string","enum":["application","workspace","session"],"description":"Defaults to effective workspace settings."},"path":{"type":"string"},"query":{"type":"string"},"cursor":{"type":"string"}}`)
	add("settings.fields", Domain, Read, "List the settings that settings.set can change: path, value, type and where the value comes from. Secret values are hidden. Pass cursor for the next page.", `{"scope":{"type":"string","enum":["application","workspace","session"]},"prefix":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":128},"cursor":{"type":"string"}}`, "scope", "limit")
	out = append(out, openRouterCatalog()...)
	add("capabilities.inspect", Domain, Read, "List MCP connections, available and disabled tools, skills and stored secret names. Supply a connection id to see its tool names, saved effect rules and switches, including while disconnected. No secret values.", `{"id":{"type":"string"}}`)
	add("capabilities.set_secret", Domain, Write, "Store a credential in Crude's secret store for the user, e.g. a search API key they gave you (EXA_API_KEY, BRAVE_SEARCH_API_KEY, TAVILY_API_KEY, SEARXNG_URL, JINA_API_KEY for the built-in web tools). Connections reference it as secret:NAME and reconnect to use it. Never echo the value back.", `{"name":{"type":"string","description":"Secret name, e.g. EXA_API_KEY"},"secret":{"type":"string","description":"The credential value (write-only)"}}`, "name", "secret")
	add("capabilities.remove_secret", Domain, Delete, "Delete a stored secret by name.", `{"name":{"type":"string"}}`, "name")
	add("capabilities.set_enabled", Domain, Write, "Enable or disable an installed MCP connection (including built-ins such as web) for every session.", `{"id":{"type":"string"},"enabled":{"type":"boolean"}}`, "id", "enabled")
	add("capabilities.set_tool_enabled", Domain, Write, "Switch one tool of an installed MCP connection on or off. This does not classify its effect or approve any call.", `{"id":{"type":"string"},"tool":{"type":"string","description":"The server's tool name, e.g. web_fetch"},"enabled":{"type":"boolean"}}`, "id", "tool", "enabled")
	const connectionDraft = `{"connection":{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string"},"name":{"type":"string"},"transport":{"type":"string","enum":["http","sse","stdio"]},"url":{"type":"string"},"command":{"type":"string"},"args":{"type":"array","items":{"type":"string"}},"directory":{"type":"string"},"environment":{"type":"object","additionalProperties":{"type":"string"}},"headers":{"type":"object","additionalProperties":{"type":"string"}},"secret_refs":{"type":"object","additionalProperties":{"type":"string"},"description":"Header or variable name to secret:NAME or env:NAME"},"auth":{"type":"string","enum":["none","oauth","client_credentials","workload","company"],"description":"oauth: a person signs in in the browser. client_credentials: a service signs in with client_secret. workload: a program signs in with identity_token. company: a person signs in through the company server at identity_issuer, or identity_token proves who they are."},"oauth_client_id":{"type":"string"},"oauth_issuer":{"type":"string","description":"Address of the authorization server that gave oauth_client_id"},"oauth_scopes":{"type":"array","items":{"type":"string"}},"client_secret":{"type":"string","description":"secret:NAME of the client secret or PEM private key"},"identity_token":{"type":"string","description":"Where the identity token is: secret:NAME, env:NAME or file: with a full path"},"identity_issuer":{"type":"string"},"identity_client_id":{"type":"string"},"identity_secret":{"type":"string","description":"secret:NAME for the company server, if it needs one"},"timeout_seconds":{"type":"integer","minimum":0,"maximum":3600},"launch_approved":{"type":"boolean"},"enabled":{"type":"boolean"}},"required":["id"]}}`
	add("capabilities.save_connection", Domain, Execute, "Add (install) or edit an MCP server connection, for example a server the catalogs lack. Then start it with capability_activate using the same id; activation launches it and reports its tools or the server's own error. Omitted fields keep their stored values. transport is http (Streamable HTTP; falls back to legacy SSE automatically), sse, or stdio (a local process). Put credentials in secret_refs as secret:NAME after capabilities.set_secret, not in headers or environment.", connectionDraft, "connection")
	add("capabilities.test_connection", Domain, Execute, "Test an MCP connection draft before saving. Set connection.id to a saved id to reuse unchanged fields. Starts a detached connection, lists its tool count, then closes it. Does not save, call tools, or replace a live connection.", connectionDraft, "connection")
	add("capabilities.remove_connection", Domain, Delete, "Remove an installed MCP connection. Built-in connections can only be disabled.", `{"id":{"type":"string"}}`, "id")
	add("capabilities.save_search_method", Domain, Write, "Add or edit an account search method of the built-in web_search (Application settings). Every method that is on runs with each search; charges can apply. Omit id to add one. Omitted fields keep their stored values. capabilities.inspect lists methods and their last result; the account's protocol decides whether a model is needed.", `{"id":{"type":"string","description":"Existing method ID; omit to add a method"},"account":{"type":"string","description":"Account ID"},"model":{"type":"string","description":"Model ID; ignored for protocols that search without a model"},"enabled":{"type":"boolean"}}`)
	add("capabilities.remove_search_method", Domain, Delete, "Remove one account search method of the built-in web_search. The account does not change.", `{"id":{"type":"string"}}`, "id")
	add("capabilities.test_search_method", Domain, Execute, "Run one web search with a fixed query through a saved method (id) or a draft (account and model) and report the result. Saves nothing; charges can apply.", `{"id":{"type":"string"},"account":{"type":"string"},"model":{"type":"string"}}`)
	add("execution.selection", Domain, Read, "Read where the next message of a session runs: in the project folder or in a worktree. Needs target.session_id.", `{}`)
	out[len(out)-1].Requires.Session = true
	add("execution.select", Domain, Write, "Choose where the next messages of a session run. Running work does not move. Needs target.session_id. expected_revision is the revision from execution.selection.", `{"id":{"type":"string","description":"The worktree ID, or an empty string for the project folder."},"expected_revision":{"type":"integer","minimum":0}}`, "id", "expected_revision")
	out[len(out)-1].Requires.Session = true
	const (
		page      = `"cursor":{"type":"string","description":"next_cursor of the page before. Omit it for the first page."},"limit":{"type":"integer","minimum":1,"maximum":128,"description":"Most records in one page."}`
		execution = `"id":{"type":"string","description":"The worktree ID from execution.create or execution.list."}`
		operation = `{"operation_id":{"type":"string","description":"The operation_id from execution.apply or execution.integrations."}}`
	)
	add("execution.list", Domain, Read, "List the worktrees of this project: ID, folder (root), state, size, and who still holds them (pins).", `{`+page+`}`)
	add("execution.integrations", Domain, Read, "List the changes that were applied from worktrees. Each has the operation_id for execution.undo and execution.recover.", `{`+page+`}`)
	add("execution.create", Domain, Execute, "Make a worktree: a separate copy of the project with its uncommitted files. Send {\"mode\":\"worktree\"}. The result has its id and its folder (root): use root as cwd and in absolute paths. Finish with execution.review, execution.apply and execution.cleanup, now or in a later run, or give the id to another agent.", `{"mode":{"type":"string","enum":["auto","shared","worktree"]},"base_commit":{"type":"string"},"independent":{"type":"boolean"},"include_ignored":{"type":"array","items":{"type":"string"},"description":"Files or folders that Git ignores and that the copy needs too, for example [\"third_party/lib\"]."}}`, "mode")
	for _, d := range []struct {
		id, description string
		effect          Effect
		props           string
		required        []string
	}{
		{"execution.inspect", "Read one worktree: folder, owner, state and who holds it.", Read, `{` + execution + `}`, []string{"id"}},
		{"execution.review", "Show what changed in a worktree, and get the digest for the next step. To keep the work, pass the digest to execution.apply. To throw it away, review with \"discard\":true and pass that digest to execution.cleanup. The files themselves are in the root folder. regenerate are generated files that changed on both sides: run their generator after execution.apply. links are changed symbolic links, which apply leaves out.", Read,
			`{` + execution + `,"discard":{"type":"boolean","description":"Review in order to throw the work away."},"replace":{"type":"array","items":{"type":"string"},"description":"Paths where the worktree's file is used although the project changed the same lines. Put the newer text of the project into them first."},` + page + `}`, []string{"id"}},
		{"execution.apply", "Put the reviewed changes of a worktree into the project. Crude first checks that both sides are still as reviewed. The result has the operation_id for execution.undo.", Write,
			`{` + execution + `,"digest":{"type":"string","description":"The digest from execution.review."},"replace":{"type":"array","items":{"type":"string"},"description":"Not needed: Crude knows the paths of that review."}}`, []string{"id", "digest"}},
		{"execution.undo", "Take back changes that execution.apply made.", Write, operation, []string{"operation_id"}},
		{"execution.recover", "Finish an apply that was interrupted.", Write, operation, []string{"operation_id"}},
		{"execution.keep", "Protect a worktree from cleanup, or end that.", Write, `{` + execution + `,"keep":{"type":"boolean","description":"True protects it. False ends the protection."}}`, []string{"id", "keep"}},
		{"execution.cleanup", "Remove a worktree when its changes are applied or when it has none: send only id. To throw its work away, add \"discard\":true and the digest from execution.review with \"discard\":true. Crude keeps an archive.", Delete,
			`{` + execution + `,"discard":{"type":"boolean","description":"Throw the work away."},"digest":{"type":"string","description":"Only with discard: the digest from execution.review with discard."}}`, []string{"id"}},
		{"execution.reconcile", "Release the holds of runs that have ended. Nothing stops and nothing is removed. execution.cleanup does this by itself.", Write, `{` + execution + `}`, []string{"id"}},
		{"execution.settle", "Cancel one parked task that still holds a worktree, after you decide that its work is not wanted. agent_inspect shows its recovery_id and recovery_generation. If its session is closed, open it first with session.open.", Write,
			`{` + execution + `,"session_id":{"type":"string"},"agent_id":{"type":"string"},"recovery_id":{"type":"string"},"recovery_generation":{"type":"integer","minimum":1}}`, []string{"id", "session_id", "agent_id", "recovery_id", "recovery_generation"}},
	} {
		add(d.id, Domain, d.effect, d.description, d.props, d.required...)
		out[len(out)-1].Requires.Resource = true
	}
	for _, c := range [][2]string{
		{"settings.set", "Change one setting. settings.get and settings.fields show its path and value. OpenRouter rules have openrouter.*, MCP connections and their secrets capabilities.*, accounts settings.account."},
		{"settings.reset", "Remove your value of one setting in this scope. The value of the wider scope or the default of Crude counts again."},
	} {
		props := `{"scope":{"type":"string","enum":["application","workspace","session"]},"path":{"type":"string","description":"The path of one field from settings.get or settings.fields."}`
		required := []string{"scope", "path"}
		if c[0] == "settings.set" {
			props += `,"value":{"description":"The new value, of the same type and with the same fields as settings.get shows."}`
			required = append(required, "value")
		}
		add(c[0], Domain, Write, c[1], props+`}`, required...)
	}
	add("accounts.list", Domain, Read, "List saved accounts without keys or tokens: name, connection type, whether credentials are saved and what removing each account changes. connections lists the types that settings.account can add.", `{}`)
	add("session.list", Domain, Read, "List the saved sessions.", `{}`)
	add("operation.receipt", Domain, Read, "Get the result of an earlier call of yours whose answer was pending, partial or uncertain. Do not send that call again.", `{"request_id":{"type":"string"}}`, "request_id")
	add("session.create", Domain, Execute, "Make a new session. It sends no message.", `{}`)
	add("session.clear_preview", Domain, Read, "Show what session.clear deletes from a session that does no work now. Returns the token for it.", `{"session_id":{"type":"string"}}`, "session_id")
	add("session.clear", Domain, Delete, "Clear a session for good, with the token from session.clear_preview. Project files stay. First end its running or stopped work.", `{"session_id":{"type":"string"},"token":{"type":"string"}}`, "session_id", "token")
	add("history.saved_prompts", Domain, Read, "List the application’s saved prompts across projects. Search by prompt text or project. This is separate from transcripts. Use next_offset to continue.", `{"query":{"type":"string"},"offset":{"type":"integer","minimum":0}}`)
	add("history.remove_saved_prompt", Domain, Delete, "Remove one exact saved prompt and the memories attributed to it. Keep the conversation. Get the ID from history.saved_prompts.", `{"id":{"type":"string"}}`, "id")
	add("session.open", Domain, Execute, "Open a saved session. It starts no work.", `{"session_id":{"type":"string"}}`, "session_id")
	add("document.open", Domain, Read, "Open a file as a shared document: its live text, also what a person has not saved. The result has the id and the revision that the other document commands need.", `{"path":{"type":"string"}}`, "path")
	add("document.new", Domain, Write, "Make a document without a name. It is kept, but it has no file until document.save_untitled.", `{}`)
	add("document.open_untitled", Domain, Read, "Open a document without a name by its ID.", `{"id":{"type":"string"}}`, "id")
	add("document.save_untitled", Domain, Write, "Save a document without a name as a new file. It never replaces a file. encoding is empty for UTF-8.", `{"id":{"type":"string"},"revision":{"type":"integer","minimum":1},"directory":{"type":"string"},"name":{"type":"string"},"encoding":{"type":"string","enum":["","utf-8-bom","utf-16-le","utf-16-be"]}}`, "id", "revision", "directory", "name", "encoding")
	add("notebook.events", Domain, Read, "Read or wait once for up to 64 kernel events for a shared document ID. Use kernel_id, generation and after from notebook.status (or zero after for retained history). Continue with next; truncated means events were lost. Use notebook.read for output.", `{"id":{"type":"string"},"kernel_id":{"type":"string"},"generation":{"type":"integer","minimum":1},"after":{"type":"integer","minimum":0},"wait_ms":{"type":"integer","minimum":0,"maximum":20000}}`, "id", "kernel_id", "generation", "after")
	const notebookID = `"id":{"type":"string"},"revision":{"type":"integer","minimum":0}`
	const cellFields = notebookID + `,"cell":{"type":"string"}`
	add("notebook.inspect", Domain, Read, "List cells of the shared Jupyter document from document.open or notebook.list. Offset is zero-based; echo revision with next as offset.", `{`+notebookID+`,"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":128}}`, "id")
	add("notebook.read", Domain, Read, "Read cell source by cell key at the inspected revision. Supply zero-based output to read a stream, traceback or plain text and available formats. Optionally select mime for raw content (images are base64 except SVG). Continue at next byte offset.", `{`+cellFields+`,"output":{"type":"integer","minimum":0},"mime":{"type":"string"},"offset":{"type":"integer","minimum":0}}`, "id", "revision", "cell")
	add("notebook.edit", Domain, Write, "Edit one cell at the inspected revision as one author Undo group. Supply source for replace, source and type for insert, type for set_type, zero-based to for move. Use empty cell with insert_after in an empty notebook. Does not run or save. Inspect again before another edit.", `{`+cellFields+`,"action":{"type":"string","enum":["replace","insert_before","insert_after","move","delete","set_type","clear_outputs"]},"source":{"type":"string"},"type":{"type":"string","enum":["code","markdown","raw"]},"to":{"type":"integer","minimum":0}}`, "id", "revision", "cell", "action")
	add("document.read", Domain, Read, "Read the live text of a document and its revision.", `{"id":{"type":"string"}}`, "id")
	add("document.reload", Domain, Write, "Take the text of the saved file again. The text that it replaces stays in Undo.", `{"id":{"type":"string"},"revision":{"type":"integer","minimum":1}}`, "id", "revision")
	add("document.edit", Domain, Write, "Change the live text. Each edit replaces the bytes from Start to End with Text. One call is one Undo step. document.save writes the file.", `{"edits":{"items":{"additionalProperties":false,"properties":{"End":{"type":"integer"},"Start":{"type":"integer"},"Text":{"type":"string"}},"required":["Start","End","Text"],"type":"object"},"type":"array"},"group":{"type":"string"},"id":{"type":"string"},"revision":{"minimum":0,"type":"integer"}}`, "id", "revision", "edits")
	add("document.save", Domain, Write, "Save a document. Without encoding it keeps its encoding; with one it converts the text. Local History keeps the old file.", `{"id":{"type":"string"},"revision":{"type":"integer","minimum":0},"reason":{"type":"string"},"encoding":{"type":"string","enum":["","utf-8-bom","utf-16-le","utf-16-be"]}}`, "id", "revision")
	for _, c := range [][2]string{
		{"document.undo", "Take back your last change of a document."},
		{"document.redo", "Do your last taken back change of a document again."},
		{"document.format", "Format a document with the formatter of its language."},
	} {
		add(c[0], Domain, Write, c[1], `{"id":{"type":"string"},"revision":{"type":"integer","minimum":0},"reason":{"type":"string"}}`, "id", "revision")
	}
	add("agent.elevate", Domain, Execute, "Request administrator or root rights for your shell until revoked or terminated. Only a person can approve. Returns a background job; keep working until its outcome arrives.", `{}`)
	add("terminal.elevate", Domain, Execute, "Request a new retained administrator or root terminal. The job reports the terminal ID after approval. Do not send passwords.", `{}`)
	add("terminal.run_as", Domain, Execute, "Request a new retained terminal as the named user. The user signs in on the host. The job reports the terminal ID.", `{"account":{"type":"string","minLength":1}}`, "account")
	add("terminal.list", Domain, Read, "List the open terminals.", `{}`)
	add("terminal.create", Domain, Execute, "Start a program in a terminal that no window shows. terminal.open shows one to the person.", `{"Args":{"items":{"type":"string"},"type":"array"},"CWD":{"type":"string"},"Cols":{"type":"integer"},"Command":{"type":"string"},"Rows":{"type":"integer"},"Title":{"type":"string"}}`)
	add("terminal.rows", Domain, Read, "Read the text on the screen of a terminal. start -1 is the screen now, 0 the oldest row that is kept. styles adds colors. If More is set, continue at NextStart with NextTextOffset.", `{"count":{"type":"integer","minimum":1,"maximum":128},"id":{"type":"string"},"start":{"type":"integer","minimum":-1},"text_offset":{"type":"integer","minimum":0},"styles":{"type":"boolean"},"history_epoch":{"type":"integer","minimum":0},"history_base":{"type":"integer","minimum":0}}`, "id", "start", "count")
	add("terminal.output", Domain, Read, "Read what a terminal printed, also text that left the screen. Continue with next as after. A gap means that older output is gone.", `{"id":{"type":"string"},"after":{"type":"integer","minimum":0},"from":{"type":"string","description":"Inclusive RFC 3339 time."},"until":{"type":"string","description":"Exclusive RFC 3339 time."}}`, "id")
	add("terminal.wait", Domain, Read, "Wait once for text, a regular expression, silence, or the end of the program. after holds the last output number of each terminal, so that output from before this call counts too.", `{"ids":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":16},"after":{"type":"object","additionalProperties":{"type":"integer","minimum":0}},"text":{"type":"string","maxLength":512},"pattern":{"type":"string","maxLength":512},"quiet_ms":{"type":"integer","minimum":1,"maximum":60000},"exit":{"type":"boolean"},"timeout_ms":{"type":"integer","minimum":1,"maximum":60000}}`, "ids", "timeout_ms")
	add("terminal.control", Domain, Write, "Get the right to type into a terminal: the lease for terminal.input. It fails while a person or another agent has it, unless take_over is set.", `{"id":{"type":"string"},"take_over":{"type":"boolean","description":"Take input control from the current holder; its next input fails."}}`, "id")
	const terminalLeaseFields = `{"Generation":{"minimum":0,"type":"integer"},"Owner":{"additionalProperties":false,"properties":{"ClientID":{"type":"string"},"Epoch":{"minimum":0,"type":"integer"}},"required":["ClientID","Epoch"],"type":"object"},"TerminalID":{"type":"string"}}`
	add("terminal.input", Domain, Execute, "Type into a terminal with the lease from terminal.control. kind text types text (end a command with \\r to press Enter), paste pastes it, key presses one key, sequence sends several parts with no other input between them.", `{"data":{"contentEncoding":"base64","type":"string","description":"Bytes for text, paste and rename."},"focused":{"type":"boolean"},"key":{"additionalProperties":false,"properties":{"Code":{"type":"integer"},"Mod":{"minimum":0,"type":"integer"},"Text":{"type":"string"}},"required":["Code","Text","Mod"],"type":"object"},"text":{"type":"string","description":"Plain text for kind text. Use \r to press Enter."},"parts":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"object","additionalProperties":false,"required":["kind"],"properties":{"kind":{"type":"string","enum":["text","key","raw"]},"text":{"type":"string"},"data":{"type":"string","contentEncoding":"base64"},"key":{"additionalProperties":false,"properties":{"Code":{"type":"integer"},"Mod":{"minimum":0,"type":"integer"},"Text":{"type":"string"}},"required":["Code","Text","Mod"],"type":"object"}}}},"kind":{"type":"string","enum":["text","key","paste","mouse","focus","rename","clear","sequence"]},"lease":{"additionalProperties":false,"properties":`+terminalLeaseFields+`,"required":["TerminalID","Owner","Generation"],"type":"object"},"mouse":{"additionalProperties":false,"properties":{"Action":{"minimum":0,"type":"integer"},"Button":{"minimum":0,"type":"integer"},"Mod":{"minimum":0,"type":"integer"},"X":{"type":"integer"},"Y":{"type":"integer"}},"required":["Action","Button","X","Y","Mod"],"type":"object"}}`, "lease", "kind")
	add("terminal.release", Domain, Write, "Give back the right to type, so that others can use the terminal.", terminalLeaseFields, "TerminalID", "Owner", "Generation")
	add("terminal.status", Domain, Read, "See if the program in a terminal runs and when it last printed. A quiet program is not always stuck.", `{"id":{"type":"string"}}`, "id")
	add("terminal.process", Domain, Execute, "Stop, resume or kill the program in a terminal, with the lease from terminal.control. The terminal stays open. terminal.status shows the result.", `{"action":{"type":"string","enum":["stop","resume","kill"]},"lease":{"type":"object","additionalProperties":false,"required":["TerminalID","Owner","Generation"],"properties":`+terminalLeaseFields+`}}`, "action", "lease")
	add("terminal.close", Domain, Delete, "Close a terminal and end its program. terminal.list has the id.", `{"id":{"type":"string"}}`, "id")
	add("files.list", Domain, Read, "List one folder of the project.", `{"path":{"type":"string"}}`, "path")
	add("files.read", Domain, Read, "Read a file of the project. operation.output continues a large one.", `{"path":{"type":"string"}}`, "path")
	add("files.search", Domain, Read, "Search text in the files of the project, or names with NamesOnly.", `{"options":{"additionalProperties":false,"properties":{"CaseSensitive":{"type":"boolean"},"IncludeHidden":{"type":"boolean"},"NamesOnly":{"type":"boolean"},"Regex":{"type":"boolean"},"WholeWord":{"type":"boolean"}},"required":["CaseSensitive","Regex","WholeWord","IncludeHidden"],"type":"object"},"query":{"type":"string"}}`, "query", "options")
	add("files.create", Domain, Write, "Make an empty file. It never replaces one.", `{"path":{"type":"string"}}`, "path")
	add("files.rename", Domain, Write, "Rename or move a file or folder to new_path. Open documents follow it.", `{"path":{"type":"string"},"new_path":{"type":"string"}}`, "path", "new_path")
	add("files.delete", Domain, Delete, "Delete a file, or a folder with all that is in it. Local History keeps a copy.", `{"path":{"type":"string"}}`, "path")
	add("code_tools.inventory", Domain, Read, "List the code tools that Crude manages, others that this project uses, and the history of their changes.", `{"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":1000}}`, "offset", "limit")
	add("git.snapshot", Domain, Read, "Read the Git state: the branch and the changed files.", `{}`)
	add("git.commit", Domain, Execute, "Commit the current content of the files in paths, and nothing else that is staged. Paths are files or folders of the workspace. Without paths, commit what is staged. Runs hooks and follows the user's Git settings. Returns the commit.", `{"message":{"type":"string","minLength":1},"paths":{"type":"array","items":{"type":"string"},"maxItems":4096}}`, "message")
	add("git.push", Domain, Execute, "Push the current branch to its upstream, or as a new branch to the only remote. Never forces and never pushes tags. Follows the user's Git settings. Returns what the remote got.", `{}`)
	add("git.lfs", Domain, Execute, "Use installed Git LFS for repository-local setup, downloading current large files, or tracking exact literal repository-relative filenames. Never migrates history or changes global Git settings.", `{"operation":{"type":"string","enum":["install","pull","track"]},"paths":{"type":"array","items":{"type":"string"}}}`, "operation", "paths")
	add("git.review", Domain, Read, "Compare one changed file with its older version. change is an entry of git.snapshot. The result is the comparison for git.stage_reviewed.", `{"change":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"Area":{"minimum":0,"type":"integer"},"Code":{"type":"string"},"Description":{"type":"string"},"Path":{"type":"string"},"Revision":{"type":"string"}},"required":["Path","AbsolutePath","Area","Code","Description"],"type":"object"}}`, "change")
	add("git.stage_reviewed", Domain, Write, "Stage the change that git.review showed. It refuses if the file changed after that.", `{"comparison":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"After":{"contentEncoding":"base64","type":"string"},"AfterMode":{"minimum":0,"type":"integer"},"AfterObject":{"type":"string"},"AfterPresent":{"type":"boolean"},"AfterSize":{"type":"integer"},"Area":{"minimum":0,"type":"integer"},"BaseLabel":{"type":"string"},"Before":{"contentEncoding":"base64","type":"string"},"BeforeMode":{"minimum":0,"type":"integer"},"BeforeObject":{"type":"string"},"BeforePresent":{"type":"boolean"},"BeforeSize":{"type":"integer"},"Binary":{"type":"boolean"},"Deleted":{"type":"boolean"},"Fingerprint":{"type":"string"},"Historical":{"type":"boolean"},"LFS":{"type":"boolean"},"MetadataOnly":{"type":"boolean"},"OriginalPath":{"type":"string"},"Path":{"type":"string"},"RepositoryRoot":{"type":"string"},"TargetLabel":{"type":"string"},"Untracked":{"type":"boolean"}},"required":["Path","AbsolutePath","RepositoryRoot","OriginalPath","BaseLabel","TargetLabel","Before","After","Fingerprint","Area","Binary","Untracked","Deleted","BeforePresent","AfterPresent","BeforeMode","AfterMode","Historical","MetadataOnly","LFS","BeforeSize","AfterSize","BeforeObject","AfterObject"],"type":"object"}}`, "comparison")
	add("git.discard_preview", Domain, Read, "Show what is lost if one change is discarded. change is an entry of git.snapshot. The result is the preview for git.discard_reviewed.", `{"change":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"Area":{"minimum":0,"type":"integer"},"Code":{"type":"string"},"Description":{"type":"string"},"Path":{"type":"string"},"Revision":{"type":"string"}},"required":["Path","AbsolutePath","Area","Code","Description"],"type":"object"}}`, "change")
	add("git.discard_reviewed", Domain, Delete, "Discard the change that git.discard_preview showed. Local History keeps a copy.", `{"preview":{"additionalProperties":false,"properties":{"Comparison":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"After":{"contentEncoding":"base64","type":"string"},"AfterMode":{"minimum":0,"type":"integer"},"AfterObject":{"type":"string"},"AfterPresent":{"type":"boolean"},"AfterSize":{"type":"integer"},"Area":{"minimum":0,"type":"integer"},"BaseLabel":{"type":"string"},"Before":{"contentEncoding":"base64","type":"string"},"BeforeMode":{"minimum":0,"type":"integer"},"BeforeObject":{"type":"string"},"BeforePresent":{"type":"boolean"},"BeforeSize":{"type":"integer"},"Binary":{"type":"boolean"},"Deleted":{"type":"boolean"},"Fingerprint":{"type":"string"},"Historical":{"type":"boolean"},"LFS":{"type":"boolean"},"MetadataOnly":{"type":"boolean"},"OriginalPath":{"type":"string"},"Path":{"type":"string"},"RepositoryRoot":{"type":"string"},"TargetLabel":{"type":"string"},"Untracked":{"type":"boolean"}},"required":["Path","AbsolutePath","RepositoryRoot","OriginalPath","BaseLabel","TargetLabel","Before","After","Fingerprint","Area","Binary","Untracked","Deleted","BeforePresent","AfterPresent","BeforeMode","AfterMode","Historical","MetadataOnly","LFS","BeforeSize","AfterSize","BeforeObject","AfterObject"],"type":"object"}},"required":["Comparison"],"type":"object"}}`, "preview")
	add("history.run_changes", Domain, Read, "List the file changes of one run that Local History recorded. Changes by shell commands and MCP tools are not in it. For a diff, give the operation_id and path from the list.", `{"run_id":{"type":"string","minLength":1,"maxLength":256},"after":{"type":"integer","minimum":0},"operation_id":{"type":"string"},"path":{"type":"string"}}`, "run_id")
	add("history.timeline", Domain, Read, "List the saved versions in Local History.", `{"limit":{"type":"integer","minimum":1,"maximum":32768},"path":{"type":"string"}}`, "limit")
	add("history.plan", Domain, Read, "Show what the restore of a saved version changes. The result has the plan_id for history.apply.", `{"agent_id":{"type":"string"},"message_id":{"type":"string"},"options":{"additionalProperties":false,"properties":{"disable_gitignore":{"type":"boolean"},"extra_ignore_patterns":{"items":{"type":"string"},"type":"array"},"include_paths":{"items":{"type":"string"},"type":"array"},"kind":{"type":"string"},"label":{"type":"string"},"max_file_size":{"type":"integer"},"parent_id":{"type":"string"},"use_gitignore":{"type":"boolean"}},"required":null,"type":"object"},"paths":{"items":{"type":"string"},"type":"array"},"session_id":{"type":"string"},"snapshot_id":{"type":"string"}}`, "snapshot_id", "options")
	add("history.apply", Domain, Write, "Restore the files of a plan from history.plan. choices names each file to restore. A file with a conflict needs Exact true: the saved version then replaces the newer text.", `{"choices":{"items":{"additionalProperties":false,"properties":{"Exact":{"type":"boolean"},"Path":{"type":"string"}},"required":["Path","Exact"],"type":"object"},"type":"array"},"plan_id":{"type":"string"}}`, "plan_id", "choices")
	for _, s := range []struct {
		id, desc, props string
		required        []string
	}{
		{"shell.inspect", "See the window of the person: its tabs and what is shown. Unsent text is left out. Pass next as the arguments for later tabs. include_diagnostics adds the problems of open documents; a missing or old check does not mean that a file is clean.", `{"include_diagnostics":{"type":"boolean"},"tab_offset":{"type":"integer","minimum":0},"revision":{"type":"integer","minimum":1}}`, nil},
		{"shell.controls", "List the buttons, fields and lists that the window shows now. shell.describe_control tells what one of them does.", `{"cursor":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":128}}`, []string{"limit"}},
		{"tree.set_visible", "Show or hide the file tree.", `{"visible":{"type":"boolean"}}`, []string{"visible"}},
		{"tree.set_width", "Set the width of the file tree in columns.", `{"columns":{"type":"integer","minimum":8}}`, []string{"columns"}},
		{"tree.reveal", "Show files or folders in the file tree.", `{"paths":{"type":"array","items":{"type":"string"}}}`, []string{"paths"}},
		{"tree.filter", "Search in the file tree. An empty query ends the search.", `{"query":{"type":"string"}}`, []string{"query"}},
		{"pane.split", "Split the focused pane in two.", `{"direction":{"type":"string","enum":["right","down"]}}`, []string{"direction"}},
		{"pane.merge", "Join all panes into one.", `{}`, nil},
		{"pane.focus", "Move the focus to a pane. shell.inspect has the group_id.", `{"group_id":{"type":"integer"}}`, []string{"group_id"}},
		{"pane.resize", "Move the edge of the focused pane by delta cells.", `{"delta":{"type":"integer","minimum":-1000,"maximum":1000}}`, []string{"delta"}},
		{"tab.select", "Show a tab. shell.inspect has the tab_id.", `{"tab_id":{"type":"integer"}}`, []string{"tab_id"}},
		{"tab.close", "Close a tab. Its work goes on. A document with unsaved changes asks the person first.", `{"tab_id":{"type":"integer"}}`, []string{"tab_id"}},
		{"file.open", "Open a file in the window. The first line and column are 0.", `{"path":{"type":"string"},"line":{"type":"integer","minimum":0},"column":{"type":"integer","minimum":0}}`, []string{"path"}},
		{"editor.navigate", "Move the caret of the focused editor. The first line and column are 0.", `{"line":{"type":"integer","minimum":0},"column":{"type":"integer","minimum":0}}`, []string{"line", "column"}},
		{"editor.select", "Select text in the focused editor. The first line and column are 0.", `{"line":{"type":"integer","minimum":0},"column":{"type":"integer","minimum":0},"end_line":{"type":"integer","minimum":0},"end_column":{"type":"integer","minimum":0}}`, []string{"line", "column", "end_line", "end_column"}},
		{"terminal.open", "Open a terminal in the window. resource_ids[0] is its ID. To type into it, use terminal.control with take_over. terminal.create makes a terminal without a window.", `{}`, nil},
		{"terminal.show", "Show a terminal in the window. terminal.list has the id.", `{"id":{"type":"string"}}`, []string{"id"}},
		{"terminal.hide", "Hide the terminal area. The terminals go on.", `{}`, nil},
		{"terminal.resize_dock", "Set the height of the terminal area in rows.", `{"rows":{"type":"integer","minimum":1}}`, []string{"rows"}},
		{"panel.show", "Show a panel of the terminal area by its ID.", `{"id":{"type":"string"}}`, []string{"id"}},
		{"panel.hide", "Hide the panel.", `{}`, nil},
		{"settings.open", "Show Settings to the person.", `{"scope":{"type":"string","enum":["application","workspace","session"]}}`, []string{"scope"}},
		{"settings.account", "Ask the user to add, edit or remove an account. This window opens the account editor or the removal question; only the user enters keys, signs in and confirms. The call does not wait: check accounts.list later. A saved account's server and sign-in are not set here.", `{"action":{"type":"string","enum":["add","edit","remove"]},"id":{"type":"string","description":"Account ID from accounts.list, for edit and remove."},"connection":{"type":"string","description":"Connection type ID for add. Omit to let the user choose."},"name":{"type":"string","description":"Suggested account name."},"url":{"type":"string","description":"Server address, only for a custom or keyless connection."},"api_standard":{"type":"string","description":"API format, only for a custom connection."}}`, []string{"action"}},
		{"shell.describe_control", "See what one action on a control of shell.controls does. The result has the expected_action for shell.control.", `{"component_id":{"type":"string"},"operation":{"type":"object","properties":{"verb":{"type":"string"},"value":{},"item_id":{"type":"string"},"offset":{"type":"integer"},"secondary_offset":{"type":"integer"},"start":{"type":"integer"},"end":{"type":"integer"},"fraction":{"type":"number"}},"required":["verb"],"additionalProperties":false}}`, []string{"component_id", "operation"}},
	} {
		effect := Write
		if strings.HasPrefix(s.id, "shell.") {
			effect = Read
		}
		if s.id == "terminal.open" {
			effect = Execute
		}
		add(s.id, Shell, effect, s.desc, s.props, s.required...)
	}
	// This discovery-only descriptor is deliberately unresolved. It must be
	// replaced by shell.describe_control's exact descriptor before validation.
	add("shell.control", Shell, Effect(""), "Use one control of the window: press it, select in it or change it. First ask shell.describe_control; pass the same component_id and operation and its expected_action.", `{"component_id":{"type":"string"},"operation":{"type":"object","properties":{"verb":{"type":"string"},"value":{},"item_id":{"type":"string"},"offset":{"type":"integer","minimum":0},"secondary_offset":{"type":"integer","minimum":0},"start":{"type":"integer","minimum":0},"end":{"type":"integer","minimum":0},"fraction":{"type":"number","minimum":0,"maximum":1}},"required":["verb"],"additionalProperties":false},"expected_action":{"type":"string"}}`, "component_id", "operation", "expected_action")
	out = append(out, ProductCommands()...)
	out = append(out, DiagnosticCommands()...)
	for _, restart := range []struct {
		id, description, properties string
		effect                      Effect
		required                    []string
	}{
		{"core.restart", "Restart Crude with a new build when this run has ended. The answer says that the restart is planned, not that it happened. No run is stopped.", `{"executable":{"type":"string","minLength":1},"sha256":{"type":"string","pattern":"^[a-f0-9]{64}$"},"goal_id":{"type":"string","minLength":1},"delay_seconds":{"type":"integer","minimum":0,"maximum":300}}`, Execute, []string{"executable", "sha256", "goal_id", "delay_seconds"}},
		{"core.restart.inspect", "Read the state of a planned restart.", `{"operation_id":{"type":"string","minLength":1}}`, Read, []string{"operation_id"}},
		{"core.restart.cancel", "Cancel a planned restart. The session and its drafts stay.", `{"operation_id":{"type":"string","minLength":1}}`, Write, []string{"operation_id"}},
	} {
		add(restart.id, Shell, restart.effect, restart.description, restart.properties, restart.required...)
		out[len(out)-1].Requires = Requirements{Session: true, Revision: restart.effect != Read, OpenEpoch: restart.effect != Read}
	}
	return out
})
