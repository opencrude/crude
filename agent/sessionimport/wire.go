package sessionimport

import "encoding/json"

// Raw source records cross the core protocol as their own bytes. An empty
// value is absent: no JSON document is empty.
func rawJSONToBytes(v json.RawMessage) []byte { return v }
func bytesToRawJSON(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return json.RawMessage(b)
}
