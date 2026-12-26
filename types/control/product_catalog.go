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
	const page = `"page":{"type":"integer","minimum":1}`
	const area = `{"type":"array","items":{"type":"number"},"minItems":4,"maxItems":4}`
	add("reader.inspect", Read, "See what the user is reading in this shell: the PDF, Markdown, Typst or other file tab, its visible part, selection and caret. Without tab_id it reads the tab shown now and lists the others. Use its revision and open_epoch as preconditions for reader.go and reader.annotate. Places in a PDF are points from the page's top left.", `{`+tab+`}`, false, false)
	add("reader.text", Read, "Read the lines of a PDF page with their areas, or find text from a page to the end. Equations often lose their layout as text; use reader.picture for them. Continue with next_line as line, or next_page as page.", `{`+tab+`,`+page+`,"line":{"type":"integer","minimum":0},"find":{"type":"string","maxLength":512}}`, false, false, "page")
	add("reader.picture", Read, "Get a picture of a PDF page or an area of it, with the user's selection and all annotations. Use it to read equations, figures and scans, and to check what you drew. grid adds lines labeled in points: use it to choose where to write or draw. For a Markdown, Typst or SVG tab, give lines to see how they draw and which formula has an error.", `{`+tab+`,`+page+`,"area":`+area+`,"grid":{"type":"boolean"},"line":{"type":"integer","minimum":1},"end_line":{"type":"integer","minimum":1}}`, false, false)
	add("reader.annotations", Read, "List the annotations of a PDF tab with their IDs, places, text and Typst source. Continue with next as offset.", `{`+tab+`,`+page+`,"offset":{"type":"integer","minimum":0}}`, false, false)
	add("reader.go", Write, "Show the user a place to read: a page or area of a PDF, or a line of a text file. It keeps their selection and caret. The page that you look at or annotate comes into view without this.", `{`+tab+`,`+page+`,"area":`+area+`,"zoom_percent":{"type":"integer","minimum":10,"maximum":900},"line":{"type":"integer","minimum":1}}`, false, false)
	add("reader.annotate", Write, "Add, update or delete private annotations on a PDF as one step that the user can undo. The PDF file never changes. Highlight or comment on a quote copied from the page, or on areas. Write an answer, mathematics or a worked solution as a drawing with typst markup: it is typeset at x, y and wraps at width. Draw anything else as a drawing with svg made for white paper with a clear background, scaled into width and height at x, y; one request holds 64 KiB, so build a large picture from several drawings. A text_box is a short plain note. The reply has a picture of what you wrote or drew: look at it, and correct a wrong place, an overlap or a mistake with update. covers_text means it lies over printed words.", `{`+tab+`,"edits":{"type":"array","minItems":1,"maxItems":64,"items":{"type":"object","additionalProperties":false,"required":["action"],"properties":{"action":{"type":"string","enum":["add","update","delete"]},"id":{"type":"string"},"kind":{"type":"string","enum":["highlight","comment","text_box","drawing","bookmark"]},`+page+`,"x":{"type":"number","minimum":0},"y":{"type":"number","minimum":0},"width":{"type":"number","minimum":0},"height":{"type":"number","minimum":0},"text":{"type":"string","maxLength":8192,"description":"The comment or box text, or a drawing's name."},"quote":{"type":"string"},"areas":{"type":"array","maxItems":256,"items":`+area+`},"svg":{"type":"string"},"typst":{"type":"string"},"color":{"type":"string","enum":["black","red","orange","yellow","green","blue","purple"],"description":"The color of a highlight."},"font_size":{"type":"number","minimum":0,"maximum":144}}}}}`, false, false, "edits")
	add("editor.actions", Read, "Inspect native editing and motion actions for the focused document and its exact view token; no document text is exported.", `{}`, false, true)
	add("editor.action", Write, "Apply one native editor action to the exact inspected view token through its normal transaction and Undo owner. Mutations are admitted private edits, not proof of canonical commit; inspect the document after delivery. Target resource is the document ID.", `{"action_id":{"type":"string"},"view_token":{"type":"string","minLength":64,"maxLength":64}}`, false, true, "action_id", "view_token")
	add("editor.indentation", Write, "Set sparse indentation choices for the exact editor view. Empty choices restore project inheritance. This changes no source bytes; use native conversion actions to rewrite whitespace.", `{"view_token":{"type":"string","minLength":64,"maxLength":64},"choices":{"type":"object","additionalProperties":false,"properties":{"style":{"type":"string","enum":["","space","tab"]},"size":{"type":"integer","minimum":0,"maximum":32},"tab_width":{"type":"integer","minimum":0,"maximum":32}}}}`, false, true, "view_token", "choices")
	add("editor.find", Write, "Open normal find/replace for the focused document. Does not replace content.", `{"replace":{"type":"boolean"}}`, false, true, "replace")
	add("project.go_to_file", Write, "Open Go to File. Search names and paths without opening a document.", `{"query":{"type":"string","maxLength":4096}}`, false, false)
	add("project.search_open", Write, "Open normal project find/replace UX without performing replacement.", `{"replace":{"type":"boolean"}}`, false, false, "replace")
	add("voice.inspect", Read, "Inspect one agent's voice activity on this shell, its call_id, route choices and connected services. No transcript or credentials. Change application voice.* with settings.set or settings.reset.", `{}`, true, true)
	add("voice.start", Communication, "Request a spoken conversation, dictation or read-aloud for this exact agent. The person confirms on the device. Applied means the prompt opened, not that recording started. Empty options follow Settings > Voice. Set speech, conversation and transcription routes independently with settings.set.", `{"activity":{"type":"string","enum":["converse","transcribe","speak"]},"engine":{"type":"string","enum":["realtime","relay"]},"turns":{"type":"string","enum":["hands-free","push-to-talk"]},"text":{"type":"string","description":"Optional text for speak; otherwise read the last reply."}}`, true, true, "activity")
	for _, item := range []struct{ id, job string }{
		{"voice.end_turn", "Send the recorded turn in a manual conversation."},
		{"voice.interrupt", "Stop playing the reply and keep listening."},
		{"voice.stop", "Close the microphone and speakers without stopping the agent."},
	} {
		add(item.id, Communication, item.job+" Use call_id from voice.inspect for this agent and shell.", `{"call_id":{"type":"string","minLength":1}}`, true, true, "call_id")
	}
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
