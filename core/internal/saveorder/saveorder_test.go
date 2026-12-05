package saveorder

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"

	"crude/text/textencoding"
)

func TestFirstSaveOrdersOnlyTheNextEncodingReview(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "new.txt")
	synctest.Test(t, func(t *testing.T) {
		var order Order
		order.SetCoverage(true)
		if order.Track("draft", root, path, textencoding.UTF16LE) == nil {
			t.Fatal("first save in an observed directory was not tracked")
		}
		if err := order.BeforeConversion(t.Context(), "draft", textencoding.UTF16LE); err != nil {
			t.Fatal("ordinary save waited for a conversion review:", err)
		}
		result := make(chan error, 1)
		go func() { result <- order.BeforeConversion(t.Context(), "draft", textencoding.UTF8BOM) }()
		synctest.Wait()
		order.Created(t.Context(), filepath.Join(root, "different.txt"))
		old, cancel := context.WithCancel(t.Context())
		cancel()
		order.Created(old, path)
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("conversion started without its create notification: %v", err)
		default:
		}
		order.Created(t.Context(), path)
		if err := <-result; err != nil {
			t.Fatal("the delivered creation still blocked the conversion:", err)
		}
	})
}

func TestFirstSaveMissingObservationNeverAuthorizesAWrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "new.txt")
	synctest.Test(t, func(t *testing.T) {
		var order Order
		order.SetCoverage(true)
		for _, other := range []string{filepath.Join(root, ".git", "file"), filepath.Join(filepath.Dir(root), "outside.txt")} {
			if order.Track("unused", root, other, textencoding.UTF16LE) != nil {
				t.Fatal("waited on a path outside the project notification feed")
			}
		}
		first := order.Track("draft", root, path, textencoding.UTF16LE)
		order.Discard("draft", first) // an unsuccessful first save
		second := order.Track("draft", root, path, textencoding.UTF16LE)
		if second == nil || second == first {
			t.Fatal("a later first save did not get its own observation")
		}
		order.Discard("draft", first)
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if err := order.BeforeConversion(cancelled, "draft", textencoding.UTF8); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled conversion: %v", err)
		}
		if err := order.BeforeConversion(t.Context(), "draft", textencoding.UTF8); err == nil {
			t.Fatal("the deadline or the old save released the conversion")
		}
		// A retry goes to the ordinary reviewed write, which still refuses
		// a late creation; a lost notification never blocks it for good.
		if err := order.BeforeConversion(t.Context(), "draft", textencoding.UTF8); err != nil {
			t.Fatal("a retry after the deadline still waited for the lost notification:", err)
		}
		other := filepath.Join(root, "other.txt")
		if order.Track("other", root, other, textencoding.UTF16LE) == nil {
			t.Fatal("a second first save was not tracked")
		}
		result := make(chan error, 1)
		go func() { result <- order.BeforeConversion(t.Context(), "other", textencoding.UTF8) }()
		synctest.Wait()
		order.SetCoverage(false)
		if err := <-result; err == nil {
			t.Fatal("loss of observation was reported as delivery")
		}
		if order.Track("unwatched", root, path, textencoding.UTF16LE) != nil {
			t.Fatal("registered for notifications during a coverage gap")
		}
	})
}
