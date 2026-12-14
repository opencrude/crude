package imagepreview

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestExtendedRasterFormats(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin)
		}
	}
	for _, ext := range []string{"ppm", "ico", "qoi", "avif", "jxl", "jp2", "exr", "dds", "hdr", "pam", "pgm", "pbm"} {
		t.Run(ext, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sample."+ext)
			if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=white:size=32x32", "-frames:v", "1", "-threads", "1", path).CombinedOutput(); err != nil {
				t.Skipf("no fixture encoder: %.200s", out)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !RasterPath(path) {
				t.Fatal("not routed to the viewer")
			}
			if err := CheckHeader(t.Context(), data); err != nil {
				t.Fatal(err)
			}
			d, err := Prepare(t.Context(), data, tea.ImageKitty)
			if err != nil {
				t.Fatal(err)
			}
			if d.Pixels.Bounds().Dx() != 32 || d.Pixels.Bounds().Dy() != 32 || !d.Resource.Supports(tea.ImageKitty) {
				t.Fatal("bad viewer resource")
			}
			f, err := Fit(t.Context(), data, FitOptions{MaxCols: 8, MaxRows: 4, Protocol: tea.ImageSixel})
			if err != nil {
				t.Fatal(err)
			}
			if c := center(f); c.A != 255 || c.R < 220 || c.G < 220 || c.B < 220 || !f.Resource.Supports(tea.ImageSixel) {
				t.Fatalf("bad inline result: %v", c)
			}
		})
	}
}
