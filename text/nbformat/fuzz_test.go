package nbformat

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// FuzzParse checks that Parse never panics and that a parsed notebook
// survives Marshal: unchanged it returns the input, serialized in full it
// parses back to an equal model and serializes to the same bytes again, and
// edited it parses back to the edited model.
func FuzzParse(f *testing.F) {
	names, _ := filepath.Glob(filepath.Join("testdata", "*.ipynb"))
	for _, name := range names {
		if data, err := os.ReadFile(name); err == nil {
			f.Add(data)
		}
	}
	for _, s := range []string{
		`{"nbformat":4,"nbformat_minor":5,"metadata":{},"cells":[]}`,
		`{"nbformat":4,"nbformat_minor":2,"cells":[{"cell_type":"code","source":"a\rb","outputs":[{"output_type":"stream","name":"stdout","text":["x\n","y"]}]}]}`,
		`{"cells":[{"cell_type":"markdown","attachments":{"a.png":{"image/png":"AA=="}},"source":["\u00e9\ud83d\ude00\ud800"]}],"nbformat":4,"nbformat_minor":4,"metadata":{"x":[NaN,-Infinity,1.0e5]}}`,
		"{\n  \"nbformat\": 4,\n  \"nbformat_minor\": 5,\n  \"cells\": [{\"cell_type\": \"raw\", \"source\": \"\\/\\u003c\"}]\n}",
		`{"nbformat":4,"nbformat_minor":5,"cells":[{"cell_type":"code","outputs":[{"output_type":"execute_result","data":{"application/json":{"b":1,"a":2}},"execution_count":1.0},{"output_type":"error","traceback":[]}]}]}`,
		`{"nbformat":3,"nbformat_minor":0}`,
		`[1,2]`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		nb, err := Parse(data)
		if err != nil {
			return
		}
		if got := nb.Marshal(); !bytes.Equal(got, data) {
			t.Fatalf("Marshal changed an unchanged notebook: %s", diffAt(got, data))
		}
		fresh := nb.marshalFresh()
		nb2, err := Parse(fresh)
		if err != nil {
			t.Fatalf("serialized notebook does not parse: %v\n%s", err, fresh)
		}
		if err := modelEqual(nb, nb2); err != nil {
			t.Fatalf("model changed after a round trip: %v\n%s", err, fresh)
		}
		if again := nb2.marshalFresh(); !bytes.Equal(again, fresh) {
			t.Fatalf("serialization is not stable: %s", diffAt(again, fresh))
		}
		for _, c := range nb.Cells {
			c.SetSource(c.Source() + "\n\u00e9dit")
			c.Metadata.SetString("fuzz", "1")
			if len(c.Outputs) > 0 && c.Outputs[0].Type == OutputStream {
				c.Outputs[0].Text += "\r\n"
			}
		}
		if _, err := nb.InsertCell(0, CellCode, "new"); err != nil {
			t.Fatal(err)
		}
		edited := nb.Marshal()
		nb3, err := Parse(edited)
		if err != nil {
			t.Fatalf("edited notebook does not parse: %v\n%s", err, edited)
		}
		if err := modelEqual(nb, nb3); err != nil {
			t.Fatalf("edited model changed after a round trip: %v\n%s", err, edited)
		}
	})
}
