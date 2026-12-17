package imagepreview

import (
	"context"
	"errors"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var testMermaidTheme = MermaidTheme{
	Dark: true, Text: color.RGBA{0xe6, 0xe6, 0xe6, 0xff}, Line: color.RGBA{0x8a, 0x8f, 0x98, 0xff},
	Primary: color.RGBA{0x2b, 0x3a, 0x55, 0xff}, Secondary: color.RGBA{0x3a, 0x2b, 0x55, 0xff},
	Tertiary: color.RGBA{0x25, 0x45, 0x3a, 0xff}, Background: color.RGBA{0x1e, 0x1e, 0x1e, 0xff},
	Accents: []color.Color{color.RGBA{0x61, 0xaf, 0xef, 0xff}, color.RGBA{0x98, 0xc3, 0x79, 0xff},
		color.RGBA{0xe5, 0xc0, 0x7b, 0xff}, color.RGBA{0xc6, 0x78, 0xdd, 0xff}, color.RGBA{0xe0, 0x6c, 0x75, 0xff}},
}

// One diagram of each family that Mermaid documents, drawn with no host
// imports and labels outlined as paths.
func TestFitMermaidDrawsEveryFamily(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // Rendering must work without host commands.
	if testing.Short() {
		t.Skip("compiles the Mermaid engine")
	}
	diagrams := map[string]string{
		"flowchart":    "flowchart LR\n  A[Start] --> B{Ready?}\n  B -->|yes| C[Done]\n  B -->|no| A",
		"sequence":     "sequenceDiagram\n  Alice->>Bob: Hello\n  Bob-->>Alice: Hi",
		"class":        "classDiagram\n  Animal <|-- Duck\n  Animal : +int age",
		"state":        "stateDiagram-v2\n  [*] --> Still\n  Still --> Moving\n  Moving --> [*]",
		"er":           "erDiagram\n  CUSTOMER ||--o{ ORDER : places",
		"journey":      "journey\n  title My day\n  section Work\n    Code: 5: Me",
		"gantt":        "gantt\n  dateFormat YYYY-MM-DD\n  section A\n  Task :a1, 2024-01-01, 3d",
		"pie":          "pie title Pets\n  \"Dogs\" : 386\n  \"Cats\" : 85",
		"quadrant":     "quadrantChart\n  title Reach\n  x-axis Low --> High\n  y-axis Low --> High\n  A: [0.3, 0.6]",
		"requirement":  "requirementDiagram\n  requirement test_req {\n  id: 1\n  text: the test text.\n  risk: high\n  verifymethod: test\n  }",
		"gitgraph":     "gitGraph\n  commit\n  branch develop\n  commit\n  checkout main\n  merge develop",
		"c4":           "C4Context\n  Person(a, \"User\")\n  System(b, \"System\")\n  Rel(a, b, \"Uses\")",
		"mindmap":      "mindmap\n  root((Root))\n    A\n    B",
		"timeline":     "timeline\n  title History\n  2002 : LinkedIn\n  2004 : Facebook",
		"sankey":       "sankey-beta\nA,B,10\nB,C,5",
		"xychart":      "xychart-beta\n  x-axis [a, b, c]\n  bar [1, 3, 2]",
		"block":        "block-beta\n  columns 2\n  a b",
		"packet":       "packet-beta\n  0-15: \"Source Port\"\n  16-31: \"Destination Port\"",
		"kanban":       "kanban\n  Todo\n    [Write docs]\n  Done\n    [Ship]",
		"architecture": "architecture-beta\n  group api(cloud)[API]\n  service db(database)[Database] in api\n  service server(server)[Server] in api\n  db:L -- R:server",
		"radar":        "radar-beta\n  axis A, B, C\n  curve c1{1, 2, 3}",
		"treemap":      "treemap-beta\n\"Root\"\n    \"A\": 10\n    \"B\": 20",
		"rtl":          "flowchart LR\n  A[سلام دنیا] --> B[שלום]",
	}
	for name, source := range diagrams {
		t.Run(name, func(t *testing.T) {
			got, err := FitMermaid(context.Background(), source, testMermaidTheme, FitOptions{MaxCols: 80, MaxRows: 30, CellWidth: 9, CellHeight: 18, Protocol: tea.ImageKitty, Fill: true})
			if err != nil {
				t.Fatal(err)
			}
			if got.Resource == nil || !inked(FittedMath{Fitted: got}) {
				t.Fatal("the diagram drew nothing")
			}
			if dir := os.Getenv("CRUDE_MERMAID_PNG"); dir != "" {
				f, _ := os.Create(dir + "/" + name + ".png")
				_ = png.Encode(f, got.Pixels)
				_ = f.Close()
			}
		})
	}
	engine := mermaidCompiler.engine
	if len(engine.code.ImportedFunctions()) != 0 || len(engine.code.ImportedMemories()) != 0 {
		t.Fatal("the Mermaid renderer has host imports")
	}
}

func TestDiagramReusesLayoutAcrossFits(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles the Mermaid engine")
	}
	cache := NewSources()
	defer cache.Close()
	const src = "flowchart LR\n  Open --> Read"
	theme := MermaidTheme{}
	opts := FitOptions{Sources: cache, MaxCols: 48, MaxRows: 20, Fill: true}
	first, err := FitMermaid(t.Context(), src, theme, opts)
	if err != nil {
		t.Fatal(err)
	}
	original, err := cache.diagram(t.Context(), src, theme)
	if err != nil || len(original) == 0 {
		t.Fatal("no vector output", err)
	}
	opts.MaxCols = 22
	next, err := FitMermaid(t.Context(), src, theme, opts)
	if err != nil || next.Cols >= first.Cols {
		t.Fatalf("fit did not change: %d to %d: %v", first.Cols, next.Cols, err)
	}
	reused, err := cache.diagram(t.Context(), src, theme)
	if err != nil || &original[0] != &reused[0] {
		t.Fatal("a resize rebuilt the same vector drawing")
	}
	theme.Dark = true
	changed, err := cache.diagram(t.Context(), src, theme)
	if err != nil || &changed[0] == &original[0] {
		t.Fatal("a theme change reused stale vector output")
	}
}

func TestMermaidReportsErrors(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles the Mermaid engine")
	}
	_, err := MermaidSVG(context.Background(), "flowchart LR\n  A --> ", testMermaidTheme)
	var mermaidErr *MermaidError
	if !errors.As(err, &mermaidErr) || mermaidErr.Message == "" {
		t.Fatalf("MermaidSVG = %v, want a MermaidError", err)
	}
}

func TestThemedMermaidKeepsTheAuthorsTheme(t *testing.T) {
	for _, source := range []string{
		"%%{init: {'theme': 'forest'}}%%\nflowchart LR\n A-->B",
		"---\nconfig:\n  theme: neutral\n---\nflowchart LR\n A-->B",
	} {
		if got := themedMermaid(source, testMermaidTheme); got != source {
			t.Fatalf("themedMermaid changed a diagram with its own theme:\n%s", got)
		}
	}
	got := themedMermaid("---\ntitle: T\n---\nflowchart LR\n A-->B", testMermaidTheme)
	if !strings.HasPrefix(got, "---\ntitle: T\n---\n%%{init: ") || !strings.Contains(got, `"primaryColor":"#2b3a55"`) {
		t.Fatalf("themedMermaid put the theme in the wrong place:\n%s", got)
	}
}
