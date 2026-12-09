# Language server setup has redundant text and broken window controls

> Status: Current — open user report (8), 2026-12-09.

## Evidence

IMG33 shows **Set up code intelligence**, a clipped explanation and prose
about what Crude cannot download. Project information is repeated. The user
reports that dragging and clicking the visible close button do not work
from Language Tools. The window requests movable and closable behavior
already, so test pointer routing and ownership with Settings beneath it
before assigning a cause. See `tui/viewmodel/project_tools.go` and
`tui/screens/toolsetup/screen.go`.

## Acceptance

- Use **Set up servers with Errand** as the title. Remove the redundant hint
  and download-limit explanation. Keep the choices and useful details such
  as source, version and prerequisites, without repeating the project
  location or hiding a material choice.
- Drag by the title bar and close with the displayed ×. Test from Language
  Tools over Settings and from the initial setup entry point, at desktop
  and narrow sizes. Esc follows the same close behavior; focus returns to
  the origin. Close does not submit, record a refusal, or start Errand.
  Keep the existing distinction for a deliberate **Not now** decision.
- Use the shared frame and routing contract. Check for the same failure on
  other movable or closable overlays; do not add a one-window mouse bypass.
  Late work from a dismissed window cannot reopen it or affect a new one.

Related: [shell host and frames](../architecture/shell-host.md) and
[project tool setup](../reference/settings.md#project-tool-setup).
