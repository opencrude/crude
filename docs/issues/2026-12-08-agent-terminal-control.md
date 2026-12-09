# Agents cannot reliably control Crude terminals

> Status: Current — open defect reported on 2026-12-08. Partly fixed.

## Report

Crude's self-control of its terminals is fragile and in practice unusable for
agents. Agents cannot read what a terminal printed. Control of the first
terminal an agent opens does not work. Agents get many JSON errors.

On 2026-12-09 (report 9), the user named Malia in `pycrap` as a follow-up
case and reported that agents still get confused and lose control during
ordinary terminal work. This is a report of the whole interaction, not proof
that the same JSON fault returned. Read-only inspection in `pycrap` identified
run `run_25a84392b1b280b1dac4f9090b0f31eb`, which completed. The call trace
shows that `terminal.open` mounted `t4` and that reads worked. The first
`terminal.control` returned “lease is missing or stale” even though it was
an acquisition request, not input with an old lease. Malia retried with
explicit takeover about 25 seconds later, got lease generation 2, typed the
command and read all 20 expected output lines. This trace isolates a misleading
acquisition failure and a required handoff; it does not show a later loss of
generation 2 or establish that an input receipt proves application completion.

## Reproduced on 2026-12-08

Through `crude_control` against the live core:

1. `terminal.rows` returned every cell as an object with its text, width, two
   colours and six style flags: about 20 KB for one row. Five rows failed with
   "Control result rejected: JSON is missing, invalid or oversized".
2. `terminal.input` accepted only `key`, `mouse`, `paste`, `rename`, `clear` and
   `focus`, and the schema did not list them. There was no kind for typed text;
   with bracketed paste on, a pasted line does not run.
3. `terminal.open` gives input control to the window that mounts the terminal.
   `terminal.control` had no way to take it, so an agent could not type into a
   terminal that it had opened.
4. No call waits for output, a prompt or an exit, and no call reads output by
   sequence or time. An agent must poll the screen. It cannot tell what the
   terminal printed three seconds ago or what scrolled past between two reads.

Items 1–3 are fixed: `terminal.rows` returns plain text lines with the cursor
and screen state, `terminal.input` has a `text` kind and lists every kind, and
`terminal.control` accepts `take_over`. Item 4 and the outcome below remain.

## Required outcome

Agents control every Crude terminal, in any number, and know exactly what
happened and when. Device and context cost stay low.

- **Read.** Plain text by default: the screen with the cursor for full-screen
  programs, and the transcript for line programs. Style is optional and compact
  (runs, not per-cell objects). A large read pages; it never fails because of
  its size.
- **Time.** Every output chunk has a monotonic sequence number and a timestamp.
  An agent can read "since sequence N" or "between T−3 s and T" and gets the
  exact bytes, including output that a full-screen program overwrote.
- **Wait and latch.** An agent can wait for text or a pattern, a quiet period, or
  exit, with a limit. A latch fires once for each subscribing agent, for one or
  many terminals, and carries the exact sequence and time. No event is lost or
  delivered twice.
- **Input.** Text, keys and control sequences in one call. The schema lists every
  kind, and an error names the valid values.
- **Control.** Every terminal, including terminals that the user or another
  shell opened. Several agents can control one terminal with exact, ordered
  leases and hand-off.
- **Lifecycle.** Running, exited (with code), killed, stopped and hung (process
  alive, no output) are reported exactly.
- **Cost.** Bounded memory for each terminal, no per-cell JSON, no polling loops
  in agents, and compact results and deltas so that many agents on many
  terminals stay within context.

Fix the structure, not the symptoms. The core already has one terminal parser
and ordered grid topics ([in-app terminals](../reference/in-app-terminals.md)).
Agents and shells must read the same retained model; do not add a second parser
or a separate agent-only buffer.

## Acceptance tests

Each test records peak memory, CPU and the context tokens that agents use.
Ceilings come from repeated measurements.

1. A weak model completes a maze in a line-mode program using only text reads.
2. A weak model completes a maze in a full-screen program (alternate screen,
   cursor movement) using only screen reads, without vision.
3. 100 concurrent terminals with mixed lifecycles: exit, kill, hang, stop,
   resume and heavy output. Every state is reported correctly.
4. Several agents control one terminal and several terminals at the same time.
   Leases and input order are exact.
5. N agents × M terminals subscribe to matches and exits. Each latch fires once
   for each subscriber with the exact sequence and time.
6. Terminals with very heavy output hide flags at random points, some only on
   screens that a later redraw overwrites. Agents recover every flag exactly,
   including "the flag printed three seconds before the marker".
7. Replay Malia's public tool sequence after obtaining the exact run evidence.
   Record the terminal ID, open receipt, lease holder and generation, input
   acceptance, output evidence and exit or prompt return. Find the first
   divergence: wrong terminal, mount or lease failure, rejected input,
   accepted input with no observed output, or stale screen read. Then verify
   that an ordinary agent can open a terminal, run a command, recognize its
   result and run a second command without guessing, retrying blindly or
   taking control of a different terminal. Repeat through a real handoff
   between a user and an agent. The scrollback resize fix is not evidence that
   this journey works.

## Owners

`core/resources.go` and `workspace/terminalruntime/` (input, leases, rows),
`core/control_domain.go` and `core/control_gateway.go` (control commands and
result limits), and the retained grid and scrollback publication described in
[in-app terminals](../reference/in-app-terminals.md). Self-control contracts are
in the [control contract](../reference/control-contract.md).
