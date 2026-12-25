package acp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// lineReader reads newline-delimited messages of any length. A line up to
// max bytes, the connection's byte budget, is returned whole. A longer line
// could not be held anyway: the reader reads it to its end without keeping
// it and returns only its first bytes, so that the connection can still
// find which request or response it was and answer it.
type lineReader struct {
	r    *bufio.Reader
	max  int
	line []byte
}

// oversizedPrefix is how much of a line over the budget the reader keeps to
// find the message's id and method.
const oversizedPrefix = 64 << 10

func newLineReader(r io.Reader, max int) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64<<10), max: max}
}

// next returns the next line without its newline, and its length. When the
// length is over max, the line is only the line's first bytes. The slice is
// valid until the next call. A last line without a newline is returned
// before io.EOF.
func (l *lineReader) next() ([]byte, int, error) {
	l.line = l.line[:0]
	size := 0
	for {
		chunk, err := l.r.ReadSlice('\n')
		size += len(chunk)
		if size <= l.max+1 {
			l.line = append(l.line, chunk...)
		} else if keep := oversizedPrefix - len(l.line); keep > 0 {
			l.line = append(l.line, chunk[:min(keep, len(chunk))]...)
		}
		switch {
		case err == nil:
			size--
			if size <= l.max {
				l.line = l.line[:len(l.line)-1]
			}
			return l.line, size, nil
		case errors.Is(err, bufio.ErrBufferFull):
			if size > l.max+1 && len(l.line) > oversizedPrefix {
				l.line = l.line[:oversizedPrefix]
			}
			continue
		case errors.Is(err, io.EOF) && size > 0:
			return l.line, size, nil
		default:
			return nil, 0, err
		}
	}
}

// oversizedMessage reads the id and method of a message from the first bytes
// of its line. It reads the members of the top-level object in order until
// the prefix ends; JSON-RPC peers write id and method before params.
func oversizedMessage(prefix []byte) (id *json.RawMessage, method string) {
	decoder := json.NewDecoder(bytes.NewReader(prefix))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, ""
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return id, method
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			if key == "method" {
				// A method name longer than the prefix is still a method.
				method = string(bytes.ToValidUTF8(prefix[len(prefix)-min(len(prefix), 64):], nil)) + "..."
			}
			return id, method
		}
		switch key {
		case "id":
			raw := append(json.RawMessage(nil), value...)
			id = &raw
		case "method":
			_ = json.Unmarshal(value, &method)
		}
	}
	return id, method
}
