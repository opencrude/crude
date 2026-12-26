package cleanroom

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// Audit directions.
const (
	// ToGuest is a message from the host's agent harness to the clean room.
	ToGuest = "to_guest"
	// FromGuest is a message from the clean room to the host.
	FromGuest = "from_guest"
	// ModelRequest is a model request that the clean room sent through the
	// model relay.
	ModelRequest = "model"
	// Lifecycle is a change of the clean room's virtual machine.
	Lifecycle = "lifecycle"
)

// Audit decisions.
const (
	Allowed   = "allowed"
	Refused   = "refused"
	Rewritten = "rewritten"
)

// AuditRecord is one line of a clean room's audit log. It names a message,
// never its content: the content can hold source code and secrets.
type AuditRecord struct {
	Time      time.Time `json:"time"`
	Direction string    `json:"direction"`
	// Kind is request, response, notification or error for ACP messages.
	Kind   string `json:"kind,omitempty"`
	Method string `json:"method,omitempty"`
	// ID is the JSON-RPC id of a request or response.
	ID       string `json:"id,omitempty"`
	Session  string `json:"session,omitempty"`
	Bytes    int64  `json:"bytes"`
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	// Account, Target, Status and ResponseBytes describe a model request.
	Account       string `json:"account,omitempty"`
	Target        string `json:"target,omitempty"`
	Status        int    `json:"status,omitempty"`
	ResponseBytes int64  `json:"response_bytes,omitempty"`
}

// Audit appends records to a clean room's audit log, one JSON object per
// line. A record is written before the message moves on, so a crash never
// leaves a message that crossed the wall without its record.
type Audit struct {
	mu   sync.Mutex
	file *os.File
	now  func() time.Time
}

// OpenAudit opens or creates an audit log for appending. Only the user can
// read it.
func OpenAudit(path string) (*Audit, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &Audit{file: file, now: time.Now}, nil
}

// Record writes one record. A record that cannot be written stops the
// message: the caller refuses what it cannot audit.
func (a *Audit) Record(record AuditRecord) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if record.Time.IsZero() {
		record.Time = a.now().UTC()
	}
	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = a.file.Write(append(line, '\n'))
	return err
}

// Close closes the log.
func (a *Audit) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.file.Close()
}
