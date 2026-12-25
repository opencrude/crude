package imagepreview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/internal/buildinfo"
)

// SetRenderCacheDir sets the owner-checked, private directory for finished
// document pictures. An empty directory disables disk reuse. Workers alone
// read and write pictures; cache failure never prevents rendering.
func SetRenderCacheDir(privateDir string) { renderDir.Store(&privateDir) }

var renderDir atomic.Pointer[string]

type rasterSlot struct {
	dir    string
	key    [32]byte
	writes *renderWriter
}

// RenderWriter returns the workspace's cache task, or nil without disk
// caching. Call once before sharing Sources. The shell runs and joins the
// task; Close cancels it. Only immutable, portable results are queued.
func (s *Sources) RenderWriter() func() {
	if s.dir == "" {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &renderWriter{ctx: ctx, cancel: cancel, jobs: make(chan renderWrite, 64)}
	s.writes = w
	return func() {
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-w.jobs:
				job.slot.write(ctx, job.picture, job.date)
			}
		}
	}
}

type renderWriter struct {
	ctx    context.Context
	cancel context.CancelFunc
	jobs   chan renderWrite
}

type renderWrite struct {
	slot    rasterSlot
	picture FittedMath
	date    *dateWindow
}

// Fixed-size slot sets bound both disk use and lookup work across processes.
// A collision is a miss, never another document's picture. Atomic replacement
// needs no directory walk or shared index at startup or while scrolling.
var slotSets = [...]struct{ count, limit int }{{1024, 256 << 10}, {32, 4 << 20}}

func (s rasterSlot) path(set int) string {
	return filepath.Join(s.dir, fmt.Sprintf("%d-%04x", set, int(binary.BigEndian.Uint16(s.key[:2]))%slotSets[set].count))
}

func (o FitOptions) slot(kind string, data []byte, extra string) rasterSlot {
	if o.Sources == nil || o.Sources.dir == "" {
		return rasterSlot{}
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s/%s/%s/%d:", buildinfo.ProtocolBuild, kind, o.Key(), len(extra))
	_, _ = io.WriteString(h, extra)
	_, _ = h.Write(data)
	s := rasterSlot{dir: o.Sources.dir, writes: o.Sources.writes}
	h.Sum(s.key[:0])
	return s
}

// dateWindow is the intersection of the UTC days observed by Typst's
// today(offset:) calls, shifted back by each requested offset. The local
// zone offset must also match for today() without an explicit offset.
type dateWindow struct {
	From, Until int64
	Offset      int
}

func (d *dateWindow) valid(asOf time.Time) bool {
	_, zone := asOf.Zone()
	t := asOf.Unix()
	return zone == d.Offset && d.From <= t && t < d.Until
}

func (d *dateWindow) intersect(other *dateWindow) *dateWindow {
	if d == nil {
		return other
	}
	if other == nil {
		return d
	}
	return &dateWindow{max(d.From, other.From), min(d.Until, other.Until), d.Offset}
}

type rasterHeader struct {
	Date                                *dateWindow `json:",omitempty"`
	Empty                               bool        `json:",omitempty"`
	Cols, Rows, Width, Height, Baseline int
	Missing                             []string
}

func (s rasterSlot) read(o FitOptions) (FittedMath, bool) {
	if s.dir == "" {
		return FittedMath{}, false
	}
	for set, tier := range slotSets {
		path := s.path(set)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() < 65 || info.Size() > int64(tier.limit) {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		var header [64]byte
		_, err = io.ReadFull(f, header[:])
		if err != nil || !bytes.Equal(header[:32], s.key[:]) {
			f.Close()
			continue
		}
		body, err := io.ReadAll(io.LimitReader(f, int64(tier.limit)))
		f.Close()
		sum := sha256.Sum256(body)
		if err != nil || !bytes.Equal(sum[:], header[32:]) {
			continue
		}
		meta, data, ok := bytes.Cut(body, []byte{'\n'})
		var m rasterHeader
		if !ok || len(meta) > 8192 || json.Unmarshal(meta, &m) != nil {
			continue
		}
		if m.Date != nil && (o.Sources == nil || !m.Date.valid(o.Sources.asOf)) {
			continue
		}
		if m.Empty && len(data) == 0 && m.Cols == 0 && m.Rows == 0 {
			return FittedMath{}, true
		}
		cw, ch, cols, rows, err := fitRoom(o)
		if err != nil || m.Cols < 1 || m.Rows < 1 || m.Cols > cols || m.Rows > rows || m.Baseline < 0 || m.Baseline >= m.Rows {
			continue
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != cw*m.Cols || cfg.Height != ch*m.Rows {
			continue
		}
		im, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			continue
		}
		pixels, ok := im.(*image.NRGBA)
		if p, few := im.(*image.Paletted); few {
			pixels = unpaletted(p)
		} else if !ok {
			pixels = image.NewNRGBA(im.Bounds())
			draw.Draw(pixels, pixels.Rect, im, im.Bounds().Min, draw.Src)
		}
		out := Fitted{Cols: m.Cols, Rows: m.Rows, Width: m.Width, Height: m.Height, Missing: m.Missing, Pixels: pixels}
		switch o.Protocol {
		case tea.ImageKitty:
			out.Resource = tea.NewTerminalImage(data, pixels)
			out.encoded = len(data)
		case tea.ImageSixel:
			out.Resource = tea.NewTerminalImage(nil, pixels)
		}
		return FittedMath{Fitted: out, Baseline: m.Baseline}, true
	}
	return FittedMath{}, false
}

func (s rasterSlot) save(ctx context.Context, p FittedMath) { s.saveDuring(ctx, p, nil) }

func (s rasterSlot) saveDuring(ctx context.Context, p FittedMath, date *dateWindow) {
	if s.dir == "" || ctx.Err() != nil {
		return
	}
	// A page of formulas must not serialize behind PNG encoding and
	// dozens of file renames. Bound queued pixels and PNGs to 4 MiB.
	// Larger pictures and overflow stay on the original drawing worker.
	if w := s.writes; w != nil && p.Bytes() <= 64<<10 && len(p.Missing) == 0 {
		if w.ctx.Err() != nil {
			return
		}
		select {
		case w.jobs <- renderWrite{s, p, date}:
			return
		default:
		}
	}
	s.write(ctx, p, date)
}

func (s rasterSlot) write(ctx context.Context, p FittedMath, date *dateWindow) {
	if ctx.Err() != nil {
		return
	}
	meta, err := json.Marshal(rasterHeader{Date: date, Empty: p.Pixels == nil, Cols: p.Cols, Rows: p.Rows, Width: p.Width, Height: p.Height, Baseline: p.Baseline, Missing: p.Missing})
	if err != nil || len(meta) > 8192 {
		return
	}
	var body bytes.Buffer
	body.Write(meta)
	body.WriteByte('\n')
	if p.Pixels != nil && (p.Resource == nil || !p.Resource.WritePNG(&body)) {
		if encodePicture(&body, p.Pixels) != nil {
			return
		}
	}
	for set, tier := range slotSets {
		if 64+body.Len() > tier.limit {
			continue
		}
		f, err := os.CreateTemp(s.dir, ".picture-*")
		if err != nil {
			return
		}
		defer os.Remove(f.Name())
		sum := sha256.Sum256(body.Bytes())
		_, a := f.Write(s.key[:])
		_, b := f.Write(sum[:])
		_, c := body.WriteTo(f)
		d := f.Close()
		if a == nil && b == nil && c == nil && d == nil && ctx.Err() == nil {
			_ = os.Rename(f.Name(), s.path(set))
		}
		return
	}
}
