package mcptools

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// requestHeader numbers a tool request inside the server, so that a call
	// can see that its client went away.
	requestHeader = "X-Crude-Tool-Request"
	// progressInterval is how often a running tool reports to a client that
	// asked for progress. Most clients end a call that reports nothing for a
	// minute.
	progressInterval = 15 * time.Second
)

// Requests remembers the open HTTP requests of a tool server. MCP keeps a call
// alive when its request ends, so only the request tells that nobody waits for
// the result.
type Requests struct {
	mu   sync.Mutex
	open map[string]context.Context
	next uint64
}

// Track numbers a request until the returned function ends it.
func (r *Requests) Track(request *http.Request) (done func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open == nil {
		r.open = map[string]context.Context{}
	}
	r.next++
	id := strconv.FormatUint(r.next, 10)
	r.open[id] = request.Context()
	request.Header.Set(requestHeader, id)
	return func() {
		r.mu.Lock()
		delete(r.open, id)
		r.mu.Unlock()
	}
}

// Gone returns a channel that closes when the client of a call closed its
// request, or nil when the call came in no tracked request.
func (r *Requests) Gone(call *mcp.CallToolRequest) <-chan struct{} {
	if call.Extra == nil || call.Extra.Header == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx := r.open[call.Extra.Header.Get(requestHeader)]; ctx != nil {
		return ctx.Done()
	}
	return nil
}

// Progress tells the client of a call, while the call runs, that it still
// runs. It reports nothing to a client that asked for no progress.
type Progress struct {
	call   *mcp.CallToolRequest
	ticker *time.Ticker
	beats  int
}

// NewProgress starts the reports of a call. Stop ends them.
func NewProgress(call *mcp.CallToolRequest) *Progress {
	return &Progress{call: call, ticker: time.NewTicker(progressInterval)}
}

// Wanted reports whether the client asked for progress.
func (p *Progress) Wanted() bool {
	return p.call.Session != nil && p.call.Params.GetProgressToken() != nil
}

// Due returns the channel that asks for the next report.
func (p *Progress) Due() <-chan time.Time { return p.ticker.C }

// Report sends one report.
func (p *Progress) Report(ctx context.Context) {
	if !p.Wanted() {
		return
	}
	p.beats++
	_ = p.call.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
		ProgressToken: p.call.Params.GetProgressToken(), Progress: float64(p.beats),
		Message: p.call.Params.Name + " still runs in Crude",
	})
}

// Stop ends the reports.
func (p *Progress) Stop() { p.ticker.Stop() }
