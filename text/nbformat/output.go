package nbformat

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// OutputType is an output's output_type. A type other than the four
// constants is an unknown type; it keeps its saved name and all its keys.
type OutputType string

// The output types of nbformat 4.
const (
	OutputStream        OutputType = "stream"
	OutputDisplayData   OutputType = "display_data"
	OutputExecuteResult OutputType = "execute_result"
	OutputError         OutputType = "error"
)

// Output is one output of a code cell. Fields that the output type does not
// use are ignored: Name and Text belong to stream outputs; Data and Metadata
// to display_data and execute_result; ExecutionCount to execute_result;
// EName, EValue and Traceback to error outputs.
type Output struct {
	Type OutputType
	// Name is the stream name: "stdout" or "stderr".
	Name string
	// Text is the stream text, joined from its saved lines.
	Text     string
	Data     Bundle
	Metadata Object
	// ExecutionCount is nil for JSON null.
	ExecutionCount *int
	EName          string
	EValue         string
	// Traceback holds the traceback lines, which usually contain ANSI escapes.
	Traceback []string

	displayID string

	raw           *node
	origType      OutputType
	origName      string
	origText      string
	origData      *node
	origMetadata  *node
	origEC        *int
	origEName     string
	origEValue    string
	origTraceback []string
}

var outputSchema = newSchema("data", "ename", "evalue", "execution_count", "metadata", "name", "output_type", "text", "traceback")

const (
	ofData = iota
	ofEName
	ofEValue
	ofCount
	ofMetadata
	ofName
	ofType
	ofText
	ofTraceback
)

var defaultOutputOrder = []string{"output_type", "name", "text", "data", "execution_count", "metadata", "ename", "evalue", "traceback"}

// outputFields lists the keys each known output type owns.
func outputFields(t OutputType) uint32 {
	switch t {
	case OutputStream:
		return 1<<ofName | 1<<ofText
	case OutputDisplayData:
		return 1<<ofData | 1<<ofMetadata
	case OutputExecuteResult:
		return 1<<ofData | 1<<ofMetadata | 1<<ofCount
	case OutputError:
		return 1<<ofEName | 1<<ofEValue | 1<<ofTraceback
	}
	return 0
}

// DisplayID returns the display id the kernel sent with the output in
// transient.display_id. It is kept in memory only, like Jupyter does.
func (o *Output) DisplayID() string { return o.displayID }

// DataText returns the text value of a MIME type in Data.
func (o *Output) DataText(mime string) (string, bool) { return o.Data.Text(mime) }

// JSON returns the JSON value of a MIME type in Data.
func (o *Output) JSON(mime string) (json.RawMessage, bool) { return o.Data.JSON(mime) }

// MIMETypes returns the MIME types in Data in stored order.
func (o *Output) MIMETypes() []string { return o.Data.MIMETypes() }

// PreferredMIME returns the first MIME type in order that Data has.
func (o *Output) PreferredMIME(order []string) (string, bool) { return o.Data.Preferred(order) }

func stringField(n *node, key string) (string, error) {
	v := n.lookup(key)
	if v == nil {
		return "", nil
	}
	if v.kind != kindString {
		return "", fmt.Errorf("%s is not a string", key)
	}
	return v.text(), nil
}

func textField(n *node, key string) (string, error) {
	v := n.lookup(key)
	if v == nil {
		return "", nil
	}
	if v.kind != kindString && !v.stringList() {
		return "", fmt.Errorf("%s is not a string or a list of strings", key)
	}
	return v.joined(), nil
}

func countField(n *node) (*int, error) {
	v := n.lookup("execution_count")
	if v == nil || v.kind == kindNull {
		return nil, nil
	}
	ec, ok := intValue(v)
	if !ok {
		return nil, errors.New("execution_count is not an integer or null")
	}
	return &ec, nil
}

func tracebackField(n *node) ([]string, error) {
	v := n.lookup("traceback")
	if v == nil {
		return nil, nil
	}
	if !v.stringList() {
		return nil, errors.New("traceback is not a list of strings")
	}
	tb := make([]string, len(v.items))
	for i, it := range v.items {
		tb[i] = it.text()
	}
	return tb, nil
}

// readOutput fills the modeled fields of o from an output object.
func readOutput(o *Output, n *node) error {
	t := n.lookup("output_type")
	if t == nil {
		return errors.New("output_type is missing")
	}
	if t.kind != kindString {
		return errors.New("output_type is not a string")
	}
	o.Type = OutputType(t.text())
	var err error
	switch o.Type {
	case OutputStream:
		if o.Name, err = stringField(n, "name"); err != nil {
			return err
		}
		if o.Text, err = textField(n, "text"); err != nil {
			return err
		}
	case OutputDisplayData, OutputExecuteResult:
		if v := n.lookup("data"); v != nil {
			if v.kind != kindObject {
				return errors.New("data is not an object")
			}
			o.Data = bundleFromNode(v)
		}
		if v := n.lookup("metadata"); v != nil {
			if v.kind != kindObject {
				return errors.New("metadata is not an object")
			}
			o.Metadata = objectView(v)
		}
		if o.Type == OutputExecuteResult {
			if o.ExecutionCount, err = countField(n); err != nil {
				return err
			}
		}
	case OutputError:
		if o.EName, err = stringField(n, "ename"); err != nil {
			return err
		}
		if o.EValue, err = stringField(n, "evalue"); err != nil {
			return err
		}
		if o.Traceback, err = tracebackField(n); err != nil {
			return err
		}
	}
	return nil
}

func parseOutput(n *node) (*Output, error) {
	if n.kind != kindObject {
		return nil, errors.New("the output is not a JSON object")
	}
	o := &Output{raw: n}
	if err := readOutput(o, n); err != nil {
		return nil, err
	}
	o.origType, o.origName, o.origText = o.Type, o.Name, o.Text
	o.origData, o.origMetadata = o.Data.orig, o.Metadata.n
	if o.ExecutionCount != nil {
		ec := *o.ExecutionCount
		o.origEC = &ec
	}
	o.origEName, o.origEValue = o.EName, o.EValue
	o.origTraceback = slices.Clone(o.Traceback)
	return o, nil
}

// OutputFromMessage converts the content of a Jupyter messaging protocol 5.x
// IOPub message into an output, like nbformat's output_from_msg. msgType is
// stream, display_data, update_display_data, execute_result or error. An
// update_display_data message gives a display_data output to pass to
// UpdateDisplay. The transient display_id is kept in memory (DisplayID) and
// is never saved.
func OutputFromMessage(msgType string, content json.RawMessage) (*Output, error) {
	n, err := parseJSON(string(content))
	if err != nil {
		return nil, fmt.Errorf("%s message: %w", msgType, err)
	}
	if n.kind != kindObject {
		return nil, fmt.Errorf("%s message content is not a JSON object", msgType)
	}
	o := &Output{}
	switch msgType {
	case "stream":
		o.Type = OutputStream
		if o.Name, err = stringField(n, "name"); err == nil {
			o.Text, err = textField(n, "text")
		}
	case "display_data", "update_display_data", "execute_result":
		o.Type = OutputDisplayData
		if msgType == "execute_result" {
			o.Type = OutputExecuteResult
			o.ExecutionCount, err = countField(n)
		}
		o.Data = freshBundle(objectNode(nil))
		if v := n.lookup("data"); v != nil {
			if v.kind != kindObject {
				return nil, fmt.Errorf("%s message: data is not an object", msgType)
			}
			o.Data = freshBundle(v)
		}
		o.Metadata = objectView(objectNode(nil))
		if v := n.lookup("metadata"); v != nil {
			if v.kind != kindObject {
				return nil, fmt.Errorf("%s message: metadata is not an object", msgType)
			}
			o.Metadata = objectView(v)
		}
		if tr := n.lookup("transient"); tr != nil && tr.kind == kindObject {
			if id := tr.lookup("display_id"); id != nil && id.kind == kindString {
				o.displayID = id.text()
			}
		}
	case "error":
		o.Type = OutputError
		if o.EName, err = stringField(n, "ename"); err == nil {
			if o.EValue, err = stringField(n, "evalue"); err == nil {
				o.Traceback, err = tracebackField(n)
			}
		}
		if o.Traceback == nil && err == nil {
			o.Traceback = []string{}
		}
	default:
		return nil, fmt.Errorf("%q is not an output message type", msgType)
	}
	if err != nil {
		return nil, fmt.Errorf("%s message: %w", msgType, err)
	}
	return o, nil
}

func (o *Output) toNode(ctx *marshalCtx) (*node, bool) {
	raw := o.raw
	var res [9]fieldResult
	if o.Type == o.origType {
		res[ofType] = keep(raw.lookup("output_type"), stringNode(string(o.Type)))
	} else {
		res[ofType] = replace(stringNode(string(o.Type)))
	}
	cur, old := outputFields(o.Type), outputFields(o.origType)
	for f := range res {
		bit := uint32(1) << f
		if f == ofType || (cur|old)&bit == 0 {
			continue
		}
		if cur&bit == 0 {
			res[f] = replace(nil)
			continue
		}
		key := outputSchema.keys[f]
		orig := raw.lookup(key)
		switch f {
		case ofName:
			res[f] = stringResult(o.Name, o.origName, orig)
		case ofEName:
			res[f] = stringResult(o.EName, o.origEName, orig)
		case ofEValue:
			res[f] = stringResult(o.EValue, o.origEValue, orig)
		case ofText:
			if o.Text == o.origText && o.Type == o.origType {
				res[f] = keep(orig, ctx.textNode("", true))
			} else {
				res[f] = replace(ctx.textNode(o.Text, true))
			}
		case ofData:
			n, ch := o.Data.toNode(ctx, o.origData)
			if ch || o.Type != o.origType && orig == nil {
				res[f] = replace(n)
			} else {
				res[f] = keep(orig, n)
			}
		case ofMetadata:
			res[f] = objectResult(&o.Metadata, o.origMetadata)
		case ofCount:
			if eqInt(o.ExecutionCount, o.origEC) && o.Type == o.origType {
				res[f] = keep(orig, nullNode)
			} else {
				res[f] = replace(intNode(o.ExecutionCount))
			}
		case ofTraceback:
			if slices.Equal(o.Traceback, o.origTraceback) && o.Type == o.origType {
				res[f] = keep(orig, arrayNode(nil))
			} else {
				res[f] = replace(stringsNode(o.Traceback))
			}
		}
	}
	return outputSchema.build(raw, res[:], ctx.outputOrder)
}

func stringResult(v, orig string, origNode *node) fieldResult {
	if v == orig {
		return keep(origNode, stringNode(v))
	}
	return replace(stringNode(v))
}

// AppendOutput adds an output from the kernel like a Jupyter frontend does:
// it first applies a pending ClearOutputsOnNext, merges a stream output into
// a directly preceding stream output of the same name, and resolves carriage
// returns and backspaces in stream text as JupyterLab does, so progress bars
// are saved as their final state.
func (c *Cell) AppendOutput(o *Output) {
	if c.clearNext {
		c.Outputs = []*Output{}
		c.clearNext = false
	}
	if o.Type == OutputStream {
		if n := len(c.Outputs); n > 0 {
			last := c.Outputs[n-1]
			if last.Type == OutputStream && last.Name == o.Name {
				last.Text = ResolveCarriageReturns(last.Text + o.Text)
				return
			}
		}
		o.Text = ResolveCarriageReturns(o.Text)
	}
	c.Outputs = append(c.Outputs, o)
}

// ClearOutputs removes the cell's outputs (a kernel clear_output without
// wait). The execution count is kept.
func (c *Cell) ClearOutputs() {
	c.Outputs = []*Output{}
	c.clearNext = false
}

// ClearOutputsOnNext implements clear_output(wait=True): the outputs are
// cleared when the next output is appended, so a redraw does not flicker.
func (c *Cell) ClearOutputsOnNext() { c.clearNext = true }

// UpdateDisplay applies an update_display_data message: every output in the
// notebook that was created with displayID gets the data and metadata of o
// and becomes a display_data output, as in JupyterLab. It returns the number
// of outputs updated.
func (nb *Notebook) UpdateDisplay(displayID string, o *Output) int {
	if displayID == "" {
		return 0
	}
	count := 0
	for _, c := range nb.Cells {
		for _, out := range c.Outputs {
			if out.displayID != displayID {
				continue
			}
			out.Type = OutputDisplayData
			out.Data = o.Data.clone()
			out.Metadata = o.Metadata.clone()
			out.ExecutionCount = nil
			count++
		}
	}
	return count
}
