// Package usertext turns failures into the words Crude shows to a user. It
// follows docs/reference/user-language.md: a headline says what failed and,
// when Crude knows it, the reason and the next step. Raw error text is
// technical detail. It goes in a detail field or the log, never in a headline.
package usertext

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"path/filepath"
	"strings"
)

// Texter is an error that carries its own user text: one or two short
// sentences that say why the operation failed and what the user can do.
type Texter interface {
	UserText() string
}

// InputError tells the user how to correct a rejected value. It is used as
// a value, often a constant, never as a pointer.
type InputError string

var _ error = InputError("")

// Error returns the validation instruction.
func (e InputError) Error() string { return string(e) }

// UserText returns the instruction to correct the input.
func (e InputError) UserText() string { return string(e) }

// Explain gives cause the words that a person reads. The log keeps both.
func Explain(reason string, cause error) error { return &explained{reason, cause} }

type explained struct {
	reason string
	cause  error
}

func (e *explained) Error() string    { return e.reason + " " + e.cause.Error() }
func (e *explained) Unwrap() error    { return e.cause }
func (e *explained) UserText() string { return e.reason }

// DiskFull is the recovery instruction shared by local and connected saves.
const DiskFull = "The disk is full. Free some space."

// Reason returns the plain reason for err, or "" when Crude has no user text
// for it. It never returns the raw error text.
func Reason(err error) string {
	if err == nil {
		return ""
	}
	var texter Texter
	if errors.As(err, &texter) {
		if text := strings.TrimSpace(texter.UserText()); text != "" {
			return text
		}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "The request timed out."
	case errors.Is(err, context.Canceled):
		return "The request stopped."
	case errors.Is(err, fs.ErrNotExist):
		return "Crude cannot find " + subject(err) + "."
	case errors.Is(err, fs.ErrPermission):
		return "Crude does not have permission to use " + subject(err) + "."
	case errors.Is(err, fs.ErrExist):
		return capital(subject(err)) + " already exists."
	case IsDiskFull(err):
		return DiskFull
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "The network did not answer in time."
	}
	return ""
}

// ReasonOr returns the reason for err, or fallback when Crude has none.
func ReasonOr(err error, fallback string) string {
	if reason := Reason(err); reason != "" {
		return reason
	}
	return Sentence(fallback)
}

// Failure joins what failed with its reason when Crude knows one:
// "Could not save main.go. The disk is full. Free some space, then try again."
// what is a short sentence such as "Could not save main.go".
func Failure(what string, err error) string {
	return Join(what, Reason(err))
}

// Detail is the technical text of err for a detail field. It is empty when
// err is nil.
func Detail(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Join writes each non-empty part as a sentence and joins them with spaces.
func Join(parts ...string) string {
	var out []string
	for _, part := range parts {
		if part = Sentence(part); part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, " ")
}

// Sentence trims text, starts it with a capital letter and ends it with a
// period when it has no final punctuation.
func Sentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	text = capital(text)
	for _, end := range []string{".", "!", "?", ":", "…"} {
		if strings.HasSuffix(text, end) {
			return text
		}
	}
	return text + "."
}

func capital(text string) string {
	if text == "" || text[0] < 'a' || text[0] > 'z' {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// subject names the file in a path error, or "the file".
func subject(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && pathErr.Path != "" {
		return filepath.Base(pathErr.Path)
	}
	return "the file"
}
