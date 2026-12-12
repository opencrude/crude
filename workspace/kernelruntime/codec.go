package kernelruntime

import "encoding/json"

// Event content crosses the core protocol as its own JSON bytes. Empty
// content is absent, because no Jupyter content is an empty document.
func rawJSONToBytes(v json.RawMessage) []byte { return v }
func bytesToRawJSON(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return json.RawMessage(b)
}
