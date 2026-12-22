package control

// ProductCommands describes concrete shell owners, not key simulation or a
// blanket grant. The caller must supply the current shell inspection fences.
// Composer commands instead use the private draft revision and draft epoch from
// composer.inspect, and require the exact selected root session and agent.
func ProductCommands() []Descriptor {
	var out []Descriptor
	add := func(id string, effect Effect, description, properties string, session, resource bool, required ...string) {
		d := catalogCommand(id, Shell, effect, description, properties, required...)
		d.Requires = Requirements{Session: session, Resource: resource, Revision: effect != Read, OpenEpoch: effect != Read}
		out = append(out, d)
	}
	add("tab.move", Write, "Move/reorder one existing tab into an exact group; zero before_tab_id appends. Target resource is the decimal tab ID.", `{"tab_id":{"type":"integer","minimum":1},"group_id":{"type":"integer","minimum":1},"before_tab_id":{"type":"integer","minimum":0}}`, false, true, "tab_id", "group_id", "before_tab_id")
	for _, id := range []string{"window.move", "window.resize"} {
		required := []string{"id", "epoch", "expected_x", "expected_y", "expected_width", "expected_height"}
		if id == "window.move" {
			required = append(required, "x", "y")
		} else {
			required = append(required, "width", "height")
		}
		add(id, Write, "Move/resize the exact foreground nonmodal floating owner. Echo current bounds and Host lifetime; coordinates and dimensions use terminal cells.", `{"id":{"type":"string"},"epoch":{"type":"integer","minimum":1},"expected_x":{"type":"integer"},"expected_y":{"type":"integer"},"expected_width":{"type":"integer"},"expected_height":{"type":"integer"},"x":{"type":"integer","minimum":0},"y":{"type":"integer","minimum":0},"width":{"type":"integer","minimum":1},"height":{"type":"integer","minimum":1}}`, false, true, required...)
	}
	for _, id := range []string{"terminal.dock", "terminal.float"} {
		add(id, Write, "Change only this shell's placement of the retained terminal; never restart or close the PTY. Target resource equals id.", `{"id":{"type":"string"}}`, false, true, "id")
	}
	for _, id := range []string{"agent.select", "agent.minimize", "agent.restore"} {
		add(id, Write, "Select/minimize/restore the exact agent in this shell without changing retained execution. Target session and resource must match the agent owner.", `{"agent_id":{"type":"string"}}`, true, true, "agent_id")
	}
	add("agent.recover", Execute, "Continue the exact incident/generation using its normal recovery owner; never submits a draft or replays historical effects.", `{"agent_id":{"type":"string"},"incident_id":{"type":"string"},"generation":{"type":"integer","minimum":1}}`, true, true, "agent_id", "incident_id", "generation")
	add("job.stop", Execute, "Stop only the exact running command identity; give the handle, start time and either the process PID or task_id.", `{"agent_id":{"type":"string"},"handle":{"type":"string"},"task_id":{"type":"string"},"pid":{"type":"integer","minimum":1},"started_at":{"type":"string","format":"date-time"}}`, true, true, "agent_id", "handle", "started_at")
	add("notebook.list", Read, "List notebook tabs and shared document IDs in the original shell. Use id as target.resource_id for status and actions.", `{}`, false, false)
	const tab = `"tab_id":{"type":"integer","minimum":1}`
	const fenced = tab + `,"view_token":{"type":"string"},"document_revision":{"type":"integer","minimum":0}`
	add("notebook.status", Read, "Read the exact notebook tab, kernel, queue and prompt state. Use its document_revision and view.view_token plus shell.inspect preconditions for each action.", `{`+tab+`}`, false, true, "tab_id")
	for _, spec := range []struct {
		id          string
		effect      Effect
		description string
	}{
		{"notebook.select", Write, "Reveal one cell by key without changing the source or switching tabs."},
		{"notebook.run", Execute, "Queue exactly one code cell at the inspected document revision on the notebook kernel. Admission is not completion. Check notebook.status, then notebook.inspect and notebook.read for output."},
	} {
		add(spec.id, spec.effect, spec.description, `{`+fenced+`,"cell":{"type":"string"}}`, false, true, "tab_id", "document_revision", "view_token", "cell")
	}
	add("notebook.interrupt", Execute, "Ask the inspected notebook kernel to interrupt execution. Verify with notebook.status.", `{`+fenced+`}`, false, true, "tab_id", "document_revision", "view_token")
	add("notebook.input", Execute, "Answer the exact pending non-secret kernel prompt. Never supply passwords or replace a human draft.", `{`+fenced+`,"answer":{"type":"string"}}`, false, true, "tab_id", "document_revision", "view_token", "answer")
	add("editor.actions", Read, "Inspect native editing and motion actions for the focused document and its exact view token; no document text is exported.", `{}`, false, true)
	add("editor.action", Write, "Apply one native editor action to the exact inspected view token through its normal transaction and Undo owner. Mutations are admitted private edits, not proof of canonical commit; inspect the document after delivery. Target resource is the document ID.", `{"action_id":{"type":"string"},"view_token":{"type":"string","minLength":64,"maxLength":64}}`, false, true, "action_id", "view_token")
	add("editor.indentation", Write, "Set sparse indentation choices for the exact editor view. Empty choices restore project inheritance. This changes no source bytes; use native conversion actions to rewrite whitespace.", `{"view_token":{"type":"string","minLength":64,"maxLength":64},"choices":{"type":"object","additionalProperties":false,"properties":{"style":{"type":"string","enum":["","space","tab"]},"size":{"type":"integer","minimum":0,"maximum":32},"tab_width":{"type":"integer","minimum":0,"maximum":32}}}}`, false, true, "view_token", "choices")
	add("editor.find", Write, "Open normal find/replace for the focused document. Does not replace content.", `{"replace":{"type":"boolean"}}`, false, true, "replace")
	add("project.go_to_file", Write, "Open Go to File. Search names and paths without opening a document.", `{"query":{"type":"string","maxLength":4096}}`, false, false)
	add("project.search_open", Write, "Open normal project find/replace UX without performing replacement.", `{"replace":{"type":"boolean"}}`, false, false, "replace")
	add("composer.inspect", Read, "Explicitly inspect only this shell's bound selected root-session composer. Generic shell inspection still omits all draft text.", `{}`, true, true)
	add("composer.set", Write, "Edit the exact own bound draft; stage only, never send. Preserves chips outside the changed text. Use composer.reference to add a chip.", `{"text":{"type":"string","maxLength":32768}}`, true, true, "text")
	add("composer.reference", Write, "Stage an already-existing exact session reference in the own composer, not arbitrary external context or approval.", `{"id":{"type":"string"}}`, true, true, "id")
	add("composer.send", Communication, "Submit the captured exact own draft through normal immutable input admission; report durable admission, not model completion.", `{}`, true, true)
	add("capability.picker", Write, "Open the searchable Skills/MCPs activation modal; opening never changes the composer, launches a server or grants access.", `{}`, true, true)
	add("chat.follow", Write, "Jump the selected exact agent chat to its actual tail and arm following.", `{}`, true, true)
	add("bug.report", Write, "Open Report a bug for a Crude IDE defect only when the user requests or accepts a draft. This shell shows the title and description for review. Only the user chooses screenshots, files or diagnostics and opens the report on GitHub; this command never sends it. Committed means the draft is shown.", `{"title":{"type":"string","minLength":1,"maxLength":200},"what_happened":{"type":"string","maxLength":4000},"steps":{"type":"string","maxLength":4000}}`, false, false, "title")
	add("chat.scroll", Write, "Scroll the selected exact chat in rows and disarm following.", `{"offset":{"type":"integer","minimum":0}}`, true, true, "offset")
	return out
}
