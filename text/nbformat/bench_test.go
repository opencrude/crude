package nbformat

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
)

var denseOnce = sync.OnceValue(buildDenseNotebook)

// buildDenseNotebook returns a 500-cell notebook with several MB of outputs:
// streams on every code cell, a PNG every 5th cell and JSON plus Plotly data
// every 10th cell.
func buildDenseNotebook() []byte {
	rng := rand.New(rand.NewPCG(1, 2))
	nb := New()
	nb.SetKernelspec("python3", "Python 3 (ipykernel)", "python")
	png := make([]byte, 24<<10)
	for i := range png {
		png[i] = byte(rng.Uint32())
	}
	pngText := base64.StdEncoding.EncodeToString(png) + "\n"
	var stream strings.Builder
	for i := range 40 {
		fmt.Fprintf(&stream, "epoch %d: loss=%.6f accuracy=%.4f é\n", i, rng.Float64(), rng.Float64())
	}
	nums := make([]float64, 2000)
	for i := range nums {
		nums[i] = rng.Float64() * 100
	}
	plot, _ := json.Marshal(map[string]any{
		"data":   []any{map[string]any{"type": "scatter", "x": nums[:1000], "y": nums[1000:]}},
		"layout": map[string]any{"title": map[string]any{"text": "dense"}},
	})
	for i := range 500 {
		if i%4 == 3 {
			_, _ = nb.InsertCell(i, CellMarkdown, fmt.Sprintf("## Section %d\n\nSome text with *markdown* and $x^%d$.\n", i, i))
			continue
		}
		c, _ := nb.InsertCell(i, CellCode, fmt.Sprintf("import numpy as np\nfor i in range(%d):\n    print(i)\nresult = np.arange(%d)\n", i, i))
		n := i + 1
		c.ExecutionCount = &n
		msg, _ := json.Marshal(map[string]string{"name": "stdout", "text": stream.String()})
		o, _ := OutputFromMessage("stream", msg)
		c.AppendOutput(o)
		if i%5 == 0 {
			msg, _ = json.Marshal(map[string]any{
				"data":     map[string]any{"image/png": pngText, "text/plain": "<Figure size 640x480 with 1 Axes>"},
				"metadata": map[string]any{"image/png": map[string]int{"width": 640, "height": 480}},
			})
			o, _ = OutputFromMessage("display_data", msg)
			c.AppendOutput(o)
		}
		if i%10 == 0 {
			msg, _ = json.Marshal(map[string]any{
				"execution_count": n,
				"data": map[string]any{
					"text/plain":                     "Figure()",
					"application/json":               map[string]any{"values": nums[:200]},
					"application/vnd.plotly.v1+json": json.RawMessage(plot),
				},
				"metadata": map[string]any{},
			})
			o, _ = OutputFromMessage("execute_result", msg)
			c.AppendOutput(o)
		}
	}
	return nb.Marshal()
}

func BenchmarkParse(b *testing.B) {
	data := denseOnce()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse(data); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkMarshalUnchanged measures Marshal of an opened notebook, which
// must return the original bytes.
func BenchmarkMarshalUnchanged(b *testing.B) {
	data := denseOnce()
	nb, err := Parse(data)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		nb.Marshal()
	}
}

// BenchmarkMarshalEdited measures Marshal after one source edit, which
// serializes the whole file.
func BenchmarkMarshalEdited(b *testing.B) {
	data := denseOnce()
	nb, err := Parse(data)
	if err != nil {
		b.Fatal(err)
	}
	nb.Cells[250].SetSource("edited\n")
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		nb.Marshal()
	}
}
