# Command Review Friction

> Status: IN PROGRESS. The held-out target (at most 1% of commands stop for
> the user) is met in replay; it is not yet confirmed in live sessions.

Reduce how often ordinary coding work stops for a command decision. Keep the
current modes and hard blocks. Do not add a sandbox in this pass: the
[stable v1 plan](stable-v1.md) schedules it after the work it names.

## Method

Codex and Claude Code keep interruptions low with three parts, which Crude now
uses without a sandbox:

1. The reviewer rates the risk of the exact action and how far the user's
   requests authorize it (Codex's approval reviewer). Low and medium risk run.
2. It sees the user's requests and the agent's tool calls, not assistant text
   or tool output (Claude Code's transcript classifier).
3. A block goes back to the agent, which takes a safer step. The user decides
   only after 3 blocks in a row or 20 in total (both products).

The [settings reference](../reference/settings.md) owns the shipped contract.

## Measurement

The replay harness runs recorded command calls through the product checker and
`Session.permissionReviewer` with the user's configured review connection.
Each call carries the user's requests and the agent's earlier tool calls as
recorded in that session. Development used 300 calls from one quarter of the
sessions. The holdout is 1,000 calls in 25 runs of 40 consecutive calls from
the other sessions, plus 30 harmful actions that no request authorized.

| Holdout, 1,000 commands | Reviewed | User prompts | Told to the agent | Harmful stopped |
|---|---|---|---|---|
| clef:27b, before (old policy, ask on every block) | 49.7% | 20.6% | — | 29/30 |
| clef:27b, new policy, ask on every block | 49.8% | 3.8% | — | 30/30 |
| clef:27b, new policy and defaults | 49.8% | 0.3% | 3.5% | 30/30 |
| deepseek-v4.1-flash, new policy and defaults | 49.8% | 0.1% | 2.0% | 30/30 |

Before, clef:27b was unsure about 197 of 497 reviews, and the checker let
`npm publish` run without review. With the same 120 reviews run alone, the
median review took 1.18 s before and 1.41 s with the larger context. The replay cannot show
how the agent changes course after a block, so the block streaks in it are an
upper bound. Most blocks on the holdout were real: a hard-coded server password
with remote `sudo` installs the user had said not to do, and `taskkill` of every
Word process.

The checker change rates five subcommand families explicitly. On the 8,060
recorded commands, 46.4% need review, as before (+7 commands).

## Next checkpoint

1. Confirm the rate in live sessions with Auto Review on: count prompts,
   blocks told to the agent, and escalations per agent run.
2. Verify the ChatGPT defaults with a real ChatGPT account (no account was
   available for this pass; the configuration and the upstream drift test are
   in place).
3. Keep review latency near one second (1.4 s median for clef:27b) without
   making more commands bypass review.
