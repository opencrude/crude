package usertext

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type carried struct{}

var _ error = carried{}

func (carried) Error() string    { return "store: revision conflict" }
func (carried) UserText() string { return "This draft changed in another place." }

func TestReasonNeverShowsRawErrorText(t *testing.T) {
	_, missing := os.Open(filepath.Join(t.TempDir(), "absent.txt"))
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{fmt.Errorf("save: %w", carried{}), "This draft changed in another place."},
		{fmt.Errorf("load: %w", context.DeadlineExceeded), "The request timed out."},
		{missing, "Crude cannot find absent.txt."},
		{&fs.PathError{Op: "open", Path: "/x/locked.db", Err: fs.ErrPermission}, "Crude does not have permission to use locked.db."},
		{errors.New("clientstate: draft revision conflict"), ""},
		{errors.New("Provider: raw error output can end in a period."), ""},
	} {
		got := Reason(tc.err)
		if got != tc.want {
			t.Errorf("Reason(%v) = %q, want %q", tc.err, got, tc.want)
		}
		if tc.err != nil && got != "" && strings.Contains(got, tc.err.Error()) {
			t.Errorf("Reason(%v) repeats the raw error text", tc.err)
		}
	}
}

func TestFailureWritesWhatFailedThenTheReason(t *testing.T) {
	if got := Failure("could not open the workspace", context.DeadlineExceeded); got != "Could not open the workspace. The request timed out." {
		t.Fatal(got)
	}
	if got := Failure("Could not save the draft.", errors.New("clientstate: draft revision conflict")); got != "Could not save the draft." {
		t.Fatalf("unknown error leaked into the headline: %q", got)
	}
}
