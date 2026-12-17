// Package typstpkg validates the versioned Typst Universe archive format.
// It handles data only. No package is extracted to the host filesystem.
package typstpkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxArchive bounds the compressed download or embedded archive.
	MaxArchive = 8 << 20
	// MaxBytes bounds expanded data, including tar headers and padding.
	MaxBytes = 24 << 20
	// MaxFiles bounds the number of entries in one archive.
	MaxFiles = 1024
)

var specPattern = regexp.MustCompile(`^@preview/([a-zA-Z0-9][a-zA-Z0-9_-]{0,127}):([0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9})$`)

// ArchiveName returns a filename, never a URL, query or path from a document.
func ArchiveName(spec string) (string, bool) {
	m := specPattern.FindStringSubmatch(spec)
	if m == nil {
		return "", false
	}
	return m[1] + "-" + m[2] + ".tar.gz", true
}

// Files holds immutable package-relative data for a single compiler import.
type Files struct {
	Data map[string][]byte
	Size int64
}

var errInvalid = errors.New("invalid or oversized Typst package")

// Unpack rejects links, ambiguous paths, duplicate names and excessive data.
// Typst itself checks typst.toml, package identity and compiler compatibility.
func Unpack(ctx context.Context, data []byte) (Files, error) {
	if len(data) > MaxArchive {
		return Files{}, errInvalid
	}
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return Files{}, errInvalid
	}
	defer r.Close()
	limited := &io.LimitedReader{R: r, N: MaxBytes + 1}
	tr := tar.NewReader(limited)
	out := Files{Data: make(map[string][]byte)}
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return Files{}, err
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || i >= MaxFiles {
			return Files{}, errInvalid
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
			if name == "" && h.Name == "./" {
				continue
			}
		}
		if len(name) > 1024 || !utf8.ValidString(name) || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || h.Linkname != "" {
			return Files{}, errInvalid
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if h.Typeflag != tar.TypeReg || name == "." || h.Size < 0 || h.Size > limited.N {
			return Files{}, errInvalid
		}
		if _, ok := out.Data[name]; ok {
			return Files{}, errInvalid
		}
		body := make([]byte, h.Size)
		if _, err := io.ReadFull(tr, body); err != nil {
			return Files{}, errInvalid
		}
		out.Data[name] = body
		out.Size += int64(len(name)+128) + h.Size
	}
	if _, err := io.Copy(io.Discard, limited); err != nil || limited.N == 0 || len(out.Data["typst.toml"]) == 0 {
		return Files{}, errInvalid
	}
	return out, nil
}
