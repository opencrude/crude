package viewmodel

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/pdfdoc"
	"crude/tui/scene3d"
)

func TestViewerFileChecksBeforeCopyAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(key, dir)
	}
	for _, kind := range []string{"scene", "cancel", "changed", "short", "ok"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			size := int64(3*coreprotocol.MaxRangeRead + 17)
			if kind == "scene" {
				size = 84 + 50*40000000
			}
			got, err := stageViewerFile(ctx, func(ctx context.Context, off, n int64, version string) ([]byte, int64, string, error) {
				calls++
				if calls > 4 {
					t.Fatal("read past the end")
				}
				b := make([]byte, n)
				if off == 0 {
					if kind == "scene" {
						binary.LittleEndian.PutUint32(b[80:], 40000000)
					}
				} else if version != "v" {
					t.Fatal("lost version pin")
				} else {
					switch kind {
					case "cancel":
						cancel()
					case "changed":
						return b, size, "new", nil
					case "short":
						b = b[:n-1]
					}
				}
				return b, size, "v", nil
			}, viewerInput{mapAll: true, check: scene3d.CheckSTLHeader})
			switch kind {
			case "scene":
				if calls != 1 || !errors.Is(err, scene3d.ErrTooLarge) {
					t.Fatalf("transferred impossible mesh %d %v", calls, err)
				}
			case "ok":
				if err != nil || int64(len(got.data)) != size {
					t.Fatal(err)
				}
				got.close()
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, pdfdoc.ErrChanged) {
					t.Fatal(err)
				}
			}
			if paths, _ := filepath.Glob(filepath.Join(dir, "crude-pane-view-*")); len(paths) > 0 {
				t.Fatalf("leaked snapshot: %v", paths)
			}
		})
	}
}

func TestGLTFMappedBufferKeepsGeometryAfterRelease(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "square.gltf")
	writeModelBytes(t, path, []byte(squareGLTFText("points.bin", false)))
	buffer := filepath.Join(dir, "points.bin")
	writeModelBytes(t, buffer, squareBin(2))
	if err := os.Truncate(buffer, 80<<20); err != nil {
		t.Fatal(err)
	}
	scene, resources, err := preparePaneModel(t.Context(), nil, path, false, make(chan struct{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 || resources[0] != buffer || scene.TriangleCount() != 2 || scene.Bounds().Size().X != 2 {
		t.Fatalf("wrong buffer: %v %+v", resources, scene.Bounds())
	}
}

// A real binary STL grid, rather than a small model with padding. The motion
// frame must draw through the same viewer and leave the full scene intact.
func TestDenseSTLFileJourney(t *testing.T) {
	if os.Getenv("CRUDE_LARGE_GIB") != "1" {
		t.Skip("set CRUDE_LARGE_GIB=1 for the dense STL workload")
	}
	root := t.TempDir()
	path := filepath.Join(root, "terrain.stl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const side = 840
	const count = 2 * side * side
	var header [84]byte
	binary.LittleEndian.PutUint32(header[80:], count)
	if _, err = f.Write(header[:]); err != nil {
		t.Fatal(err)
	}
	row := make([]byte, side*100)
	for y := range side {
		for x := range side {
			for i, xy := range [6][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 0}, {1, 1}, {0, 1}} {
				at := x*100 + (i/3)*50 + 12 + (i%3)*12
				px, py := x+xy[0], y+xy[1]
				for j, c := range []float32{float32(px), float32(py), float32((px + py) % 40)} {
					binary.LittleEndian.PutUint32(row[at+4*j:], math.Float32bits(c))
				}
			}
		}
		if _, err = f.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	owner := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
	m := owner.app
	start := time.Now()
	sink := openModelFromTree(t, m, path)
	view := m.activeSceneView()
	if view == nil || view.Scene().TriangleCount() != count {
		t.Fatal("wrong mesh", notificationSummaries(m))
	}
	pumpScene(t, m, sink, func() bool { return !strings.Contains(m.View().RenderContent(), "Drawing the scene") })
	first := time.Since(start)
	before := view.Camera()
	r, ok := m.screenRectOf(view.ID())
	if !ok {
		t.Fatal("unmounted viewer")
	}
	largeKey(t, m, tea.MouseWheelMsg{X: r.X + r.W/2, Y: r.Y + r.H/2, Button: tea.MouseWheelUp})
	if before == view.Camera() || view.Scene().TriangleCount() != count {
		t.Fatal("zoom failed")
	}
	t.Logf("%d triangles loaded and drawn in %v", count, first)
}
