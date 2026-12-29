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

If they ask about the request, such as what it is for or what it changes, add "reply": your answer to that in one or two short spoken sentences, as the agent, in the first person and in their language. Take it only from the request and from "details", which is your latest talk and work. If these do not tell it, say that you do not know more. Name no code and no paths.

Return only the JSON object.`

// VoiceStopSystem lets a small model hear a stop while the agent works. The
// agent itself reads new words only between two steps, and a step can edit.
const VoiceStopSystem = `A person talks with a coding agent by voice while the agent works. Decide if their words tell it to stop or hold the work that runs now.
"said" is a speech transcript. It can have recognition mistakes, fillers and corrections. The last correction counts. "before" is what they said before that. It is decided already and only helps to understand "said": "no changes" after "check it" is a rule for that check, and the check goes on. It also shows who they talk to. When they pick up a phone, or greet or answer somebody else, the next words are for that person, also a "no" or a "not now", until they come back to the work. "heard" is what the agent said aloud just before. "work" is what the agent does now. "text", if it is not empty, is a request that already waits for their answer: a yes or a no to that request alone, or time to think about it, does not stop the work.

Return {"stop":true} when they want that work to end, pause or wait now, also for a moment, or when they want nothing changed until they say so.
Return {"stop":false} for everything else: a question, a remark, a new or changed task, another order of the tasks, a task to leave out that does not run now, words that only stop the speech, words to somebody else, or a request to go on.
If "open" is true, they still speak and "said" is only the start. Then return {"stop":true} only if these words end or pause the work whatever comes next. A lone "wait", "no" or "hold on" can be the start of a question or a remark.

Return only the JSON object.`

// VoiceMissedSystem lets a small model find words that need the agent although
// the live voice answered them alone. A live speech model likes to explain what
// usually causes a problem, and it can promise to look without a hand-off.
const VoiceMissedSystem = `A person works in Crude, an IDE, and talks with its coding agent by voice. A fast voice speaks for the agent and answered their last words alone. Decide if these words also need the agent itself, which reads and changes the project, runs commands and finds out what Crude does.
"said" is a speech transcript. It can have recognition mistakes. "heard" is the start of its answer, or empty when it only begins to speak. "before" is what they said just before, and "details" the latest talk. A pause can cut one sentence in two: then "said" is only the end of "before", so read both as one. "work" is what the agent does now. It is empty when no work runs.

Return {"agent":true,"reply":"..."} when one of these is true:
- They ask for work, change it, or say something that the work must respect.
- They say that something is wrong, strange, slow or gone, or ask why it happens, and it can be in Crude or in the project. A file, a tab, a text, a selection, a color, a search or a start is there, unless they name something else. Crude runs on phones too, so a gesture on their phone is there.
- They ask for a fact about the project or this computer, and neither "work" nor "details" tells it.
- The voice promised to do or to check something for them.
"reply" is one short spoken sentence in their language that tells them, as the agent, that you look into it now. It is "" when "heard" tells them that already.

Return {"agent":false} for everything else: small talk, a story, a joke, thanks, a greeting or a goodbye, words to somebody else, a sentence that is not finished, a thing outside of this computer, general knowledge, how the voice should speak, a request only to repeat or sum up, and a question about the talk or about the state of the work. The voice knows the talk, the plan and what runs now. When they said before to use no tools or to do nothing, that holds until they ask for work again.

Return only the JSON object.`

// VoiceHandedSystem lets a small model find words that the live voice handed to
// the agent for nothing. A live speech model hands over one in ten jokes, sums
// and goodbyes, and each of them would start or disturb work.
const VoiceHandedSystem = `A person works in Crude, an IDE, and talks with its coding agent by voice. A fast voice speaks for the agent. It gave their last words to the agent itself, which reads and changes the project, runs commands and finds out what Crude does. Decide if the agent has anything to do with these words.
"said" is a speech transcript. It can have recognition mistakes. "heard" is the start of the voice's own answer, or empty. "before" is what they said just before, and "details" the latest talk. "work" is what the agent does now. It is empty when no work runs.

Return {"agent":false} only when every part of "said" is one of these:
- a greeting, thanks, praise, a goodbye, a joke, a laugh or other small talk, also "that was all" when no work runs
- a question of general knowledge, about the day or the time, or a small calculation, that has nothing to do with the project or the work
- words to somebody else in the room or on the phone
- a question that they take back in the same words, such as "anything left? no, forget it, bye"

Return {"agent":true} for everything else: a wish, an answer, a correction or a remark about the work, the project, Crude or this computer, a question about them or about what was said before, words that continue or stop the work, and a sentence that is not finished. A few words can belong to the work, such as "it breaks" or "the blue one": read them with "before" and "details".
If you are not sure, return {"agent":true}. A request that nobody does is much worse than words that the agent does not need.

Return only the JSON object.`

// VoiceLeavingSystem lets a small model hear the end of a call. A person who
// says goodbye must not say it twice or look for a button.
const VoiceLeavingSystem = `A person talks with a coding agent on a voice call. Decide if their last words end the call.
"said" is a speech transcript in any language. It can have recognition mistakes. "before" is what they said just before, and "heard" what the agent said aloud just before. "work" is what the agent does now. It is empty when no work runs.

Return {"leave":true} when they want this talk to be over now, in any wording: a goodbye or good night to the agent, "that was all, thanks", "talk to you later", "let us wrap it up", or a wish to end, close or hang up the call. Words before the goodbye do not change that.
Return {"leave":false} for everything else: a greeting, thanks alone, a goodbye to somebody else or in a story, a question about a goodbye or about ending something, a short break such as "one moment", a wish that the agent stops to speak or stops the work, words that start or go on with a topic, and a sentence that is not finished. If "work" is not empty and "wrap it up" or "finish it" can mean that work, the call goes on.

Add "agent":true when the same words also ask for new work, change the work or tell something new for it. That the work goes on is not new.
Return only the JSON object.`

// VoiceNoWork returns words to the live voice that it handed over for nothing.
const VoiceNoWork = "These words need no work, so nothing started. If they were for you and you did not answer them yet, answer them now yourself in a few words. If they were for somebody else, stay silent. Do not delegate them again."

// VoiceStopUnread goes with words whose start stopped the work, when Crude had
// no network to read all of them. The agent reads them itself.
const VoiceStopUnread = "The first of these words sounded like a stop, so Crude ended your run. Crude could not check all of them. If together they want the work to go on, go on with it now, from where it was. If not, change nothing and wait. Do not speak about the stop. Answer what else they said."

// VoiceStopped goes with spoken words that stopped the work.
const VoiceStopped = "With these words they stopped your work, and Crude ended the run. They heard already that you stopped. Do not go on with it until they ask. First tell them in one or two sentences what you had changed and what is only half done. Read the project state if you do not know it, but change nothing. Then answer what else they said."

// VoiceGoesOn goes with words that sounded like a stop at their start, but not
// as a whole.
const VoiceGoesOn = "The first of these words sounded like a stop, so Crude ended your run. All of them together do not ask for that. Go on with the work now, from where it was. Do not speak about the stop. Answer what else they said."

// VoiceSaid points to spoken words that the chat has already.
func VoiceSaid(text string) string {
	return "The person said this in your call now, and your voice answered it: " + XMLText(text)
}

// VoiceAnswersToo goes with words that the live voice answers at the same time
// as the agent gets them.
const VoiceAnswersToo = "Your voice answers these words now, from general knowledge. It did not check anything. If it says something wrong, correct it."

// VoiceMissed gives the agent words that its live voice answered alone. The
// chat has them already. With later, the agent got newer words before these.
func VoiceMissed(text string, later bool) string {
	note := "The person said this in your call now: " + XMLText(text) + "\nYour voice answered it at once and did not check anything, but it needs you. "
	if later {
		note = "The person said this in your call before their last request: " + XMLText(text) + "\nYour voice answered it and did not check anything, but it needs you too. Their later words win. If you did it already, say nothing about it. "
	}
	return note + "Do what they ask, or find out why it happens and repair it if they want that. Then tell them the result. If your voice said something wrong, correct it."
}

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

// VoiceAnswered tells the agent what its voice said to a question that came
// while a request waited.
func VoiceAnswered(reply string) string {
	return "While you waited for their answer, they asked about it, and your voice said: " + XMLText(reply) + " Do not answer that question again."
}

// VoicePassedOn keeps what another agent said to the person through this
// voice, so that an answer finds its way back.
func VoicePassedOn(name, id, text string) string {
	return "Your voice told the person this from " + XMLText(name) + ", another agent (ID " + XMLText(id) + "): " + XMLText(text) + "\nIf the person's words answer it, send the answer to that agent with agent_send."
}
