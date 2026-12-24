package rpccall

import (
	"strings"
	"testing"

	"crude/core/coreprotocol"
	"crude/workspace/fileio"
)

type observedResult struct {
	coreprotocol.FileSearchResult
	encoded bool
}

func (r *observedResult) MarshalMsg(dst []byte) ([]byte, error) {
	r.encoded = true
	return r.FileSearchResult.MarshalMsg(dst)
}

func TestSearchPathsCanExhaustTheRemainingPayload(t *testing.T) {
	line := strings.Repeat("x", MaxResultBytes/16)
	var hits []fileio.ProjectSearchMatch
	for i := range 16 {
		hits = append(hits, fileio.ProjectSearchMatch{Path: "a.txt", Line: i + 1, LineText: line})
	}
	result := &observedResult{FileSearchResult: coreprotocol.PackSearchMatches(hits)}
	reply := RespondValue(coreprotocol.Request{ID: "search"}, result)
	if result.encoded || reply.Error == nil || reply.Error.Code != "payload_limit" || reply.Payload != nil || reply.Value != nil {
		t.Fatalf("oversize search: encoded=%v, error=%v, bytes=%d", result.encoded, reply.Error, len(reply.Payload))
	}
	// Hits on the same line only pay for its bytes once.
	for i := range hits {
		hits[i].Line = 1
	}
	result.FileSearchResult = coreprotocol.PackSearchMatches(hits)
	reply = RespondValue(coreprotocol.Request{ID: "search"}, result)
	if !result.encoded || reply.Error != nil || len(reply.Payload) < result.MinimumPayloadBytes() || len(reply.Payload) > len(line)+4096 {
		t.Fatalf("shared search: encoded=%v, error=%v, bytes=%d", result.encoded, reply.Error, len(reply.Payload))
	}
}
