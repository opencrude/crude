// Package mediapipe runs a bounded, pipe-only FFmpeg decoder on immutable bytes.
package mediapipe

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Run forces the caller's known demuxer. Arguments must be generated locally,
// never supplied by a model or a file. No filenames or network protocols.
func Run(ctx context.Context, probe bool, format string, data []byte, limit int, options ...string) ([]byte, error) {
	return run(ctx, probe, clipMemory, clipPixels, format, data, limit, options...)
}

// One allocation holds a whole decoded frame. A phone photo has up to 50
// megapixels, far more than a video frame.
const (
	clipMemory, clipPixels       = 64 << 20, 32 << 20
	pictureMemory, picturePixels = 512 << 20, 100_000_000
)

// PNG converts the first picture in data to PNG.
func PNG(ctx context.Context, format string, data []byte, limit int) ([]byte, error) {
	return run(ctx, false, pictureMemory, picturePixels, format, data, limit,
		"-map", "0:v:0", "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1")
}

func run(ctx context.Context, probe bool, memory, pixels int, format string, data []byte, limit int, options ...string) ([]byte, error) {
	name := "ffmpeg"
	if probe {
		name = "ffprobe"
	}
	bin, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(bin) {
		return nil, errors.New("install FFmpeg and ffprobe on the core host")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	args := []string{"-hide_banner", "-loglevel", "error", "-max_alloc", strconv.Itoa(memory), "-max_pixels", strconv.Itoa(pixels), "-threads", "1", "-protocol_whitelist", "cache,pipe", "-read_ahead_limit", "67108864", "-f", format}
	// Image pipes such as EXR cannot discover EOF by seeking on stdin.
	if strings.HasSuffix(format, "_pipe") {
		args = append(args, "-frame_size", strconv.Itoa(len(data)))
	}
	args = append(args, "-i", "cache:pipe:0")
	if !probe {
		args = append([]string{"-nostdin", "-filter_threads", "1"}, args...)
	}
	cmd := exec.CommandContext(ctx, bin, append(args, options...)...)
	cmd.Dir = os.TempDir()
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TMP=" + cmd.Dir, "TEMP=" + cmd.Dir, "TMPDIR=" + cmd.Dir}
	// An optional FFmpeg installation may ship its own shared libraries.
	// Keep only absolute search directories: an empty or relative element
	// would let files in the temporary directory affect the decoder.
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("LD_LIBRARY_PATH")) {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) != 0 {
		cmd.Env = append(cmd.Env, "LD_LIBRARY_PATH="+strings.Join(dirs, string(os.PathListSeparator)))
	}
	cmd.Stdin = bytes.NewReader(data)
	out := boundedOutput{remaining: limit}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.buf.Len() == 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot decode this sample with FFmpeg; check the file and start time")
	}
	return out.buf.Bytes(), nil
}

type boundedOutput struct {
	buf       bytes.Buffer
	remaining int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > b.remaining {
		return 0, errors.New("decoder output limit exceeded")
	}
	b.remaining -= len(p)
	return b.buf.Write(p)
}
