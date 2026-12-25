package cleanroom

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/harness"
)

// maxMessageBytes bounds one ACP message, as the ACP SDK does. A longer line
// from the guest ends the connection.
const maxMessageBytes = 10 << 20

// guestRequests are the requests that the clean room may send to the host:
// questions for the person. Every other request, including the ones for the
// host's files and terminals, is refused.
var guestRequests = map[string]bool{
	acp.ClientMethodSessionRequestPermission: true,
	acp.ClientMethodElicitationCreate:        true,
}

// guestNotifications are the notifications that the clean room may send.
var guestNotifications = map[string]bool{
	acp.ClientMethodSessionUpdate:       true,
	acp.ClientMethodElicitationComplete: true,
	acp.ProtocolMethodCancelRequest:     true,
	acp.ClientMethodQuotaStatusUpdate:   true,
	acp.ClientMethodAuthStatusUpdate:    true,
}

// sessionMethods are the host's requests whose successful answer opens an
// ACP session in the clean room: the answer's sessionId, or for load and
// resume the request's.
var sessionMethods = map[string]bool{
	acp.AgentMethodSessionNew:    true,
	acp.AgentMethodSessionFork:   true,
	acp.AgentMethodSessionLoad:   true,
	acp.AgentMethodSessionResume: true,
}

// Relay is the trampoline's message wall between the host's agent harness
// and the Crude agent in the clean room. The host side reads and writes the
// relay's own streams; the relay reads and writes the guest's. It writes one
// audit record for each message in each direction before the message moves
// on, refuses what the clean room may not ask, and answers a refused guest
// request itself, so the host never sees it.
type Relay struct {
	audit    *Audit
	guestIn  io.WriteCloser
	guestOut io.Reader

	hostRead   *io.PipeReader // the harness's writes
	hostWrite  *io.PipeWriter
	outRead    *io.PipeReader // the harness reads here
	outWrite   *io.PipeWriter
	refusals   chan harness.Refusal
	guestMu    sync.Mutex
	hostMu     sync.Mutex
	mu         sync.Mutex
	pending    map[string]pendingRequest
	guestAsked map[string]string
	sessions   map[string]bool
	done       chan struct{}
	closeOnce  sync.Once
}

type pendingRequest struct {
	method  string
	session string
}

// NewRelay starts a relay over the guest's input and output.
func NewRelay(audit *Audit, guestIn io.WriteCloser, guestOut io.Reader) *Relay {
	r := &Relay{
		audit: audit, guestIn: guestIn, guestOut: guestOut,
		refusals:   make(chan harness.Refusal, 16),
		pending:    make(map[string]pendingRequest),
		guestAsked: make(map[string]string),
		sessions:   make(map[string]bool),
		done:       make(chan struct{}),
	}
	r.hostRead, r.hostWrite = io.Pipe()
	r.outRead, r.outWrite = io.Pipe()
	go r.fromHost()
	go r.fromGuest()
	return r
}

// HostIn is the stream that the harness writes its messages to.
func (r *Relay) HostIn() io.WriteCloser { return r.hostWrite }

// HostOut is the stream that the harness reads the guest's messages from.
func (r *Relay) HostOut() io.ReadCloser { return r.outRead }

// Refusals reports each refused guest message, for the person.
func (r *Relay) Refusals() <-chan harness.Refusal { return r.refusals }

// Done is closed when the guest's output ends.
func (r *Relay) Done() <-chan struct{} { return r.done }

// message is the part of a JSON-RPC message that the relay reads.
type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func (m message) kind() string {
	switch {
	case m.Method != "" && len(m.ID) > 0:
		return "request"
	case m.Method != "":
		return "notification"
	case len(m.Error) > 0:
		return "error"
	}
	return "response"
}

func (m message) id() string { return string(bytes.TrimSpace(m.ID)) }

// fromHost carries the harness's messages to the guest. The harness is the
// host's own code; the relay records its messages and keeps the clean room
// from being offered the host's files or terminals.
func (r *Relay) fromHost() {
	defer func() { _ = r.guestIn.Close() }()
	scanner := bufio.NewScanner(r.hostRead)
	scanner.Buffer(make([]byte, 0, 64<<10), maxMessageBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg message
		record := AuditRecord{Direction: ToGuest, Bytes: int64(len(line)), Decision: Allowed}
		if err := json.Unmarshal(line, &msg); err == nil {
			record.Kind, record.Method, record.ID = msg.kind(), msg.Method, msg.id()
			record.Session = sessionOf(msg.Params)
			switch record.Kind {
			case "request":
				r.mu.Lock()
				r.pending[msg.id()] = pendingRequest{method: msg.Method, session: record.Session}
				r.mu.Unlock()
				if msg.Method == acp.AgentMethodInitialize {
					if rewritten, changed := withoutHostAccess(line); changed {
						line = rewritten
						record.Decision = Rewritten
						record.Reason = "the clean room is offered no file or terminal access to the host"
					}
				}
				if sessionMethods[msg.Method] {
					if rewritten, changed := withoutHostTools(line); changed {
						line = rewritten
						record.Decision = Rewritten
						record.Reason = "the clean room is offered no tool server of the host"
					}
				}
			case "response", "error":
				r.mu.Lock()
				record.Method = r.guestAsked[msg.id()]
				delete(r.guestAsked, msg.id())
				r.mu.Unlock()
			}
		}
		if err := r.audit.Record(record); err != nil {
			_ = r.hostRead.CloseWithError(err)
			return
		}
		if err := r.toGuest(line); err != nil {
			_ = r.hostRead.CloseWithError(err)
			return
		}
	}
}

// fromGuest checks each message of the guest and carries the allowed ones to
// the harness.
func (r *Relay) fromGuest() {
	defer close(r.done)
	defer func() { _ = r.outWrite.Close() }()
	scanner := bufio.NewScanner(r.guestOut)
	scanner.Buffer(make([]byte, 0, 64<<10), maxMessageBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		forward, err := r.checkGuest(line)
		if err != nil {
			_ = r.outWrite.CloseWithError(err)
			return
		}
		if forward {
			if err := r.toHost(line); err != nil {
				return
			}
		}
	}
	if err := scanner.Err(); err != nil {
		reason := "the clean room's output could not be read"
		if errors.Is(err, bufio.ErrTooLong) {
			reason = fmt.Sprintf("the clean room sent a message larger than %d MiB", maxMessageBytes>>20)
		}
		_ = r.audit.Record(AuditRecord{Direction: FromGuest, Decision: Refused, Reason: reason})
		_ = r.outWrite.CloseWithError(errors.New(reason))
	}
}

// checkGuest decides about one guest message and records the decision. It
// reports whether the message goes on to the host.
func (r *Relay) checkGuest(line []byte) (bool, error) {
	record := AuditRecord{Direction: FromGuest, Bytes: int64(len(line)), Decision: Allowed}
	var msg message
	if err := json.Unmarshal(line, &msg); err != nil {
		record.Decision, record.Reason = Refused, "the message is not JSON-RPC"
		return false, r.audit.Record(record)
	}
	record.Kind, record.Method, record.ID = msg.kind(), msg.Method, msg.id()
	record.Session = sessionOf(msg.Params)
	switch record.Kind {
	case "response", "error":
		r.mu.Lock()
		asked, ok := r.pending[msg.id()]
		if ok {
			delete(r.pending, msg.id())
			record.Method = asked.method
			if record.Kind == "response" && sessionMethods[asked.method] {
				if id := sessionOf(msg.Result); id != "" {
					r.sessions[id] = true
				} else if asked.session != "" {
					r.sessions[asked.session] = true
				}
			}
		}
		r.mu.Unlock()
		if !ok {
			record.Decision, record.Reason = Refused, "an answer to a request that the host never sent"
			r.refuse("", "The clean room sent an answer to a request that Crude never sent. Crude dropped it.")
			return false, r.audit.Record(record)
		}
		return true, r.audit.Record(record)
	case "request":
		if reason := r.guestRefusal(msg, record.Session, guestRequests); reason != "" {
			record.Decision, record.Reason = Refused, reason
			if err := r.audit.Record(record); err != nil {
				return false, err
			}
			r.refuse(record.Session, describeRefusal(msg))
			return false, r.toGuest(refusalAnswer(msg, reason))
		}
		r.mu.Lock()
		r.guestAsked[msg.id()] = msg.Method
		r.mu.Unlock()
		return true, r.audit.Record(record)
	default:
		if reason := r.guestRefusal(msg, record.Session, guestNotifications); reason != "" {
			record.Decision, record.Reason = Refused, reason
			if err := r.audit.Record(record); err != nil {
				return false, err
			}
			r.refuse(record.Session, describeRefusal(msg))
			return false, nil
		}
		return true, r.audit.Record(record)
	}
}

// guestRefusal returns why a guest request or notification is refused, or
// nothing when it is allowed.
func (r *Relay) guestRefusal(msg message, session string, allowed map[string]bool) string {
	if !allowed[msg.Method] {
		switch {
		case strings.HasPrefix(msg.Method, "fs/"):
			return "a clean room cannot reach the host's files"
		case strings.HasPrefix(msg.Method, "terminal/"):
			return "a clean room cannot run commands on the host"
		}
		return "the clean room may not send " + msg.Method
	}
	if msg.Method == acp.ProtocolMethodCancelRequest || msg.Method == acp.ClientMethodQuotaStatusUpdate || msg.Method == acp.ClientMethodAuthStatusUpdate {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if session != "" && r.sessions[session] {
		return ""
	}
	if msg.Method == acp.ClientMethodSessionUpdate && session != "" {
		// An agent can report a new session before it answers the request
		// that opens it. While the host opens one, such an update passes; the
		// harness routes it to no turn until the session is known.
		for _, asked := range r.pending {
			if sessionMethods[asked.method] {
				return ""
			}
		}
	}
	return "the message names a session that the host did not open in this clean room"
}

// refuse reports a refusal to the person, without blocking the relay.
func (r *Relay) refuse(session, text string) {
	select {
	case r.refusals <- harness.Refusal{Session: session, Text: text}:
	default:
	}
}

func (r *Relay) toGuest(line []byte) error {
	r.guestMu.Lock()
	defer r.guestMu.Unlock()
	_, err := r.guestIn.Write(append(append([]byte(nil), line...), '\n'))
	return err
}

func (r *Relay) toHost(line []byte) error {
	r.hostMu.Lock()
	defer r.hostMu.Unlock()
	_, err := r.outWrite.Write(append(append([]byte(nil), line...), '\n'))
	return err
}

// Close ends both directions.
func (r *Relay) Close() error {
	r.closeOnce.Do(func() {
		_ = r.hostWrite.Close()
		_ = r.hostRead.Close()
		_ = r.outRead.Close()
		_ = r.guestIn.Close()
	})
	return nil
}

// sessionOf reads the session id that a message's params or result name.
// An elicitation names its session inside its form.
func sessionOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var fields struct {
		SessionID string `json:"sessionId"`
		Session   *struct {
			SessionID string `json:"sessionId"`
		} `json:"session"`
		Form *struct {
			Session *struct {
				SessionID string `json:"sessionId"`
			} `json:"session"`
		} `json:"form"`
	}
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	switch {
	case fields.SessionID != "":
		return fields.SessionID
	case fields.Session != nil:
		return fields.Session.SessionID
	case fields.Form != nil && fields.Form.Session != nil:
		return fields.Form.Session.SessionID
	}
	return ""
}

// withoutHostAccess rewrites an initialize request so the client offers no
// file system and no terminal, whatever the harness wrote.
func withoutHostAccess(line []byte) ([]byte, bool) {
	var request map[string]json.RawMessage
	if json.Unmarshal(line, &request) != nil {
		return line, false
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(request["params"], &params) != nil || params == nil {
		return line, false
	}
	var capabilities map[string]json.RawMessage
	_ = json.Unmarshal(params["clientCapabilities"], &capabilities)
	if capabilities == nil {
		capabilities = map[string]json.RawMessage{}
	}
	closed := map[string]json.RawMessage{
		"fs":       json.RawMessage(`{"readTextFile":false,"writeTextFile":false}`),
		"terminal": json.RawMessage(`false`),
	}
	changed := false
	for key, value := range closed {
		if !bytes.Equal(bytes.ReplaceAll(capabilities[key], []byte(" "), nil), value) {
			capabilities[key] = value
			changed = true
		}
	}
	if !changed {
		return line, false
	}
	params["clientCapabilities"], _ = json.Marshal(capabilities)
	request["params"], _ = json.Marshal(params)
	out, err := json.Marshal(request)
	if err != nil {
		return line, false
	}
	return out, true
}

// withoutHostTools rewrites a request that opens a session so that it names
// no MCP server. A tool server of the host acts on this computer, so the
// clean room must never be given one, whatever the harness wrote.
func withoutHostTools(line []byte) ([]byte, bool) {
	var request map[string]json.RawMessage
	if json.Unmarshal(line, &request) != nil {
		return line, false
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(request["params"], &params) != nil || params == nil {
		return line, false
	}
	servers, ok := params["mcpServers"]
	if !ok || bytes.Equal(bytes.TrimSpace(servers), []byte("[]")) {
		return line, false
	}
	params["mcpServers"] = json.RawMessage("[]")
	request["params"], _ = json.Marshal(params)
	out, err := json.Marshal(request)
	if err != nil {
		return line, false
	}
	return out, true
}

// refusalAnswer is the relay's error answer to a refused guest request.
func refusalAnswer(msg message, reason string) []byte {
	answer, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(msg.ID),
		"error": map[string]any{
			"code":    -32601,
			"message": "Crude refused this request: " + reason + ".",
		},
	})
	return answer
}

// describeRefusal says in words what the clean room asked for.
func describeRefusal(msg message) string {
	var params struct {
		Path    string   `json:"path"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	_ = json.Unmarshal(msg.Params, &params)
	switch msg.Method {
	case acp.ClientMethodFsReadTextFile:
		return fmt.Sprintf("The clean room asked to read %s on this computer. Crude refused: a clean room cannot reach this computer's files.", quoted(params.Path))
	case acp.ClientMethodFsWriteTextFile:
		return fmt.Sprintf("The clean room asked to write %s on this computer. Crude refused: a clean room cannot reach this computer's files.", quoted(params.Path))
	case acp.ClientMethodTerminalCreate:
		command := strings.TrimSpace(strings.Join(append([]string{params.Command}, params.Args...), " "))
		return fmt.Sprintf("The clean room asked to run %s on this computer. Crude refused: commands of a clean room run inside it.", quoted(command))
	}
	if strings.HasPrefix(msg.Method, "terminal/") {
		return "The clean room asked to use a terminal on this computer. Crude refused: commands of a clean room run inside it."
	}
	return fmt.Sprintf("The clean room sent a message that Crude does not accept (%s). Crude refused it.", msg.Method)
}

func quoted(text string) string {
	const limit = 200
	if text == "" {
		return "a path"
	}
	if len(text) > limit {
		text = text[:limit] + "…"
	}
	return "“" + text + "”"
}
