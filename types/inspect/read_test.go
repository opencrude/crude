package inspect

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReadBoundedImmutableOwnerPages(t *testing.T) {
	var s Store
	input := Observation{Source: json.RawMessage(`{"process":"core"}`)}
	for i := range 100 {
		input.Records = append(input.Records, Record{Kind: "sample", ID: fmt.Sprint(i), Value: json.RawMessage(`{"label":"` + strings.Repeat(`\u003c`, 80) + `"}`)})
	}
	collects := 0
	page, err := s.Read(t.Context(), "one", Request{View: "events", MaxBytes: 2048}, func(context.Context) (Observation, error) { collects++; return input, nil })
	if err != nil {
		t.Fatal(err)
	}
	input.Records[0].ID = "changed"
	seen := 0
	for {
		raw, _ := json.Marshal(page)
		if len(raw) > 2048 || page.Returned == 0 || page.Offset != seen || page.Total != 100 {
			t.Fatalf("bad page %d/%d bytes=%d", page.Offset, page.Returned, len(raw))
		}
		for _, record := range page.Records {
			if record.ID != fmt.Sprint(seen) {
				t.Fatal("evidence changed", record.ID, seen)
			}
			seen++
		}
		if page.Next == nil {
			break
		}
		if _, err := s.Read(t.Context(), "other", *page.Next, nil); err == nil {
			t.Fatal("foreign owner accepted")
		}
		page, err = s.Read(t.Context(), "one", *page.Next, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen != 100 || collects != 1 || !page.Complete {
		t.Fatal("incomplete immutable read", seen, collects)
	}
	if _, err := s.Read(t.Context(), "one", Request{SnapshotID: page.SnapshotID, Offset: 101}, nil); err == nil {
		t.Fatal("out of bounds accepted")
	}
}

func TestReadExpiryEvictionAndBoundedRetention(t *testing.T) {
	var s Store
	collect := func(context.Context) (Observation, error) {
		return Observation{Records: []Record{{ID: "first", Value: json.RawMessage(`1`)}, {ID: "second", Value: json.RawMessage(`2`)}}}, nil
	}
	page, err := s.Read(t.Context(), "one", Request{View: "rows", Limit: 1}, collect)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	old := s.items[page.SnapshotID]
	old.at = time.Now().Add(-retention)
	s.items[page.SnapshotID] = old
	s.mu.Unlock()
	if _, err := s.Read(t.Context(), "one", *page.Next, nil); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatal("expired evidence admitted", err)
	}
	if _, err := s.Read(t.Context(), "other", *page.Next, collect); err == nil || !strings.Contains(err.Error(), "another owner") {
		t.Fatal("foreign owner read another owner's expired snapshot", err)
	}
	// An expired continuation collects the echoed selectors again, from the
	// requested offset, and names the expired snapshot instead of failing.
	again, err := s.Read(t.Context(), "one", *page.Next, collect)
	if err != nil || again.SnapshotID == page.SnapshotID || again.View != "rows" || again.Offset != 1 || len(again.Records) != 1 || again.Records[0].ID != "second" {
		t.Fatalf("expired continuation not collected again: %+v %v", again, err)
	}
	if len(again.Notes) == 0 || !strings.Contains(again.Notes[0], page.SnapshotID) || !strings.Contains(again.Notes[0], "new observation") {
		t.Fatal("expired continuation hid that its rows are new", again.Notes)
	}
	viewless := *page.Next
	viewless.View = ""
	if _, err := s.Read(t.Context(), "one", viewless, collect); err == nil || !strings.Contains(err.Error(), "view") {
		t.Fatal("expired continuation guessed a view", err)
	}
	// A fresh read may start past the first page and says it is new evidence.
	fresh, err := s.Read(t.Context(), "one", Request{View: "rows", Offset: 1}, collect)
	if err != nil || fresh.Offset != 1 || fresh.Records[0].ID != "second" || len(fresh.Notes) == 0 || !strings.Contains(fresh.Notes[0], "offset 1") {
		t.Fatalf("fresh read at an offset: %+v %v", fresh, err)
	}
	s.mu.Lock()
	clear(s.items)
	s.bytes = 0
	s.mu.Unlock()
	for range maxOwnerSnapshots + 2 {
		if _, err := s.Read(t.Context(), "one", Request{}, collect); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) != maxOwnerSnapshots || s.bytes > maxRetainedBytes {
		t.Fatal("retention exceeded", len(s.items), s.bytes)
	}
	for _, item := range s.items {
		if time.Since(item.at) >= retention {
			t.Fatal("expired evidence retained after collection")
		}
	}
}

// A page smaller than its first record used to be refused, and the reader had
// to send the same read again with a number from the error text.
func TestReadGivesALargeRecordAndBoundsPages(t *testing.T) {
	var s Store
	if _, err := s.Read(t.Context(), "one", Request{Offset: -1}, nil); err == nil {
		t.Fatal("accepted a negative offset")
	}
	for _, size := range []int{2048, 3 * MaxBytes} {
		for _, req := range []Request{{MaxBytes: 1024}, {MaxBytes: 10}, {Limit: 500, MaxBytes: 4 * MaxBytes}} {
			page, err := s.Read(t.Context(), "one", req, func(context.Context) (Observation, error) {
				raw, _ := json.Marshal(strings.Repeat("ж", size/2))
				return Observation{Records: []Record{{ID: "large", Value: raw}, {ID: "next", Value: json.RawMessage(`1`)}}}, nil
			})
			if err != nil || page.Returned == 0 || page.Records[0].ID != "large" {
				t.Fatalf("%d bytes with %+v: %+v %v", size, req, page, err)
			}
			if raw, _ := json.Marshal(page); len(raw) > MaxBytes {
				t.Fatalf("a page of %d bytes", len(raw))
			}
			if cut := strings.Contains(string(page.Records[0].Value), `"cut":true`); cut != (size > MaxBytes) {
				t.Fatalf("%d bytes: cut is %t", size, cut)
			}
			if page.Next != nil {
				if rest, err := s.Read(t.Context(), "one", *page.Next, nil); err != nil || rest.Returned != 1 || rest.Records[0].ID != "next" {
					t.Fatalf("the rest was lost: %+v %v", rest, err)
				}
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Read(ctx, "one", Request{}, func(context.Context) (Observation, error) {
		t.Fatal("cancelled collector ran")
		return Observation{}, nil
	}); err == nil {
		t.Fatal("cancelled accepted")
	}
}
