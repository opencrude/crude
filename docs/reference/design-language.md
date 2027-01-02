# Crude design language

> Status: Current reference. The rules that make every surface of Crude look like
> one product, and the shared code that owns each rule.

Crude must feel calm. A person looks at it all day, so nothing asks for attention
that it has not earned. Each rule below has one owner in shared code. A screen
does not paint its own version; it uses the owner, and a new need changes the
owner for all screens.

## Shape says what a thing is

| Shape | Meaning | Used for | Owner |
|---|---|---|---|
| **Place**: small soft corners | where you are, or where you write | rows of lists, trees and menus, fields, lists of choices | `ui.PaintPlace`, `roundRows` |
| **Drop**: ends are half circles, as in Crude's logo | press it | buttons, chips, switches, the hover of an icon button | `ui.PaintDrop` |
| **Panel**: large round corners | a room of the app | sidebar, main area, bottom panel, windows | `ui.WindowFrame`, the shell frame |

- Never draw a row as a drop. A list of drops looks like a list of buttons.
- Filled rows below each other are one place with four corners.
- A fill keeps one column from the side of its panel, so a selection lies in the
  panel and does not touch it.
## Shapes follow the renderer

The component chooses a place, a drop or a panel. It never tests a terminal
name, a screen width or a pointing device to infer drawing support. The same
layout, content, focus, selection, and hit targets work at every level.

- `theme.ShapeMode` is live display state. The safe starting point is
  `SquareShapes`. Draw straight fills, joins, dividers, meters and thumbs.
  Never approximate a curve with steps. Icons are an independent capability.
- `RasterCurves` requires a confirmed image protocol and a drawable cell size.
  The shell draws smooth panel edges. Crude's font can soften places and the
  icon font can round drops. Missing glyphs still get square ends.
- `ShapeCells` means the renderer itself implements the shape instructions,
  as the browser does for touch controls, independently of image negotiation.
  A renderer must opt in explicitly. A narrow external terminal is not one.
- `TokenSet.Curves` applies the shared policy. Line mode stays square.
  `TokenSet.ShapeCells` also checks the direct drawing capability. New
  renderers should implement these same primitives, not new screen layouts.
  This applies to interface geometry, not letters, icons or document artwork.

## Color says that something happened

At rest everything is neutral: text, muted text and gray surfaces.

- **Accent** marks what is open or working. It never decorates.
- **Blue** is the main answer of a dialog and the ink of a link.
- **Green, yellow and red** are results and Git states.

A fill has four steps, and each theme gives them one hue. The order never changes:

| Step | Token | Meaning |
|---|---|---|
| 0 | `ColorBg`, `ColorPopupBg` | at rest |
| 1 | `ColorHover` | under the pointer |
| 2 | `ColorSelection` | open or checked |
| 3 | `TreeCursorBg` | the keys act on it |

High Contrast keeps strong blue fills. Marked text keeps its own color.

## Space instead of lines

- The first column of a panel is its margin. Icons start on the next one. Labels
  start `ui.RowIconColumns` after the icon, in every list.
- Use `TokenSet.OffsetLine` for quarter-row text offsets inside a reserved
  area. A title moves up one quarter and its note down one quarter. Center
  an icon beside both with half a row. Only direct shape renderers can
  move text. A cell terminal keeps the same target and a whole baseline.
- Single actions beside text (Send, Talk, Stop) use `ui.ChipSpan`: a neutral
  footer chip at rest, with the action color on hover.
- In consecutive action rows, keep the full hit area and separate the controls
  with muted ink instead of touching fills. `Button.SetRowAction` uses a themed icon
  and word when they fit. `ActionBar` uses the same style for tight wraps.
  A control that has focus or hover can still use its fill.
- One blank row divides two groups. Use a line only where a blank row cannot do it,
  for example below the tabs.
- Thin connector lines in a tree show which folder holds a file. They have the
  quiet border color and never cross an icon or a name.

## Sidebars

Every sidebar has the same order: the search, the rows that start something new, a
blank row, and the list. It has no title, because the rail names it, and no line.

- A start row (`ui.StartRow`) is a plain row, not a button. Its chevron opens the
  other ways to start.
- Files has the folder of the project above its files. When the files scroll, that
  row shows the path of the folder in view. **New file** and the other commands
  stand at its end.
- Rows are short: an icon, a title, and a mark only while something works or waits.
  Every other detail belongs to the hover card or the details panel.

## Text

- One weight. Bold is only for the open thing and for the title of a window.
- Facts beside a name are muted.
- A long title fades out (`ui.WriteTitle`). Without full colors it ends with `…`.
- The words follow [user language](user-language.md).

## Icons

- One meaning has one icon, and one icon has one meaning. Icons are filled.
- An agent shows the logo of its model everywhere: in Chats, in tabs, in menus and
  in the chat header. Without a known logo it shows the robot (`ui.AgentIcon`).
  In a list its state stands at the end of the row. In a tab a state that a person
  must see takes the place of the logo, so the tab keeps its width.
- Chats have a stack of three solid layers (`TokenSet.ChatIcon`): work with AI that you
  can open again. **New chat** has the plus, as every row that starts something.
- A chat that started in another program has its own variant of the logo
  (`TokenSet.AwayIcon`): a little smaller, with a tilted arrow in the corner. It takes
  the same two cells, so the titles stay in line. Where there are no logos, the
  sign of a link that leads outside takes its place.
- An attachment has the icon of its kind (picture, sound, video, pasted text, MCP
  or the file type), and its pill takes a little of the color of that icon.
- An icon at rest is muted.
- A control whose panel is open keeps a quiet fill with round ends (`SpanStyle.Open`).
- Without a Nerd Font there are no icons and no logos. A bare icon of a rail is then one
  capital letter, and Errand is `E`.

## Motion

Only work moves: the logo of a working agent breathes, and a small arc turns.
The context line in the header (`ui.Level`) glides to its new length, and a soft
light runs along it while the agent works. Its bright end is the part that the last
request added.
In the status line the tide goes over the action that runs, and the last action
stays quiet behind it ([the last action](chat-activity.md#the-last-action)).
Nothing moves to decorate, and nothing moves while Crude waits for a person.
