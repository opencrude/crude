# The main composer lacks a live hint

> Status: Current — open user report (3), 2026-12-09.

## Evidence

The main composer has no useful prompt when it is empty and unfocused. The
input model already has a placeholder API. Enter uses different routes to
send a prompt, steer a running agent, or wait for a blocking question. See
`tui/input/input.go` and `tui/input/update.go`.

## Acceptance

- Show a short, plain hint only when the main composer is empty and has no
  caret focus. Hide it as soon as focus enters, including during the dark
  phase of the caret blink. Never cover text, an attachment, or a recalled
  draft. The hint is not draft content, selectable text or provider input.
- Name the actual recipient and describe the action Enter really takes.
  Example copy: **Write a message to Tomasz. Enter to send.** When a note
  will steer a running agent: **Write a note for Tomasz.** Do not promise
  Send or steering while a question blocks it. Do not hard-code the agent name.
- Verify idle to running to idle, a blocking question, a tab or active-agent
  switch, focus in both directions, and a narrow pane. This hint does not
  replace hints in Ask Crude, question inputs or other composers.

Related: [text input and composer](../reference/text-input.md) and
[user language](../reference/user-language.md).
