//go:build js

package sessionimport

import (
	"context"
	"errors"
)

// errReadOnTheCore reports a listing or read in the browser. The agents'
// files are on the core's computer, and the readers run there; a browser
// client asks the core.
var errReadOnTheCore = errors.New("the sessions of other agents are read on the core's computer")

// Page lists nothing in the browser; the core lists the sessions.
func (c *Catalog) Page(context.Context, Query) (Page, error) { return Page{}, errReadOnTheCore }

// Read reads nothing in the browser; the core reads the session.
func (c *Catalog) Read(context.Context, Entry) (*Session, error) { return nil, errReadOnTheCore }

// Refresh runs only on the core's computer.
func (*Index) Refresh(context.Context, *Catalog) (RefreshResult, error) {
	return RefreshResult{}, errReadOnTheCore
}

// Latest runs on the core's computer.
func (*Index) Latest(context.Context, *Catalog, Entry) (Opening, error) {
	return Opening{}, errReadOnTheCore
}

// Complete runs on the core's computer.
func (*Index) Complete(context.Context, *Catalog, Entry, string) (*Session, error) {
	return nil, errReadOnTheCore
}

// Newest runs on the core's computer.
func (*Index) Newest(context.Context, *Catalog, Entry) (*Session, error) {
	return nil, errReadOnTheCore
}

// Original reads the program's history only on the core's computer.
func (*Catalog) Original(context.Context, Entry, string) (*Session, error) {
	return nil, errReadOnTheCore
}
