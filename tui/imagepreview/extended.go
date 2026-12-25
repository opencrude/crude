package imagepreview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"

	"crude/internal/mediapipe"
)

// Only signatures for still-image demuxers are eligible. Do not let FFmpeg
// guess at playlists, text files, arbitrary containers or remote resources.
func extraFormat(data []byte) string {
	if len(data) < 12 {
		return ""
	}
	if string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "avif", "avis", "heic", "heix", "hevc", "hevx", "mif1", "msf1":
			return "mov"
		}
	}
	switch string(data[:4]) {
	case "\x00\x00\x01\x00":
		return "ico"
	case "qoif":
		return "qoi_pipe"
	case "8BPS":
		return "psd_pipe"
	case "DDS ":
		return "dds_pipe"
	case "\x76\x2f\x31\x01":
		return "exr_pipe"
	}
	switch {
	case bytes.HasPrefix(data, []byte("\xff\x0a")), string(data[4:12]) == "JXL \r\n\x87\n":
		return "jpegxl_pipe"
	case bytes.HasPrefix(data, []byte("\xff\x4f\xff\x51")), string(data[4:12]) == "jP  \r\n\x87\n":
		return "j2k_pipe"
	case bytes.HasPrefix(data, []byte("#?RADIANCE")), bytes.HasPrefix(data, []byte("#?RGBE")):
		return "hdr_pipe"
	case data[0] == 'P' && bytes.IndexByte([]byte(" \t\r\n"), data[2]) >= 0:
		switch data[1] {
		case '1', '4':
			return "pbm_pipe"
		case '2', '5':
			return "pgm_pipe"
		case '3', '6':
			return "ppm_pipe"
		case '7':
			return "pam_pipe"
		case 'F', 'f':
			return "pfm_pipe"
		}
	}
	return ""
}

func extraHeader(ctx context.Context, data []byte, format string) (image.Config, error) {
	raw, err := mediapipe.Run(ctx, true, format, data, 32768, "-select_streams", "v", "-show_entries", "stream=width,height", "-of", "json")
	if err != nil {
		return image.Config{}, err
	}
	var info struct{ Streams []struct{ Width, Height int } }
	if json.Unmarshal(raw, &info) != nil || len(info.Streams) == 0 {
		return image.Config{}, errors.New("cannot read image dimensions")
	}
	stream := info.Streams[0]
	return image.Config{Width: stream.Width, Height: stream.Height}, nil
}

// decodeRaster is shared by the reader and zoomable viewer. Limit the source
// area before allocating pixels, and require exactly one complete frame.
func decodeRaster(ctx context.Context, data []byte, limit int) (image.Image, string, error) {
	config, format, err := imageFormat(ctx, data)
	if err != nil {
		return nil, "", err
	}
	if config.Width > limit/config.Height {
		return nil, "", errors.New("the image has too many pixels to show here; open it on its own")
	}
	if extraFormat(data) != "" {
		n := 4 * config.Width * config.Height
		raw, err := mediapipe.Run(ctx, false, format, data, n, "-map", "0:v:0", "-frames:v", "1", "-threads", "1", "-pix_fmt", "rgba", "-f", "rawvideo", "pipe:1")
		if err != nil {
			return nil, "", err
		}
		if len(raw) != n {
			return nil, "", errors.New("incomplete image frame")
		}
		return &image.NRGBA{Pix: raw, Stride: 4 * config.Width, Rect: image.Rect(0, 0, config.Width, config.Height)}, format, nil
	}
	if img := browserDecode(ctx, data, format, config); img != nil {
		return img, format, ctx.Err()
	}
	img, _, err := image.Decode(contextReader{ctx, bytes.NewReader(data)})
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if err != nil {
		return nil, "", fmt.Errorf("cannot decode the %s image: %w", format, err)
	}
	return img, format, nil
}
