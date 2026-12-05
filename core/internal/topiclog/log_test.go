package topiclog

import (
	"fmt"
	"testing"
)

func TestTopicJournalEvictionRequiresResetAndRetainsCoveredOrder(t *testing.T) {
	var log Log
	for i := 1; i <= JournalEntries+10; i++ {
		log.Publish([]byte(fmt.Sprint(i)))
	}
	if _, _, covered := log.Next(1); covered {
		t.Fatal("evicted cursor presented as a plausible delta")
	}
	for seq := uint64(11); seq < log.Sequence(); seq++ {
		entry, _, covered := log.Next(seq)
		if !covered || entry.Sequence != seq+1 || string(entry.Body) != fmt.Sprint(seq+1) {
			t.Fatalf("covered journal lost order: %+v %v", entry, covered)
		}
	}
	v := log.Observe()
	if v.Entries != 256 || v.EntryCapacity != 256 || v.Evictions != 10 || v.ByteCapacity != 8<<20 || v.Bytes > v.ByteCapacity {
		t.Fatalf("history exceeded retention bounds: %+v", v)
	}
}

func TestLatestStateDoesNotWakeOnDuplicateOrOverwriteReaders(t *testing.T) {
	log := LatestState(1024)
	log.Publish([]byte("previous"))
	old, wake := log.Latest()
	log.Publish([]byte("previous"))
	select {
	case <-wake:
		t.Fatal("a duplicate woke the subscriber")
	default:
	}
	log.Publish([]byte("current"))
	select {
	case <-wake:
	default:
		t.Fatal("the current publication did not wake the subscriber")
	}
	entry, _ := log.Latest()
	if string(old.Body) != "previous" || string(entry.Body) != "current" || entry.Sequence != old.Sequence+1 {
		t.Fatalf("the subscriber lost an immutable snapshot: old=%+v current=%+v", old, entry)
	}
	if v := log.Observe(); v.Entries != 1 || v.ByteCapacity != 1024 || v.Evictions != 0 {
		t.Fatalf("invalid latest-state retention: %+v", v)
	}
}

func TestEmptyHistoryRetainsResumeBoundary(t *testing.T) {
	log := At(1)
	entry, wake, covered := log.Next(1)
	if !covered || entry.Body != nil || log.Sequence() != 1 {
		t.Fatalf("resume invented a delta: %+v covered=%v", entry, covered)
	}
	log.Publish([]byte("first"))
	select {
	case <-wake:
	default:
		t.Fatal("first publication did not wake an existing subscriber")
	}
	entry, _, covered = log.Next(1)
	if !covered || entry.Sequence != 2 || string(entry.Body) != "first" {
		t.Fatalf("first publication did not follow the boundary: %+v", entry)
	}
}
