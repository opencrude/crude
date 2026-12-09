# Command Palette entries are inconsistent

> Status: Current — open user report (2), 2026-12-09.

## Evidence

IMG27 shows emoji, several unrelated symbols, an entry with no icon and both
**New Unnamed File** and **New File**. The palette copies the icon strings from
`tui/ui/action_registry.go` and substitutes a space for a missing icon. It
sorts by group, then inherits registry order within a group.
`tui/viewmodel/command_palette.go` also shows that the two file commands have
different effects: an unnamed editor buffer and a named file at a location.

## Acceptance

- Every selectable command has a recognizable icon. With Nerd Font off,
  every icon is printable ASCII. With Nerd Font on, every icon is a
  deliberate, relevant Nerd Font glyph. No emoji, blank icon slots,
  per-row ASCII fallbacks or mix of icon sets in either mode.
- Use stable groups and deliberate order within them. Keep common, available
  actions easy to find. Search ranks the useful match first. Labels use short
  verbs and omit repeated group words. **New File** creates a buffer; keep
  file creation at a chosen location distinct where it belongs. Do not lose
  either real action or its shortcut.
- Omit entries that lead nowhere in the current context. In particular,
  plan-only commands must not appear usable when there is no relevant plan
  or evidence. Useful commands remain available in the contexts that support
  them. Check default and filtered lists, context switches, both font modes,
  keyboard and pointer activation, and a narrow window.

Related: [session commands](../reference/session-commands.md) and
[user language](../reference/user-language.md).
