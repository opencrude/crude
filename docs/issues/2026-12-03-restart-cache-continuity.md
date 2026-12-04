# Prompt cache continuity across core restart

> Status: Fixed in request assembly and replay. Live provider retention is not guaranteed.

Tomasz's retained Responses log recorded `input_prefix_changed` at 11:41 and
15:47 local time after reopening the session. The system prompt hash had not
changed. At 11:41 Crude uploaded 1,513,613 bytes and the endpoint reported
zero cached tokens out of 300,871 input tokens. On the next request it read
300,672 cached tokens. At 15:47 it read 98,560 of 343,538 input tokens after
another full upload. The 16:32 request followed an explicit compaction, so it
was not evidence of a restart-only miss. A separate 10:08 request kept its
stored anchor and sent just three new messages, but the endpoint still reported
zero cached tokens. A valid delta is not a promise of cache residency.

A read-only check of the archived SQLite contexts recovered 958 of 960
adjacent, same-scope Responses prefix proofs by restoring only the serving
gateway's JSON formatting for opaque items. In the first sample, all 20
assistant output hashes matched when the original spacing and literal JSON
characters were restored. The local encoder compacted and escaped that JSON
on save, but had already hashed the original formatting. A restarted process
read the compacted representation instead of the in-memory copy, and the
first failing proof could prevent every later signed or stored item from
replaying. This was not a change to the conversation. The analysis did not
modify the database, send the conversation to a provider, or estimate an invoice.

The shared acceptance path now normalizes the JSON encoding before hashing. The
same rule applies to native checkpoint items. A separate restart defect
discarded the accepted base prompt and guidance projection, so changes already
delivered as settings or guidance updates could move into the system message on
reopen. The generation-qualified request envelope now commits with the context
that uses it. Anthropic Messages also writes a conversation breakpoint after
tool-free turns and keeps the previous user group within reach of a breakpoint.
The [Codex client](https://github.com/openai/codex/blob/main/codex-rs/core/src/client.rs)
also keeps routing at the conversation boundary. Crude's Codex HTTP adapter
previously made session/thread headers from the lifetime of a rebuilt provider
object and omitted the default cache routing key. It now derives all three
from the durable agent and provider route, without enabling server storage.

Run `make test-request-prefix`. The simulated providers enforce the real wire
shapes, retain exact prior prefixes and expose first differences. These tests
separate body size, prefix equality, cache eligibility and continuation IDs.
They do not measure cloud routing, cache retention, or billing. A session
with pre-fix proofs that no longer match its recorded bytes may need one full
upload to establish a new anchor; Crude never fabricates the missing proof.
