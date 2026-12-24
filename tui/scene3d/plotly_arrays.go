package scene3d

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// typedArray is how Plotly 6 encodes a numeric array: little-endian values
// of dtype in base64, with an optional "rows, cols" shape.
type typedArray struct {
	DType string          `json:"dtype"`
	BData string          `json:"bdata"`
	Shape json.RawMessage `json:"shape"`
}

func (t *typedArray) values() ([]float64, error) {
	data, err := base64.StdEncoding.DecodeString(t.BData)
	if err != nil {
		return nil, fmt.Errorf("%w: bad typed array data: %v", ErrFormat, err)
	}
	size := map[string]int{"i1": 1, "u1": 1, "i2": 2, "u2": 2, "i4": 4, "u4": 4, "f4": 4, "f8": 8}[t.DType]
	if size == 0 {
		return nil, fmt.Errorf("%w: unknown typed array dtype %q", ErrFormat, t.DType)
	}
	if len(data)%size != 0 {
		return nil, fmt.Errorf("%w: typed array of %d bytes is not a whole number of %s values", ErrFormat, len(data), t.DType)
	}
	n := len(data) / size
	if n > MaxVertices {
		return nil, fmt.Errorf("%w: typed array of %d values", ErrTooLarge, n)
	}
	out := make([]float64, n)
	le := binary.LittleEndian
	for i := range out {
		b := data[i*size:]
		switch t.DType {
		case "i1":
			out[i] = float64(int8(b[0]))
		case "u1":
			out[i] = float64(b[0])
		case "i2":
			out[i] = float64(int16(le.Uint16(b)))
		case "u2":
			out[i] = float64(le.Uint16(b))
		case "i4":
			out[i] = float64(int32(le.Uint32(b)))
		case "u4":
			out[i] = float64(le.Uint32(b))
		case "f4":
			out[i] = float64(math.Float32frombits(le.Uint32(b)))
		case "f8":
			out[i] = math.Float64frombits(le.Uint64(b))
		}
	}
	return out, nil
}

// shape returns the rows and columns of a 2-D typed array, or false for a
// 1-D one. Plotly writes the shape as "rows, cols"; a JSON array is also read.
func (t *typedArray) shape() (rows, cols int, ok bool, err error) {
	raw := bytes.TrimSpace(t.Shape)
	if len(raw) == 0 || string(raw) == "null" {
		return 0, 0, false, nil
	}
	var dims []int
	var text string
	if json.Unmarshal(raw, &text) == nil {
		for part := range strings.SplitSeq(text, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			n, convErr := strconv.Atoi(part)
			if convErr != nil {
				return 0, 0, false, fmt.Errorf("%w: bad typed array shape %q", ErrFormat, text)
			}
			dims = append(dims, n)
		}
	} else if json.Unmarshal(raw, &dims) != nil {
		return 0, 0, false, fmt.Errorf("%w: bad typed array shape", ErrFormat)
	}
	switch {
	case len(dims) == 1:
		return 0, 0, false, nil
	case len(dims) == 2 && dims[0] >= 0 && dims[1] >= 0:
		return dims[0], dims[1], true, nil
	}
	return 0, 0, false, fmt.Errorf("%w: only 1-D and 2-D typed arrays are supported", ErrFormat)
}

func isTypedArray(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{'
}

// plotlyNumbers reads a numeric array: a JSON array, where null and text that
// is not a number read as NaN, or a typed array. A 2-D value is flattened row
// by row.
func plotlyNumbers(raw json.RawMessage) ([]float64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if isTypedArray(raw) {
		var t typedArray
		if err := json.Unmarshal(raw, &t); err != nil || t.DType == "" {
			return nil, fmt.Errorf("%w: expected a numeric array", ErrFormat)
		}
		return t.values()
	}
	if raw[0] != '[' {
		return nil, fmt.Errorf("%w: expected a numeric array", ErrFormat)
	}
	return scanNumbers(raw)
}

// scanNumbers flattens JSON rows in one pass. Each parent holds only rows,
// so closing a child restores row mode without a stack. The caller checked
// the JSON; do not copy and parse each nested array again via plotlyMatrix.
func scanNumbers(raw []byte) ([]float64, error) {
	out := make([]float64, 0, len(raw)/4)
	i, depth := 0, 0
	rows := true
	skipSeparators := func() {
		for i < len(raw) && (raw[i] == ',' || raw[i] == ' ' || raw[i] == '\n' || raw[i] == '\r' || raw[i] == '\t') {
			i++
		}
	}
	for {
		skipSeparators()
		if i >= len(raw) {
			return nil, fmt.Errorf("%w: unterminated array", ErrFormat)
		}
		if raw[i] == ']' {
			depth--
			if depth == 0 {
				return out, nil
			}
			rows = true
			i++
			continue
		}
		if rows {
			switch raw[i] {
			case '[':
				depth++
				i++
				skipSeparators()
				rows = i < len(raw) && (raw[i] == '[' || raw[i] == '{')
			case '{':
				var t typedArray
				d := json.NewDecoder(bytes.NewReader(raw[i:]))
				if err := d.Decode(&t); err != nil || t.DType == "" {
					return nil, fmt.Errorf("%w: expected a numeric array", ErrFormat)
				}
				values, err := t.values()
				if err != nil {
					return nil, err
				}
				if len(values) > MaxVertices-len(out) {
					return nil, fmt.Errorf("%w: array of more than %d values", ErrTooLarge, MaxVertices)
				}
				out = append(out, values...)
				i += int(d.InputOffset())
			default:
				return nil, fmt.Errorf("%w: expected a numeric row", ErrFormat)
			}
			continue
		}
		if len(out) >= MaxVertices {
			return nil, fmt.Errorf("%w: array of more than %d values", ErrTooLarge, MaxVertices)
		}
		switch raw[i] {
		case '"':
			end := i + 1
			for end < len(raw) && raw[end] != '"' {
				if raw[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(raw) {
				return nil, fmt.Errorf("%w: unterminated string", ErrFormat)
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(string(raw[i+1:end])), 64)
			if err != nil {
				v = math.NaN()
			}
			out = append(out, v)
			i = end + 1
		case '[', '{':
			return nil, fmt.Errorf("%w: expected a number in a flat array", ErrFormat)
		default:
			end := i
			for end < len(raw) && raw[end] != ',' && raw[end] != ']' && raw[end] != ' ' && raw[end] != '\n' && raw[end] != '\r' && raw[end] != '\t' {
				end++
			}
			tok := string(raw[i:end])
			var v float64
			switch tok {
			case "null":
				v = math.NaN()
			case "true":
				v = 1
			case "false":
				v = 0
			default:
				var err error
				if v, err = strconv.ParseFloat(tok, 64); err != nil {
					return nil, fmt.Errorf("%w: bad number %q", ErrFormat, tok)
				}
			}
			out = append(out, v)
			i = end
		}
	}
}

// plotlyMatrix reads a 2-D numeric array: a JSON array of rows (each a JSON
// or typed array) or one typed array with a 2-D shape.
func plotlyMatrix(raw json.RawMessage) ([][]float64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if isTypedArray(raw) {
		var t typedArray
		if err := json.Unmarshal(raw, &t); err != nil || t.DType == "" {
			return nil, fmt.Errorf("%w: expected a 2-D numeric array", ErrFormat)
		}
		values, err := t.values()
		if err != nil {
			return nil, err
		}
		rows, cols, ok, err := t.shape()
		if err != nil {
			return nil, err
		}
		if !ok {
			return [][]float64{values}, nil
		}
		// Check the shape against the decoded data before multiplying. The
		// supplied dimensions can each fit an int while their product wraps.
		if rows > 0 && (cols == 0 || cols > len(values)/rows) || rows*cols != len(values) {
			return nil, fmt.Errorf("%w: typed array shape %d × %d does not match %d values", ErrFormat, rows, cols, len(values))
		}
		out := make([][]float64, rows)
		for r := range out {
			out[r] = values[r*cols : (r+1)*cols]
		}
		return out, nil
	}
	if raw[0] != '[' {
		return nil, fmt.Errorf("%w: expected a 2-D numeric array", ErrFormat)
	}
	// A flat array is a single row. Do not first allocate a RawMessage
	// for every individual coordinate.
	if inner := bytes.TrimSpace(raw[1:]); len(inner) > 0 && inner[0] != '[' && inner[0] != '{' && inner[0] != ']' {
		values, err := scanNumbers(raw)
		if err != nil {
			return nil, err
		}
		return [][]float64{values}, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("%w: expected a 2-D numeric array", ErrFormat)
	}
	out := make([][]float64, 0, len(rows))
	total := 0
	for _, row := range rows {
		row = bytes.TrimSpace(row)
		if len(row) > 0 && row[0] != '[' && row[0] != '{' {
			return nil, fmt.Errorf("%w: expected a numeric row", ErrFormat)
		}
		values, err := plotlyNumbers(row)
		if err != nil {
			return nil, err
		}
		total += len(values)
		if total > MaxVertices {
			return nil, fmt.Errorf("%w: array of more than %d values", ErrTooLarge, MaxVertices)
		}
		out = append(out, values)
	}
	return out, nil
}

// plotlyStrings reads an array of strings; other values read as "".
func plotlyStrings(raw json.RawMessage) []string {
	var values []any
	if json.Unmarshal(raw, &values) != nil {
		return nil
	}
	out := make([]string, len(values))
	for i, v := range values {
		if s, ok := v.(string); ok {
			out[i] = s
		}
	}
	return out
}
