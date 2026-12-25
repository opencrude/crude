package commandrun

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"
	"weak"

	"crude/types/command"
)

func TestRetainedTaskReleasesLaunchContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New()
		defer m.CloseAndWait()
		// Activation contexts can hold the agent and its entire turn history.
		// Keep the small job and its output, not those launch-only values.
		type contextKey struct{}
		var payload weak.Pointer[byte]
		parent := func() context.Context {
			turn := make([]byte, 1<<20)
			payload = weak.Make(&turn[0])
			return context.WithValue(t.Context(), contextKey{}, turn)
		}()
		job, err := m.StartTask(parent, "activate", "Activate", "", func(ctx context.Context, out TaskOutput) error {
			if ctx.Value(contextKey{}) == nil {
				return errors.New("missing launch context")
			}
			_, err := io.WriteString(out, "activated")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		runtime.GC()
		if payload.Value() != nil {
			t.Error("retained job pins the turn context after completion")
		}
		page, err := m.ReadOutputPage(job.Handle, 0, 100)
		if err != nil || page.Descriptor.Status != AsyncCompleted || page.Output != "activated" {
			t.Fatalf("lost retained job: %+v %v", page, err)
		}
	})
}

func TestPromotionRespectsInFlightLaunchReservation(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	uc, err := m.StartUntracked(asyncActionCommand("large"), t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	<-uc.Done()
	handle := m.NextAutoHandle()
	// Another launch can reserve the proposed handle before promotion.
	opts := &Options{Prepare: func(string, []string, command.Shell) (func(command.Result) error, error) {
		if _, err := m.RetainSettled(uc, handle); err == nil {
			t.Error("promoted output into another launch's reserved handle")
		}
		return nil, nil
	}}
	job, err := m.Start(handle, asyncActionCommand("utf8-binary"), t.TempDir(), 0, opts)
	if err != nil {
		t.Fatal(err)
	}
	if uc.Info().Handle != "" {
		t.Fatalf("retained output points to a different process: %v vs %v", uc.Info().Ref(), job.Ref())
	}
	retained, err := m.RetainSettled(uc, m.NextAutoHandle())
	if err != nil {
		t.Fatal(err)
	}
	page, err := m.ReadOutputPage(retained.Handle, 0, 3)
	if err != nil || page.Output != "OOO" {
		t.Fatalf("retained output missing: %+v %v", page, err)
	}
}

func TestSlowCommandObserverDoesNotFanOutOrLoseSettlements(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New()
		defer m.CloseAndWait()
		const count = 40
		published := make(chan Info, count)
		release := make(chan struct{})
		m.SetSettleObserver(func(info Info) {
			published <- info
			<-release
		})
		for i := range count {
			_, err := m.StartTask(t.Context(), fmt.Sprint(i), "job", "", func(ctx context.Context, out TaskOutput) error {
				_, err := io.WriteString(out, "done")
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if m.Running() || len(published) != 1 {
			t.Errorf("blocked observer stalled settlement or invoked %d concurrent publications", len(published))
		}
		close(release)
		synctest.Wait()
		seen := map[string]bool{}
		for len(published) > 0 {
			info := <-published
			if info.SettledOutput == nil || info.SettledOutput.Output != "done" || seen[info.Handle] {
				t.Fatalf("bad publication: %+v", info)
			}
			seen[info.Handle] = true
		}
		if len(seen) != count {
			t.Fatalf("received %d of %d settlements", len(seen), count)
		}
	})
}

func TestSpillFailureReportsOnlyContiguousRetainedEvidence(t *testing.T) {
	m := New()
	m.tempDir = filepath.Join(t.TempDir(), "missing")
	settled := settleObserver(t, m)
	job, err := m.StartTask(t.Context(), "build", "build", "", func(ctx context.Context, out TaskOutput) error {
		for _, data := range []string{"before", strings.Repeat("x", MaxOutputChunkBytes), "after"} {
			if _, err := io.WriteString(out, data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	info := awaitSettled(t, settled)
	if !info.Uncertain || info.Status != AsyncFailed || info.SettledOutput == nil || info.SettledOutput.Output != "before" || info.SettledOutput.OutputDescriptor.RetentionError == "" {
		t.Fatalf("capture failure lost the prefix or claimed success: %+v", info)
	}
	page, err := m.ReadOutputPage(job.Handle, 0, 100)
	if err != nil || page.Output != "before" || page.Descriptor.RetentionError == "" {
		t.Fatalf("page %+v: %v", page, err)
	}
}

func TestSpillReuseFencesRetiredReaderAndOwnerClose(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	settled := settleObserver(t, m)
	var old captureView
	var file *os.File
	for i, value := range []byte{'a', 'b'} {
		_, err := m.StartTask(t.Context(), "build", "Build", "", func(ctx context.Context, out TaskOutput) error {
			_, err := out.Write(bytes.Repeat([]byte{value}, MaxOutputChunkBytes))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		info := awaitSettled(t, settled)
		if i == 0 {
			old = m.commands[info.Handle].captureLocked()
			file = old.spill.file
			m.Cleanup(info.Handle)
		} else {
			if _, err := old.read(0, 1); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("retired reader observed reused bytes: %v", err)
			}
			raw, _, _, _, err := m.ObserveOutput(info.Ref(), 0, 1)
			if err != nil || string(raw) != "b" || m.captures.next != captureExtent {
				t.Fatalf("reused extent %q: %v", raw, err)
			}
		}
	}
	m.CloseAndWait()
	// A read reports a closed file on every platform. Stat does not: on
	// Windows it asks the system about the handle, which is already gone.
	if _, err := file.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("capture remained open: %v", err)
	}
	if _, err := os.Stat(file.Name()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("capture left a file: %v", err)
	}
}

func TestSpillNativeSessionCursorCountsNewBytesOnly(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	st := &asyncCmdState{store: &m.captures, interactionLease: make(chan struct{}, 1)}
	for _, text := range []string{"start", strings.Repeat("界", 17000), "after", strings.Repeat("a", 33000) + "\xff" + strings.Repeat("b", 4096), "終"} {
		data := []byte(text)
		for len(data) > 0 {
			n, err := st.Write(data[:min(len(data), 1001)])
			if err != nil {
				t.Fatal(err)
			}
			data = data[n:]
		}
		result := interactiveResultSnapshot(1, st, time.Now(), 10)
		if !utf8.ValidString(text) {
			if result.OutputEncoding != "base64" || result.Output != base64.StdEncoding.EncodeToString([]byte(text)[:40]) {
				t.Fatal("binary byte inside omitted range not reported")
			}
		} else if len(text) > 40 {
			if result.OutputEncoding != "" || result.OriginalTokenCount != 4250 || result.Output != strings.Repeat("界", 6)+"\n... output truncated ...\n"+strings.Repeat("界", 7) {
				t.Fatalf("text excerpt: %+v", result)
			}
		} else if result.Output != text {
			t.Fatalf("new output %q, want %q", result.Output, text)
		}
	}
}

func FuzzCaptureText(f *testing.F) {
	f.Add([]byte("Ａ🌐a界"), uint8(2))
	f.Add([]byte("x\xf0\x81"), uint8(0))
	f.Fuzz(func(t *testing.T, data []byte, stride uint8) {
		var c captureText
		for i := 0; i < len(data); i += int(stride) + 1 {
			c.add(data[i:min(i+int(stride)+1, len(data))])
		}
		valid := !c.invalid && c.used == 0
		if valid != utf8.Valid(data) || valid && c.runes != utf8.RuneCount(data) {
			t.Fatalf("stream classification %v, runes %d; expected %v, %d", valid, c.runes, utf8.Valid(data), utf8.RuneCount(data))
		}
	})
}

func TestRetainedCapturePagesLargeJobWithoutKeepingStreamInMemory(t *testing.T) {
	m := New()
	if err := m.SetTempDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	settled := settleObserver(t, m)
	chunk := bytes.Repeat([]byte("build\xff界\n"), 4096)
	const writes = 192
	job, err := m.StartTask(t.Context(), "build", "Build", "", func(ctx context.Context, out TaskOutput) error {
		for range writes {
			if _, err := out.Write(chunk); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	info := awaitSettled(t, settled)
	total := writes * len(chunk)
	if info.OutputBytes != total || info.SettledOutput == nil || info.SettledOutput.OutputDescriptor.OmittedBytes == 0 {
		t.Fatalf("settlement did not preserve the omitted range: %+v", info)
	}
	for cursor := 0; cursor < total; {
		page, err := m.ReadOutputPage(job.Handle, cursor, 63131)
		if err != nil || page.NextByte <= cursor || page.Descriptor.TotalBytes != total {
			t.Fatalf("page %d: %+v %v", cursor, page.Descriptor, err)
		}
		got, err := base64.StdEncoding.DecodeString(page.Output)
		if err != nil || page.OutputEncoding != "base64" || len(got) != page.NextByte-cursor {
			t.Fatalf("page %d: invalid binary evidence: %v", cursor, err)
		}
		for i, b := range got {
			if b != chunk[(cursor+i)%len(chunk)] {
				t.Fatalf("wrong byte at %d", cursor+i)
			}
		}
		cursor = page.NextByte
	}
	if n := m.commands[job.Handle].output.Cap(); n > MaxOutputChunkBytes {
		t.Fatalf("retained %d bytes in memory for %d output bytes", n, total)
	}
}

func TestCloseJoinsCommandBeforePromotion(t *testing.T) {
	m := New()
	uc, err := m.StartUntracked(asyncHelperCommand(), t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { uc.Kill(); <-uc.Done() }()
	m.CloseAndWait()
	select {
	case <-uc.Done():
	default:
		t.Fatal("command still running after owner closed")
	}
}

func TestInlineCommandKeepsBoundedEvidenceAcrossClose(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	uc, err := m.StartUntracked(asyncActionCommand("large"), t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	<-uc.Done()
	m.CloseAndWait()
	result := uc.OutputResult()
	if !strings.HasPrefix(result.Output, "OOO") || !strings.Contains(result.Output, "EEE") || result.OutputDescriptor.OmittedBytes == 0 || result.OutputDescriptor.Handle != "" {
		t.Fatalf("lost bounded evidence or invented a handle: %+v", result.OutputDescriptor)
	}
}

func BenchmarkCaptureStream(b *testing.B) {
	chunk := bytes.Repeat([]byte("data"), 8192)
	b.ReportAllocs()
	b.SetBytes(256 * int64(len(chunk)))
	for b.Loop() {
		m := New()
		_, err := m.StartTask(b.Context(), "build", "Build", "", func(ctx context.Context, out TaskOutput) error {
			for range 256 {
				if _, err := out.Write(chunk); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
		<-m.commands["auto-1"].done
		if info, ok := m.Check("auto-1"); !ok || info.OutputBytes != 256*len(chunk) {
			b.Fatal(io.ErrUnexpectedEOF)
		}
		m.CloseAndWait()
	}
}
