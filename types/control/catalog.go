package control

import (
	"crude/agent/worktree"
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
	add("lsp.recheck", Domain, Execute, "Ask the running language servers for fresh results without restarting them, as Problems Refresh does: open files are sent again, pull servers report again, files with problems are named to their server and Crude checks closed files again. Only failed servers restart. Results show freshness rechecking until replaced; read diagnostics.workspace again for them.", `{}`)
	add("lsp.restart", Domain, Execute, "Restart one language server by its exact ID from diagnostics.workspace page.view=lsp, or use all to restart every server. Use it for a failed server or one that keeps a wrong result after lsp.recheck; a restart discards the server's index. Commits the restart request, not successful initialization. Read diagnostics.workspace again for results. Does not change launch settings or workspace trust.", `{"server":{"type":"string","description":"Exact server ID from the lsp view, or all."}}`, "server")
	add("settings.get", Domain, Read, "Inspect settings. No arguments: overview and sections. Use path (editor, agents.Categories, safety.auto_permission) or query (auto review, model, tab size). Pass next as arguments for more. With scope session and target.session_id, inspect model and account settings of another open non-Incognito session in this workspace.", `{"scope":{"type":"string","enum":["application","workspace","session"],"description":"Defaults to effective workspace settings."},"path":{"type":"string"},"query":{"type":"string"},"cursor":{"type":"string"}}`)
	add("settings.fields", Domain, Read, "Discover exact ordinary JSON field paths, redacted values, schemas, ownership and revisions. Echo cursor for the next bounded page.", `{"scope":{"type":"string","enum":["application","workspace","session"]},"prefix":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":128},"cursor":{"type":"string"}}`, "scope", "limit")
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
	add("execution.selection", Domain, Read, "Read the exact session's persisted next-input execution selection. Requires target.session_id; no resource target.", `{}`)
	out[len(out)-1].Requires.Session = true
	add("execution.select", Domain, Write, "Select execution for future input in target.session_id; never moves live runs or queued input. Resource target must equal id, including empty id for shared execution. expected_revision fences the persisted session selection.", `{"id":{"type":"string","description":"Exact ready execution ID, or empty for shared logical workspace."},"expected_revision":{"type":"integer","minimum":0}}`, "id", "expected_revision")
	out[len(out)-1].Requires.Session = true
	for _, id := range []string{"execution.list", "execution.integrations", "execution.create", "execution.inspect", "execution.review", "execution.apply", "execution.keep", "execution.cleanup", "execution.reconcile", "execution.settle", "execution.undo", "execution.recover"} {
		effect := Read
		props := `{}`
		required := []string(nil)
		const page = `"cursor":{"type":"string","description":"next_cursor of the previous page; omit for the first page."},"limit":{"type":"integer","minimum":1,"maximum":128,"description":"Most records in one page; each page also stays inside the 64 KiB result bound."}`
		switch id {
		case "execution.list", "execution.integrations":
			props = `{` + page + `}`
		case "execution.create":
			effect = Execute
			props = `{"mode":{"type":"string","enum":["auto","shared","worktree"]},"base_commit":{"type":"string"},"independent":{"type":"boolean"},"include_ignored":{"type":"array","items":{"type":"string"}}}`
			required = []string{"mode"}
		case "execution.apply":
			raw, _ := json.Marshal(map[string]any{"plan": StructSchema(reflect.TypeFor[worktree.PlanDelta]())})
			props, required, effect = string(raw), []string{"plan"}, Write
		case "execution.undo", "execution.recover":
			props, required, effect = `{"operation_id":{"type":"string"}}`, []string{"operation_id"}, Write
		case "execution.inspect":
			props, required = `{"id":{"type":"string"}}`, []string{"id"}
		case "execution.reconcile":
			props, required, effect = `{"id":{"type":"string"}}`, []string{"id"}, Write
		case "execution.settle":
			props, required, effect = `{"id":{"type":"string"},"session_id":{"type":"string"},"agent_id":{"type":"string"},"recovery_id":{"type":"string"},"recovery_generation":{"type":"integer","minimum":1}}`, []string{"id", "session_id", "agent_id", "recovery_id", "recovery_generation"}, Write
		case "execution.review":
			props, required = `{"id":{"type":"string"},"discard":{"type":"boolean","description":"Review only the source for discard, even if destination changes conflict. plan.discard_digest covers HEAD and ignored-file bytes."},"replace":{"type":"array","items":{"type":"string"},"description":"Paths whose worktree version is used although the project changed the same lines. First put the newer text of the project into them."},`+page+`}`, []string{"id"}
		case "execution.keep":
			props, required, effect = `{"id":{"type":"string"},"keep":{"type":"boolean","description":"True retains intentionally, false clears Keep so the parent can clean up."}}`, []string{"id", "keep"}, Write
		case "execution.cleanup":
			props, required, effect = `{"id":{"type":"string"},"discard":{"type":"boolean","description":"Archive and remove an unwanted result without integrating it. Active pins still block."},"digest":{"type":"string","description":"Required for discard: plan.discard_digest from execution.review with discard=true."}}`, []string{"id"}, Delete
		}
		description := "Managed execution through accepted documents and Local History. Any workspace agent may inspect/review and clean settled work; active work and recovery remain protected. Exact resource target matches id, plan.context_id or operation_id. Owner is gateway attribution."
		switch id {
		case "execution.create":
			description = "Make your own worktree with mode worktree: a separate copy of the project with its uncommitted files. The result's root is its folder; use it as cwd and in absolute paths. Finish with execution.review, execution.apply and execution.cleanup, in this run or later, or give the id to another agent."
		case "execution.review":
			description = "Returns plan (pass it unchanged to execution.apply, or use plan.discard_digest for a discard cleanup), summary counts, and one page of changed paths with type, mode, hash and size. Follow next_cursor for more paths of the same review. File bytes are not returned; read them in the execution root. plan.links names changed symbolic links, which apply leaves out. " + description
		case "execution.list":
			description = "Lists compact identity, roots, readiness, pins and storage. Follow next_cursor for more. " + description
		case "execution.integrations":
			description = "Lists integration journal entries (state, receipt, plan token and change count) without file bytes. Follow next_cursor for more. " + description
		case "execution.apply":
			description = "Takes the plan from execution.review, unchanged. The owner reloads the full reviewed plan and rechecks source and destination before it writes. " + description
		}
		if id == "execution.reconcile" {
			description = "Release only execution pins proven stale by exact terminal runs, no live local work and no recovery/queued/selected references. Returns released pins and retained reasons; never kills agents or deletes worktrees."
		}
		if id == "execution.settle" {
			description = "Explicitly cancel one exact parked recovery retaining this execution, including another parent's abandoned task. Use only after deciding the work is unwanted. Open its owning root session with session.open first if cold. Refuses live/replaced/unrelated incidents. Preserves recovery history; never deletes a checkout. Then reconcile, review and cleanup."
		}
		add(id, Domain, effect, description, props, required...)
		// Every command on one execution or operation names it as the exact
		// resource target too; discovery shows that before the first call.
		out[len(out)-1].Requires.Resource = id != "execution.list" && id != "execution.integrations" && id != "execution.create"
	}
	for _, id := range []string{"settings.set", "settings.reset"} {
		props := `{"scope":{"type":"string","enum":["application","workspace","session"]},"path":{"type":"string","description":"Exact dot-separated JSON field path. Reset removes only this field's override; application reset uses shipped defaults."}`
		required := []string{"scope", "path"}
		if id == "settings.set" {
			props += `,"value":{"description":"JSON value of the field's exact current Go JSON type; unknown nested fields are rejected."}`
			required = append(required, "value")
		}
		add(id, Domain, Write, "Explicit single-field settings operation: last write wins; unspecified fields inherit. Authority and account entities are not editable here. Use openrouter.* for OpenRouter routing rules and capabilities.* for MCP connections and their secrets.", props+`}`, required...)
	}
	add("accounts.list", Domain, Read, "List saved accounts without keys or tokens: name, connection type, whether credentials are saved and what removing each account changes. connections lists the types that settings.account can add.", `{}`)
	add("session.list", Domain, Read, "List saved sessions without starting model work.", `{}`)
	add("operation.receipt", Domain, Read, "Observe the original domain or shell mutation receipt owned by this exact caller. Never replay uncertain effects.", `{"request_id":{"type":"string"}}`, "request_id")
	add("session.create", Domain, Execute, "Create a session through the core lifecycle owner; does not submit input.", `{}`)
	add("session.clear_preview", Domain, Read, "Preview clearing an exact idle or saved session with current Application settings. Returns a token for the exact review.", `{"session_id":{"type":"string"}}`, "session_id")
	add("session.clear", Domain, Delete, "Permanently clear the idle or saved session reviewed by session.clear_preview. Use its exact token; this does not delete project files. Settle active work and recovery first.", `{"session_id":{"type":"string"},"token":{"type":"string"}}`, "session_id", "token")
	add("history.saved_prompts", Domain, Read, "List the application’s saved prompts across projects. Search by prompt text or project. This is separate from transcripts. Use next_offset to continue.", `{"query":{"type":"string"},"offset":{"type":"integer","minimum":0}}`)
	add("history.remove_saved_prompt", Domain, Delete, "Remove one exact saved prompt and the memories attributed to it. Keep the conversation. Get the ID from history.saved_prompts.", `{"id":{"type":"string"}}`, "id")
	add("session.open", Domain, Execute, "Passively open the exact saved session through the lifecycle owner.", `{"session_id":{"type":"string"}}`, "session_id")
	add("document.open", Domain, Read, "Open a shared document view for the trusted caller owner.", `{"path":{"type":"string"}}`, "path")
	add("document.new", Domain, Write, "Create a recoverable unnamed document with the effective new-file encoding. Does not create a disk file.", `{}`)
	add("document.open_untitled", Domain, Read, "Open an exact retained unnamed document identity.", `{"id":{"type":"string"}}`, "id")
	add("document.save_untitled", Domain, Write, "Save an unnamed document to a new file at its exact revision. Never replaces an existing file. Encoding is empty for UTF-8, utf-8-bom, utf-16-le or utf-16-be.", `{"id":{"type":"string"},"revision":{"type":"integer","minimum":1},"directory":{"type":"string"},"name":{"type":"string"},"encoding":{"type":"string","enum":["","utf-8-bom","utf-16-le","utf-16-be"]}}`, "id", "revision", "directory", "name", "encoding")
	add("notebook.events", Domain, Read, "Read or wait once for up to 64 kernel events for a shared document ID. Use kernel_id, generation and after from notebook.status (or zero after for retained history). Continue with next; truncated means events were lost. Use notebook.read for output.", `{"id":{"type":"string"},"kernel_id":{"type":"string"},"generation":{"type":"integer","minimum":1},"after":{"type":"integer","minimum":0},"wait_ms":{"type":"integer","minimum":0,"maximum":20000}}`, "id", "kernel_id", "generation", "after")
	const notebookID = `"id":{"type":"string"},"revision":{"type":"integer","minimum":0}`
	const cellFields = notebookID + `,"cell":{"type":"string"}`
	add("notebook.inspect", Domain, Read, "List cells of the shared Jupyter document from document.open or notebook.list. Offset is zero-based; echo revision with next as offset.", `{`+notebookID+`,"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":128}}`, "id")
	add("notebook.read", Domain, Read, "Read cell source by cell key at the inspected revision. Supply zero-based output to read a stream, traceback or plain text and available formats. Optionally select mime for raw content (images are base64 except SVG). Continue at next byte offset.", `{`+cellFields+`,"output":{"type":"integer","minimum":0},"mime":{"type":"string"},"offset":{"type":"integer","minimum":0}}`, "id", "revision", "cell")
	add("notebook.edit", Domain, Write, "Edit one cell at the inspected revision as one author Undo group. Supply source for replace, source and type for insert, type for set_type, zero-based to for move. Use empty cell with insert_after in an empty notebook. Does not run or save. Inspect again before another edit.", `{`+cellFields+`,"action":{"type":"string","enum":["replace","insert_before","insert_after","move","delete","set_type","clear_outputs"]},"source":{"type":"string"},"type":{"type":"string","enum":["code","markdown","raw"]},"to":{"type":"integer","minimum":0}}`, "id", "revision", "cell", "action")
	add("document.read", Domain, Read, "Read authoritative shared text and revision.", `{"id":{"type":"string"}}`, "id")
	add("document.reload", Domain, Write, "Replace shared text with the saved file, detecting its Unicode BOM. Writes no disk bytes. Replaced text stays in author undo. Requires the exact current revision.", `{"id":{"type":"string"},"revision":{"type":"integer","minimum":1}}`, "id", "revision")
	add("document.edit", Domain, Write, "Apply exact revision-fenced edits as one author undo group.", `{"edits":{"items":{"additionalProperties":false,"properties":{"End":{"type":"integer"},"Start":{"type":"integer"},"Text":{"type":"string"}},"required":["Start","End","Text"],"type":"object"},"type":"array"},"group":{"type":"string"},"id":{"type":"string"},"revision":{"minimum":0,"type":"integer"}}`, "id", "revision", "edits")
	add("document.save", Domain, Write, "Save the exact revision. Omit encoding to preserve it; an explicit encoding converts the text without changing line endings and retains the old file in Local History.", `{"id":{"type":"string"},"revision":{"type":"integer","minimum":0},"reason":{"type":"string"},"encoding":{"type":"string","enum":["","utf-8-bom","utf-16-le","utf-16-be"]}}`, "id", "revision")
	for _, id := range []string{"document.undo", "document.redo", "document.format"} {
		add(id, Domain, Write, "Use the shared document's exact current revision and trusted author owner.", `{"id":{"type":"string"},"revision":{"type":"integer","minimum":0},"reason":{"type":"string"}}`, "id", "revision")
	}
	add("agent.elevate", Domain, Execute, "Request administrator or root rights for your shell until revoked or terminated. Only a person can approve. Returns a background job; keep working until its outcome arrives.", `{}`)
	add("terminal.elevate", Domain, Execute, "Request a new retained administrator or root terminal. The job reports the terminal ID after approval. Do not send passwords.", `{}`)
	add("terminal.run_as", Domain, Execute, "Request a new retained terminal as the named user. The user signs in on the host. The job reports the terminal ID.", `{"account":{"type":"string","minLength":1}}`, "account")
	add("terminal.list", Domain, Read, "List retained terminals.", `{}`)
	add("terminal.create", Domain, Execute, "Create a retained terminal using the exact typed launch options.", `{"Args":{"items":{"type":"string"},"type":"array"},"CWD":{"type":"string"},"Cols":{"type":"integer"},"Command":{"type":"string"},"Rows":{"type":"integer"},"Title":{"type":"string"}}`)
	add("terminal.rows", Domain, Read, "Read retained terminal rows as plain text lines with the cursor and screen state. start -1 reads the live screen; 0 is the oldest retained row. Set styles for compact color and emphasis runs. If More is set, continue at NextStart with NextTextOffset.", `{"count":{"type":"integer","minimum":1,"maximum":128},"id":{"type":"string"},"start":{"type":"integer","minimum":-1},"text_offset":{"type":"integer","minimum":0},"styles":{"type":"boolean"},"history_epoch":{"type":"integer","minimum":0},"history_base":{"type":"integer","minimum":0}}`, "id", "start", "count")
	add("terminal.output", Domain, Read, "Read original terminal output, including text no longer on the screen. Continue with next as after. A gap means older output was not retained.", `{"id":{"type":"string"},"after":{"type":"integer","minimum":0},"from":{"type":"string","description":"Inclusive RFC 3339 time."},"until":{"type":"string","description":"Exclusive RFC 3339 time."}}`, "id")
	add("terminal.wait", Domain, Read, "Wait once for text, a regular expression, a quiet interval, or exit. Use each terminal's latest output sequence in after to include output that arrived before this wait.", `{"ids":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":16},"after":{"type":"object","additionalProperties":{"type":"integer","minimum":0}},"text":{"type":"string","maxLength":512},"pattern":{"type":"string","maxLength":512},"quiet_ms":{"type":"integer","minimum":1,"maximum":60000},"exit":{"type":"boolean"},"timeout_ms":{"type":"integer","minimum":1,"maximum":60000}}`, "ids", "timeout_ms")
	add("terminal.control", Domain, Write, "Acquire the input lease for terminal.input. Fails while a window or agent holds it unless take_over is set.", `{"id":{"type":"string"},"take_over":{"type":"boolean","description":"Take input control from the current holder; its next input fails."}}`, "id")
	const terminalLeaseFields = `{"Generation":{"minimum":0,"type":"integer"},"Owner":{"additionalProperties":false,"properties":{"ClientID":{"type":"string"},"Epoch":{"minimum":0,"type":"integer"}},"required":["ClientID","Epoch"],"type":"object"},"TerminalID":{"type":"string"}}`
	add("terminal.input", Domain, Execute, "Send input with the exact lease from terminal.control. kind text types data as keystrokes (end a command with \\r to press Enter); paste uses the terminal's paste mode; key sends one key. Sequence sends text, keys, or control bytes together without other input between them.", `{"data":{"contentEncoding":"base64","type":"string","description":"Bytes for text, paste and rename."},"focused":{"type":"boolean"},"key":{"additionalProperties":false,"properties":{"Code":{"type":"integer"},"Mod":{"minimum":0,"type":"integer"},"Text":{"type":"string"}},"required":["Code","Text","Mod"],"type":"object"},"text":{"type":"string","description":"Plain text for kind text. Use \r to press Enter."},"parts":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"object","additionalProperties":false,"required":["kind"],"properties":{"kind":{"type":"string","enum":["text","key","raw"]},"text":{"type":"string"},"data":{"type":"string","contentEncoding":"base64"},"key":{"additionalProperties":false,"properties":{"Code":{"type":"integer"},"Mod":{"minimum":0,"type":"integer"},"Text":{"type":"string"}},"required":["Code","Text","Mod"],"type":"object"}}}},"kind":{"type":"string","enum":["text","key","paste","mouse","focus","rename","clear","sequence"]},"lease":{"additionalProperties":false,"properties":`+terminalLeaseFields+`,"required":["TerminalID","Owner","Generation"],"type":"object"},"mouse":{"additionalProperties":false,"properties":{"Action":{"minimum":0,"type":"integer"},"Button":{"minimum":0,"type":"integer"},"Mod":{"minimum":0,"type":"integer"},"X":{"type":"integer"},"Y":{"type":"integer"}},"required":["Action","Button","X","Y","Mod"],"type":"object"}}`, "lease", "kind")
	add("terminal.release", Domain, Write, "Release your exact input lease so the next controller can acquire this terminal without takeover.", terminalLeaseFields, "TerminalID", "Owner", "Generation")
	add("terminal.status", Domain, Read, "Read the terminal child state and the last output time. A live child with no output is not necessarily hung.", `{"id":{"type":"string"}}`, "id")
	add("terminal.process", Domain, Execute, "Stop, resume, or kill the terminal child under the exact input lease. The terminal stays open. Use terminal.wait or terminal.status to confirm exit.", `{"action":{"type":"string","enum":["stop","resume","kill"]},"lease":{"type":"object","additionalProperties":false,"required":["TerminalID","Owner","Generation"],"properties":`+terminalLeaseFields+`}}`, "action", "lease")
	add("terminal.close", Domain, Delete, "Close the exact retained terminal and its PTY by id (from terminal.open/terminal.create resource_ids or terminal.list); every shell unmounts it.", `{"id":{"type":"string"}}`, "id")
	add("files.list", Domain, Read, "List one workspace directory; rejects symlink/escaping paths.", `{"new_path":{"type":"string"},"path":{"type":"string"}}`, "path")
	add("files.read", Domain, Read, "Read a file chunk; continuation must echo the exact digest.", `{"digest":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":32768},"offset":{"type":"integer"},"path":{"type":"string"}}`, "path", "offset", "limit")
	add("files.search", Domain, Read, "Search workspace files with the typed project search options.", `{"options":{"additionalProperties":false,"properties":{"CaseSensitive":{"type":"boolean"},"IncludeHidden":{"type":"boolean"},"NamesOnly":{"type":"boolean"},"Regex":{"type":"boolean"},"WholeWord":{"type":"boolean"}},"required":["CaseSensitive","Regex","WholeWord","IncludeHidden"],"type":"object"},"query":{"type":"string"}}`, "query", "options")
	for _, id := range []string{"files.create", "files.rename", "files.delete"} {
		effect := Write
		if id == "files.delete" {
			effect = Delete
		}
		add(id, Domain, effect, "Workspace file operation through shared document and Local History owners.", `{"path":{"type":"string"},"new_path":{"type":"string"}}`, "path")
	}
	add("code_tools.inventory", Domain, Read, "Read managed code tools, current workspace unmanaged tools and a bounded history page.", `{"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":1000}}`, "offset", "limit")
	add("git.snapshot", Domain, Read, "Read the core Git snapshot.", `{}`)
	add("git.commit", Domain, Execute, "Commit the current content of the files in paths, and nothing else that is staged. Paths are files or folders of the workspace. Without paths, commit what is staged. Runs hooks and follows the user's Git settings. Returns the commit.", `{"message":{"type":"string","minLength":1},"paths":{"type":"array","items":{"type":"string"},"maxItems":4096}}`, "message")
	add("git.push", Domain, Execute, "Push the current branch to its upstream, or as a new branch to the only remote. Never forces and never pushes tags. Follows the user's Git settings. Returns what the remote got.", `{}`)
	add("git.lfs", Domain, Execute, "Use installed Git LFS for repository-local setup, downloading current large files, or tracking exact literal repository-relative filenames. Never migrates history or changes global Git settings.", `{"operation":{"type":"string","enum":["install","pull","track"]},"paths":{"type":"array","items":{"type":"string"}}}`, "operation", "paths")
	add("git.review", Domain, Read, "Compare the exact selected Git change before mutation.", `{"change":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"Area":{"minimum":0,"type":"integer"},"Code":{"type":"string"},"Description":{"type":"string"},"Path":{"type":"string"},"Revision":{"type":"string"}},"required":["Path","AbsolutePath","Area","Code","Description"],"type":"object"}}`, "change")
	add("git.stage_reviewed", Domain, Write, "Stage only the reviewed comparison with current preimage checks.", `{"comparison":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"After":{"contentEncoding":"base64","type":"string"},"AfterMode":{"minimum":0,"type":"integer"},"AfterObject":{"type":"string"},"AfterPresent":{"type":"boolean"},"AfterSize":{"type":"integer"},"Area":{"minimum":0,"type":"integer"},"BaseLabel":{"type":"string"},"Before":{"contentEncoding":"base64","type":"string"},"BeforeMode":{"minimum":0,"type":"integer"},"BeforeObject":{"type":"string"},"BeforePresent":{"type":"boolean"},"BeforeSize":{"type":"integer"},"Binary":{"type":"boolean"},"Deleted":{"type":"boolean"},"Fingerprint":{"type":"string"},"Historical":{"type":"boolean"},"LFS":{"type":"boolean"},"MetadataOnly":{"type":"boolean"},"OriginalPath":{"type":"string"},"Path":{"type":"string"},"RepositoryRoot":{"type":"string"},"TargetLabel":{"type":"string"},"Untracked":{"type":"boolean"}},"required":["Path","AbsolutePath","RepositoryRoot","OriginalPath","BaseLabel","TargetLabel","Before","After","Fingerprint","Area","Binary","Untracked","Deleted","BeforePresent","AfterPresent","BeforeMode","AfterMode","Historical","MetadataOnly","LFS","BeforeSize","AfterSize","BeforeObject","AfterObject"],"type":"object"}}`, "comparison")
	add("git.discard_preview", Domain, Read, "Preview exact discard consequences.", `{"change":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"Area":{"minimum":0,"type":"integer"},"Code":{"type":"string"},"Description":{"type":"string"},"Path":{"type":"string"},"Revision":{"type":"string"}},"required":["Path","AbsolutePath","Area","Code","Description"],"type":"object"}}`, "change")
	add("git.discard_reviewed", Domain, Delete, "Apply the exact reviewed discard with mandatory safety history.", `{"preview":{"additionalProperties":false,"properties":{"Comparison":{"additionalProperties":false,"properties":{"AbsolutePath":{"type":"string"},"After":{"contentEncoding":"base64","type":"string"},"AfterMode":{"minimum":0,"type":"integer"},"AfterObject":{"type":"string"},"AfterPresent":{"type":"boolean"},"AfterSize":{"type":"integer"},"Area":{"minimum":0,"type":"integer"},"BaseLabel":{"type":"string"},"Before":{"contentEncoding":"base64","type":"string"},"BeforeMode":{"minimum":0,"type":"integer"},"BeforeObject":{"type":"string"},"BeforePresent":{"type":"boolean"},"BeforeSize":{"type":"integer"},"Binary":{"type":"boolean"},"Deleted":{"type":"boolean"},"Fingerprint":{"type":"string"},"Historical":{"type":"boolean"},"LFS":{"type":"boolean"},"MetadataOnly":{"type":"boolean"},"OriginalPath":{"type":"string"},"Path":{"type":"string"},"RepositoryRoot":{"type":"string"},"TargetLabel":{"type":"string"},"Untracked":{"type":"boolean"}},"required":["Path","AbsolutePath","RepositoryRoot","OriginalPath","BaseLabel","TargetLabel","Before","After","Fingerprint","Area","Binary","Untracked","Deleted","BeforePresent","AfterPresent","BeforeMode","AfterMode","Historical","MetadataOnly","LFS","BeforeSize","AfterSize","BeforeObject","AfterObject"],"type":"object"}},"required":["Comparison"],"type":"object"}}`, "preview")
	add("history.run_changes", Domain, Read, "Read Local History file operation receipts for an exact run in the authorised checkout. Opaque shell and MCP writes are not included. To read a retained diff, supply its exact operation_id and path from the list. Does not read the current file or restore anything.", `{"run_id":{"type":"string","minLength":1,"maxLength":256},"after":{"type":"integer","minimum":0},"operation_id":{"type":"string"},"path":{"type":"string"}}`, "run_id")
	add("history.timeline", Domain, Read, "Read bounded Local History entries.", `{"limit":{"type":"integer","minimum":1,"maximum":32768},"path":{"type":"string"}}`, "limit")
	add("history.plan", Domain, Read, "Build an immutable restore preview for a selected snapshot.", `{"agent_id":{"type":"string"},"message_id":{"type":"string"},"options":{"additionalProperties":false,"properties":{"disable_gitignore":{"type":"boolean"},"extra_ignore_patterns":{"items":{"type":"string"},"type":"array"},"include_paths":{"items":{"type":"string"},"type":"array"},"kind":{"type":"string"},"label":{"type":"string"},"max_file_size":{"type":"integer"},"parent_id":{"type":"string"},"use_gitignore":{"type":"boolean"}},"required":null,"type":"object"},"paths":{"items":{"type":"string"},"type":"array"},"session_id":{"type":"string"},"snapshot_id":{"type":"string"}}`, "snapshot_id", "options")
	add("history.apply", Domain, Write, "Apply the exact immutable restore plan and explicit conflict choices.", `{"choices":{"items":{"additionalProperties":false,"properties":{"Exact":{"type":"boolean"},"Path":{"type":"string"}},"required":["Path","Exact"],"type":"object"},"type":"array"},"plan_id":{"type":"string"}}`, "plan_id", "choices")
	for _, s := range []struct {
		id, desc, props string
		required        []string
	}{
		{"shell.inspect", "Inspect tabs of the originating shell without private drafts. Pass next as arguments for later tabs. Include document diagnostics to see which open revisions have reported problems. Missing or out-of-date checks do not mean the file is clean.", `{"include_diagnostics":{"type":"boolean"},"tab_offset":{"type":"integer","minimum":0},"revision":{"type":"integer","minimum":1}}`, nil},
		{"shell.controls", "Inspect bounded semantic control nodes.", `{"cursor":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":128}}`, []string{"limit"}},
		{"tree.set_visible", "Set this shell's tree visibility.", `{"visible":{"type":"boolean"}}`, []string{"visible"}},
		{"tree.set_width", "Set tree width in terminal columns.", `{"columns":{"type":"integer","minimum":8}}`, []string{"columns"}},
		{"tree.reveal", "Reveal exact workspace paths in this shell.", `{"paths":{"type":"array","items":{"type":"string"}}}`, []string{"paths"}},
		{"tree.filter", "Set this shell's file tree query.", `{"query":{"type":"string"}}`, []string{"query"}},
		{"pane.split", "Split the focused main pane.", `{"direction":{"type":"string","enum":["right","down"]}}`, []string{"direction"}},
		{"pane.merge", "Merge this shell's main panes.", `{}`, nil},
		{"pane.focus", "Focus an exact inspected group.", `{"group_id":{"type":"integer"}}`, []string{"group_id"}},
		{"pane.resize", "Resize the focused containing split.", `{"delta":{"type":"integer","minimum":-1000,"maximum":1000}}`, []string{"delta"}},
		{"tab.select", "Select an exact inspected tab.", `{"tab_id":{"type":"integer"}}`, []string{"tab_id"}},
		{"tab.close", "Close/minimize a tab; dirty documents retain their decision flow.", `{"tab_id":{"type":"integer"}}`, []string{"tab_id"}},
		{"file.open", "Open a file in this shell; positions are zero-based.", `{"path":{"type":"string"},"line":{"type":"integer","minimum":0},"column":{"type":"integer","minimum":0}}`, []string{"path"}},
		{"editor.navigate", "Navigate the focused editor, zero-based.", `{"line":{"type":"integer","minimum":0},"column":{"type":"integer","minimum":0}}`, []string{"line", "column"}},
		{"editor.select", "Select a zero-based editor range.", `{"line":{"type":"integer","minimum":0},"column":{"type":"integer","minimum":0},"end_line":{"type":"integer","minimum":0},"end_column":{"type":"integer","minimum":0}}`, []string{"line", "column", "end_line", "end_column"}},
		{"terminal.open", "Create and mount a terminal in this shell. Use resource_ids[0] to read this terminal. To type into its mounted view, request terminal.control with take_over. To create an unmounted terminal, use terminal.create.", `{}`, nil},
		{"terminal.show", "Show an exact retained terminal.", `{"id":{"type":"string"}}`, []string{"id"}},
		{"terminal.hide", "Hide the terminal dock without closing its PTY.", `{}`, nil},
		{"terminal.resize_dock", "Set dock rows within current shell geometry.", `{"rows":{"type":"integer","minimum":1}}`, []string{"rows"}},
		{"panel.show", "Show an existing workspace panel.", `{"id":{"type":"string"}}`, []string{"id"}},
		{"panel.hide", "Hide the workspace panel.", `{}`, nil},
		{"settings.open", "Open native settings in this shell.", `{"scope":{"type":"string","enum":["application","workspace","session"]}}`, []string{"scope"}},
		{"settings.account", "Ask the user to add, edit or remove an account. This window opens the account editor or the removal question; only the user enters keys, signs in and confirms. The call does not wait: check accounts.list later. A saved account's server and sign-in are not set here.", `{"action":{"type":"string","enum":["add","edit","remove"]},"id":{"type":"string","description":"Account ID from accounts.list, for edit and remove."},"connection":{"type":"string","description":"Connection type ID for add. Omit to let the user choose."},"name":{"type":"string","description":"Suggested account name."},"url":{"type":"string","description":"Server address, only for a custom or keyless connection."},"api_standard":{"type":"string","description":"API format, only for a custom connection."}}`, []string{"action"}},
		{"shell.describe_control", "Resolve exact control action effects before authorization.", `{"component_id":{"type":"string"},"operation":{"type":"object","properties":{"verb":{"type":"string"},"value":{},"item_id":{"type":"string"},"offset":{"type":"integer"},"secondary_offset":{"type":"integer"},"start":{"type":"integer"},"end":{"type":"integer"},"fraction":{"type":"number"}},"required":["verb"],"additionalProperties":false}}`, []string{"component_id", "operation"}},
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
	add("shell.control", Shell, Effect(""), "Unresolved action: resolve its exact owner effect before admission.", `{"component_id":{"type":"string"},"operation":{"type":"object","properties":{"verb":{"type":"string"},"value":{},"item_id":{"type":"string"},"offset":{"type":"integer","minimum":0},"secondary_offset":{"type":"integer","minimum":0},"start":{"type":"integer","minimum":0},"end":{"type":"integer","minimum":0},"fraction":{"type":"number","minimum":0,"maximum":1}},"required":["verb"],"additionalProperties":false},"expected_action":{"type":"string"}}`, "component_id", "operation", "expected_action")
	out = append(out, ProductCommands()...)
	out = append(out, DiagnosticCommands()...)
	for _, restart := range []struct {
		id, description, properties string
		effect                      Effect
		required                    []string
	}{
		{"core.restart", "Schedule an exact-image restart in this original local terminal after the source root finishes naturally. Committed means scheduled, not restarted. Requires exact shell, session, revision and open epoch; never stops a run.", `{"executable":{"type":"string","minLength":1},"sha256":{"type":"string","pattern":"^[a-f0-9]{64}$"},"goal_id":{"type":"string","minLength":1},"delay_seconds":{"type":"integer","minimum":0,"maximum":300}}`, Execute, []string{"executable", "sha256", "goal_id", "delay_seconds"}},
		{"core.restart.inspect", "Inspect one exact original-terminal restart operation. No private continuation token is returned.", `{"operation_id":{"type":"string","minLength":1}}`, Read, []string{"operation_id"}},
		{"core.restart.cancel", "Cancel one exact original-terminal restart operation, retaining the session, drafts and normal user controls.", `{"operation_id":{"type":"string","minLength":1}}`, Write, []string{"operation_id"}},
	} {
		add(restart.id, Shell, restart.effect, restart.description, restart.properties, restart.required...)
		out[len(out)-1].Requires = Requirements{Session: true, Revision: restart.effect != Read, OpenEpoch: restart.effect != Read}
	}
	return out
})
