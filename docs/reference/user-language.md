# User Language

> Status: Current reference. Every word that Crude shows to a user follows this
> contract: labels, status text, notices, dialogs, errors, hints, settings help
> and CLI messages.

Crude writes for a user who does not know how Crude works inside. Text tells the
user what is true, what changed and what to do next, when those facts matter.
It does not teach the implementation.

## Style

Text follows the writing rules in
[ASD-STE100 (Simplified Technical English)](https://www.asd-ste100.org/):

- Use short sentences. Procedural sentences have no more than 20 words.
  Descriptive sentences have no more than 25 words.
- Use the active voice. Use the imperative for an instruction: "Open
  Workspace settings", not "Workspace settings can be opened".
- Use one meaning for each word. Use common words: "start", not "admit";
  "turned off", not "disabled by policy".
- Write one topic in each sentence.
- Do not use contractions. Do not use em dashes in UI text.
- Use the exact name of the control the user must use, in the case it is
  shown: **Trust folder**, **Workspace settings**.
- Use **New workspace** on the welcome button, Home card, Workspaces
  row and picker title. The picker confirmation is **Open Workspace** because
  it opens the selected folder. Show separate counts for unread notices and running jobs beside **Workspace** and on the corresponding tabs. Use **Notices 2** and **Jobs 3**, without parentheses. Use `@1` for one connected MCP server beside these counts. Omit a zero count.

A person talks in a chat. An agent works in it. Use **Chats** for the sidebar
and the Workspace tab. Keep **Agents** in Settings and **Stop agent** and
**End agent** for the actions on the agent.

## What to say

1. **Say the state, then the next step.** A status that needs action names the
   action: "Language servers off. This folder is not trusted." with a
   **Trust folder** action, not "Diagnostics pending".
2. **Keep normal states quiet.** Do not label a healthy or expected state. Show
   nothing, or one short word. "Syntax shared" is an internal fact, not a user
   state.
3. **Never show internal vocabulary.** Do not show enum values, protocol terms,
   identifiers or lifecycle names: pending, unverified, partial/context
   unknown, grant, epoch, admission, publication, generation, hidden. Do not
   show a row of zero counters. If no data exists, say why in one sentence.
4. **Be honest without hedging words.** If Crude does not know, say "Not
   checked yet" or "No results yet", and say what makes results appear. Do not
   claim that a project is clean when no checker ran.
5. **Say what stopped, name what is at risk, give the next safe action.**
   These are not three required sentences. Say only what the user needs to
   decide what to do. Name the cause if Crude knows it and it changes that
   decision. Put the technical evidence in Details or Notices. Do not guess,
   add stock instructions to retry, or show a Settings button that cannot fix
   the problem.
6. **One line first, detail on demand.** A status line, pill or header segment
   has one short phrase. Longer explanations go in a tooltip, details row or
   dialog the user opens.
7. **Reading surfaces are not debug dumps.** Diagnostic cards show the problem;
   completion and parameter help show the relevant documentation. Keep internal
   identities, version clocks and routine coverage commentary in structured
   evidence, not in the text. Grow a message card before requiring scrolling.
   When the available space cannot fit the message, show a scrollbar.

## Names of settings

A setting is read in one look, often on a phone. `TestSettingsTextFitsAPhone`,
`TestSettingsUsePlainWords` and `TestSettingsHelpStaysConciseAndReadable` keep
these rules.

- **The name and the value read as one sentence.** Name the event or the
  effect; the value is the answer: **When you change the model** / **Send a
  summary**, **Stop connecting after** / **30 seconds**, **Sub-agents at once** /
  **4**. Do not name the mechanism: "Context when switching models", "Max
  backoff", "Retention".
- **Nothing is cut.** A name and each choice fit on one line of a phone. The help
  is one line of a desktop page, so say only what the name does not say: what
  you get, what it costs, or who it is for.
- **Use the same words everywhere.** A dialog that asks for a choice uses the
  words of the setting that remembers it.
- **The technical name stays searchable.** Find and the sidebar search read the
  ID of the field, such as `network-tls-handshake-timeout`. Do not put the
  protocol word in the name for the sake of search.

## When to ask

Crude asks at the moment a decision is needed, in a dialog that explains the
choice in plain words. It does not hide a required decision in Settings and
then report the result as an error.

- Ask once for each decision and remember the answer. Show where to change it
  later.
- Give each choice a short label that names its result: **Trust folder**,
  **Open in restricted mode**. Do not use Yes/No for a choice that has two
  results.
- The safe choice has the default focus. For a security decision, Esc uses the
  safe choice for now and does not remember it, so Crude asks again later.
- Workspace trust is the reference case. The
  [workspace trust settings](settings.md#workspace-analysis-trust) describe
  the prompt and its choices.

Distinguish work that the user can still see from work that will survive a
restart. For example, for a failed workspace switch, write **Could not switch
workspaces** and “Crude could not save a draft. Copy the draft before you
close this Crude window.” Offer **Copy draft text** only if it can copy the affected
draft. Do not state where the text is visible, or imply that it is saved.
Keep the diagnostic reason in Notices without including the draft text.
A failure crosses from the core to a window as `coreprotocol.Fault`. Build it
from the error with `rpccall.FaultOf` or `coreprotocol.NewFault`. They carry
the user text of the error in `Reason` and its diagnostic text in `Message`.
Only `Reason` goes in a headline. A message made from `err.Error()` loses the
reason; a test in `core/internal/rpccall` refuses it.

Error dialogs keep diagnostic text behind **Details**. Show the failed action
and any safe recovery step before the user opens Details. If the diagnostic
is the only explanation, direct the user to **Details** instead of showing
an empty dialog.

## One owner for each message

The owner of a state derives its user-facing status once. The editor header,
footer pills, Problems panel and Status Overview render that status. A surface
does not compose its own wording from raw fields, because two surfaces then
show two different stories.

For shell notices, pass the failed action and the typed error to
`NotifyFailure`. Add the next step at the operation owner, where Crude knows
what can safely be done. Use `NotifyErrorDetail` for a specific summary plus
technical evidence. In an operation dialog, set a repair target only when the
button goes to a control that can fix this problem.

Pass a panel message as text when the owner knows what to say. Do not wrap
display text in a Go error just to pass it to the panel.

Run `go run ./tools/textgate -list` for the known Go notice, panel, dialog,
display, and console paths. A `computed` entry needs review at its source.
A `display` entry needs human review to distinguish a message from content.
`make design-audit` checks the literal text in the known message fields
for direct error dumps, filler, selected internal terms and sentence length.
It does not check text assembled elsewhere, developer logs, tool output, or
user or model content. Review the rendered result as well as running the gate.

## Review checklist

- Can a new user understand the text without reading the source code?
- Does each status that needs action name the action?
- Is any internal word, enum value or zero counter visible?
- Is the text no longer than needed? Remove words that do not change the
  meaning.
- Is the same state shown with the same words on every surface?
- Can someone who has not read the code tell what stopped and what to do next
  from the first screen? Test the button, the safe default, and the message at
  a narrow size. A passing text check is not a substitute for this review.

For a delayed answer, distinguish **still working**, **did not change
anything**, and **cannot confirm the result**. Do not offer another write
while the first may have succeeded. Offer a check of the original result if
Crude can perform it. A notice in history must not offer a control for a
different, newer problem.

Use the [Nielsen Norman Group error-message rubric](https://www.nngroup.com/articles/error-messages-scoring-rubric/)
to check visibility, communication, and recovery. Use the
[Windows writing guide](https://learn.microsoft.com/en-us/windows/apps/design/style/writing-style)
for tone: lead with what matters, take responsibility, and use familiar words.
Use the [GOV.UK service problem pattern](https://design-system.service.gov.uk/patterns/problem-with-the-service-pages/)
to distinguish a failure in Crude from input the user can correct. Preserve
the user's input and say whether it was saved if that affects their next step.

## Settled result words

Use **denied** for a refused operation, **Stopped** for cancellation, **Not run**
when execution did not start, and **outcome unknown** when effects cannot be
verified. A timeout is not a human cancellation. A successful status query can
report a failed process or run; show the observed failure without claiming the
query itself failed. Keep the short factual reason in the closed row and full
evidence behind its single disclosure control. Model repair advice is not UI
text, even when it has no “Hint:” prefix.
