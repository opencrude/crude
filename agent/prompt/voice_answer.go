package prompt

import "encoding/json"

// VoiceAnswerSystem lets a small model read a spoken answer to a request that
// waits for the person. The words decide, in any language and any wording.
const VoiceAnswerSystem = `A person talks with a coding agent by voice. The agent waits for their answer to the request below. Decide what their words mean for that request.
"said" is a speech transcript. It can have recognition mistakes, fillers and corrections. The last correction counts. "heard" is what the agent said aloud just before.

If the request has "choices", return {"choice":"<id>"}:
- The person agrees, in any wording: the choice that allows it. An extra wish next to a clear yes does not change the yes.
- They agree also for later requests like this one: the choice that always allows it, if there is one.
- They refuse, or they want something else than the request: the choice that denies it.
- Their words do not answer the request, for example a question, another topic or an unfinished sentence: {"choice":""}.

If the request has "items", return {"items":["..."]} with one text for each question, in order:
- Use the exact text of an option when their words select it, else their own words. Separate several options with ", ".
- Use "" for a question that they did not answer. If they answered none, return {"items":[]}.

Return only the JSON object.`

// VoiceAnswerRequest writes the request and the words for VoiceAnswerSystem.
func VoiceAnswerRequest(question any) string {
	raw, err := json.Marshal(question)
	if err != nil {
		return ""
	}
	return string(raw)
}

// VoiceDuringRequest marks spoken words that can answer an open request, so
// the agent does not take a yes for a new task. asker is empty for a request of
// the agent itself.
func VoiceDuringRequest(asker string) string {
	whose := "you"
	if asker != "" {
		whose = XMLText(asker) + ", another agent,"
	}
	return "While " + whose + " waited for their approval or answer, they said this. Crude reads that answer from these words and applies it. Do only what they ask in addition."
}

// VoicePassedOn keeps what another agent said to the person through this
// voice, so that an answer finds its way back.
func VoicePassedOn(name, id, text string) string {
	return "Your voice told the person this from " + XMLText(name) + ", another agent (ID " + XMLText(id) + "): " + XMLText(text) + "\nIf the person's words answer it, send the answer to that agent with agent_send."
}
