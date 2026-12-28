// Package rpccall binds typed core requests and results without an actor.
package rpccall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/corewire"
)

// DecodeRequest decodes a request's payload in the encoding it carries.
func DecodeRequest(request coreprotocol.Request, value coreprotocol.Target) error {
	if request.JSON {
		return DecodeJSON(request.Payload, value)
	}
	return coreprotocol.Decode(request.Payload, value)
}

// DecodeJSON strictly decodes one JSON document: unknown fields and trailing
// values are errors.
func DecodeJSON(raw []byte, value any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	if len(bytes.Trim(raw[d.InputOffset():], " \t\r\n")) != 0 {
		return errors.New("trailing JSON")
	}
	return nil
}

// MaxResultBytes reserves the response envelope inside the wire message.
const MaxResultBytes = corewire.MaxMessage - 1024

// Respond encodes a result value. Any value whose pointer has a generated
// codec is accepted, so callers pass values as they hold them.
func Respond[T any, P interface {
	*T
	coreprotocol.Value
}](request coreprotocol.Request, value T) coreprotocol.Response {
	return respond(request, P(&value), value)
}

// RespondValue encodes a result boxed by wire or already a codec value.
func RespondValue(request coreprotocol.Request, v coreprotocol.Value) coreprotocol.Response {
	return respond(request, v, v)
}

func respond(request coreprotocol.Request, value coreprotocol.Value, retained any) coreprotocol.Response {
	// Avoid reserving an entire result that cannot fit. Only a lower bound
	// can reject before encoding; the final byte check remains authoritative.
	if sized, ok := value.(interface{ MinimumPayloadBytes() int }); ok && sized.MinimumPayloadBytes() > MaxResultBytes {
		return Fault(request, "payload_limit", "result exceeds the message size limit")
	}
	data, err := coreprotocol.Marshal(value)
	if err != nil {
		return FaultOf(request, "encode_failed", err)
	}
	if len(data) > MaxResultBytes {
		return Fault(request, "payload_limit", "result exceeds the message size limit")
	}
	return coreprotocol.Response{ID: request.ID, Payload: data, Value: retained}
}

// Fault builds a failed response for a protocol problem that has no error value.
func Fault(request coreprotocol.Request, code, message string) coreprotocol.Response {
	return coreprotocol.Response{ID: request.ID, Error: &coreprotocol.Fault{Code: code, Message: message}}
}

// FaultOf builds the failed response for err. Use it whenever there is an error:
// it keeps the reason that the person can read, which text alone loses.
func FaultOf(request coreprotocol.Request, code string, err error) coreprotocol.Response {
	return coreprotocol.Response{ID: request.ID, Error: coreprotocol.NewFault(code, err)}
}

// Bind validates input on the actor and returns the operation for its worker.
// A classifier may override service_failed for an operation error.
func Bind[I, O any, PI interface {
	*I
	coreprotocol.Target
}, PO interface {
	*O
	coreprotocol.Value
}](request coreprotocol.Request, run func(context.Context, I) (O, error), classify func(error) string) (func(context.Context) coreprotocol.Response, bool) {
	var input I
	if err := DecodeRequest(request, PI(&input)); err != nil {
		return func(context.Context) coreprotocol.Response { return FaultOf(request, "invalid_request", err) }, true
	}
	return func(ctx context.Context) coreprotocol.Response {
		out, err := run(ctx, input)
		result := Respond[O, PO](request, out)
		if err != nil {
			code := "service_failed"
			if classify != nil {
				if classified := classify(err); classified != "" {
					code = classified
				}
			}
			result.Error = coreprotocol.NewFault(code, err)
		}
		return result
	}, true
}
