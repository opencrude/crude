# Compaction and Model Handoffs

> Status: IMPLEMENTED — 2026-12-02. Only the acceptance below remains. The
> shipped contracts are in [adaptive context](../reference/adaptive-context.md)
> ([model and account changes](../reference/adaptive-context.md#model-and-account-changes),
> [work record and exact recall](../reference/adaptive-context.md#work-record-and-exact-recall)),
> [chat activity](../reference/chat-activity.md) (request rates and cache
> writes) and [agent orchestration](../reference/agent-orchestration.md)
> (`agent_configure`).

## Decisions

- A model, account or wire change is one handoff: the request in flight and its
  tool round finish on the old route, Errand writes a checkpoint sized for the
  new route, and only then does the new route send. The new route never reads
  the old history, natively or as a fallback writer. The context written by the
  old route is the durable pending record; nothing else is stored.
- Settings saves, semantic settings controls and a parent's `agent_configure`
  enter the same boundary (`Agent.RequestBoundary`). A→B→C installs C; A→B→A
  installs nothing.
- A request's rate is fixed at dispatch on its own connection. Configured
  prices belong to one connection. Cache writes are priced at the catalog
  write rate (or the catalog premium over a configured input rate); a missing
  rate is reported, not treated as free.

## Remaining acceptance

Verified on 2026-12-02 with real routes: OpenAI Responses gateway ↔ Ollama,
Ollama → GPT and Ollama → Claude through the gateway, and dense histories of
432K and 783K tokens handed to 256K-window models (Errand read 532K and 962K
input tokens; the destination answered facts from the beginning, middle and
end; its second turn read 96% of its input from cache).

These gates need routes or hosts this workstation does not have. They are open,
not passed:

| Gate | What is still needed |
|---|---|
| Anthropic Messages and Gemini routes | `TestLiveModelHandoff` and `TestLiveDenseModelHandoff` with an Anthropic Messages and a Gemini API-key account as source and destination. |
| Native Windows and macOS, impaired remote link | `scripts/tuishot.ps1` captures of the pending-model strip and the handoff row, and a two-shell paired-remote session switching models during a tool round. Owned with the other native gates in [first-use acceptance](broad-workspace-ux.md). |

Close this plan and remove it from the [docs index](../README.md) when these
pass; update the references above if a gate finds a defect.
