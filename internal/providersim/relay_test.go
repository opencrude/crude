package providersim

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A relay forwards only a complete request, so the streamed answer stays
// intact when the end of the request body arrives late.
func TestRelayForwardsCompleteRequestsAndKeepsTheStream(t *testing.T) {
	const events = 20
	var complete atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.Close {
			t.Error("the relay allowed a later request to reuse this connection")
		}
		first := make([]byte, 1)
		if _, err := io.ReadFull(r.Body, first); err != nil {
			t.Error(err)
			return
		}
		if !complete.Load() {
			t.Error("the relay forwarded the request before the client sent all of it")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range events {
			_, _ = fmt.Fprintf(w, "data: %d\n\n", i)
			_ = http.NewResponseController(w).Flush()
		}
	}))
	t.Cleanup(backend.Close)
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(Relay(t, httputil.NewSingleHostReverseProxy(target)))
	t.Cleanup(front.Close)
	body, upload := io.Pipe()
	go func() {
		_, _ = upload.Write([]byte(`{"part":1,`))
		time.Sleep(100 * time.Millisecond)
		complete.Store(true)
		_, _ = upload.Write([]byte(`"part":2}`))
		_ = upload.Close()
	}()
	request, err := http.NewRequest(http.MethodPost, front.URL, body)
	if err != nil {
		t.Fatal(err)
	}
	response, err := front.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	stream, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("the relayed stream broke: %v", err)
	}
	if got := strings.Count(string(stream), "data: "); got != events {
		t.Fatalf("the relayed stream has %d of %d events", got, events)
	}
}
