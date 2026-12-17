package typstpkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"testing"
)

func TestArchiveNameRejectsPathsAndUnversionedRequests(t *testing.T) {
	if name, ok := ArchiveName("@preview/charged-ieee:0.1.4"); !ok || name != "charged-ieee-0.1.4.tar.gz" {
		t.Fatal(name, ok)
	}
	for _, spec := range []string{"@preview/test", "@local/test:1.0.0", "@preview/a/b:1.2.3", "@preview/a:1.2.3?token", "@preview/..:0.0.0", "@preview/foo%20bar:0.1.0", "@preview/foo:0.1.0\n"} {
		if name, ok := ArchiveName(spec); ok {
			t.Errorf("unsafe package %q resolved to %q", spec, name)
		}
	}
}

func TestUnpackOnlyVirtualRegularFiles(t *testing.T) {
	for _, name := range []string{"src/lib.typ", "/abs.typ", "../other.typ", "a/../b.typ", `a\lib.typ`, "link", "typst.toml"} {
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		w := tar.NewWriter(z)
		for _, file := range []string{"typst.toml", name} {
			h := &tar.Header{Name: file, Size: 1}
			if file == "link" {
				h.Typeflag = tar.TypeSymlink
				h.Linkname = "lib.typ"
				h.Size = 0
			}
			if err := w.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if h.Size != 0 {
				if _, err := w.Write([]byte("X")); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		got, err := Unpack(t.Context(), buf.Bytes())
		if name == "src/lib.typ" {
			if err != nil || string(got.Data[name]) != "X" {
				t.Fatal(got, err)
			}
			if _, err := Unpack(t.Context(), buf.Bytes()[:buf.Len()-3]); err == nil {
				t.Fatal("truncated archive accepted")
			}
		} else if err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}
