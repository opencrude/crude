# Command Review Friction

> Status: IN PROGRESS. The 1–2% target is not verified.

Reduce how often ordinary coding work stops for a command decision. Keep
the current modes and hard blocks. Do not add a sandbox or new controls in
this pass. Keep the static result honest: identifying Python or a build
script does not establish what its code will do.

## Measure what the user experiences

Measure static coverage and interruption separately on the same representative
workload. Record the actual shell, number of commands run without review,
reviewed approvals, confirmation prompts, denials, and technical review
failures. Measure at the default 80% confidence on the review connection
under test. Use a labeled holdout: include normal commands with pipes,
launchers and inline scripts, and verify that unauthorized destructive
operations are not approved. Use only synthetic or scrubbed inputs for
remote evaluation. Do not claim 1–2% from a change in category labels.

The local replay of 8,060 commands using the default static policy reduced
unresolved effects from 41.6% to about 27%. Many of the remaining entries
run interpreters or source files. A separate live decision-model probe
approved 22 of 24 synthetic routine cases and recommended blocking all eight
boundary-crossing cases. It does not measure the prompt rate on the real
workload.

## Next checkpoint

1. Measure the complete decision path on a held-out workload and group the
   remaining interruptions by cause: checker, confidence, or request failure.
2. Resolve additional cases only when the exact action provides enough
   evidence. Compare reviewer choices using the same operation, shell and
   user request. Keep opaque execution eligible for review, not implicitly
   allowed.
3. Check native Windows and Linux paths, including a long recovery archive.
   The [performance baselines](../reference/performance-baselines.md) and
   [review settings](../reference/settings.md) own the shipped contracts.

[Codex](https://openai.com/safety-alignment/auto-review/) and
[Claude Code](https://code.claude.com/docs/en/permission-modes.md) use action
review and explicit limits. Codex's published low interruption rate includes
actions that run inside its sandbox, so it is not a static-check target for
Crude. For this pass, use the separate reviewer with the user's intent and
the exact action; do not copy the sandbox architecture.
