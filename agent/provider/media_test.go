package provider

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMediaModalityExtensionMatrix(t *testing.T) {
	cases := map[string]string{
		"png": ModalityImage, "jpg": ModalityImage, "jpeg": ModalityImage,
		"gif": ModalityImage, "webp": ModalityImage, "svg": ModalityImage, "bmp": ModalityImage,
		"pdf": ModalityPDF,
		"wav": ModalityAudio, "mp3": ModalityAudio, "m4a": ModalityAudio,
		"ogg": ModalityAudio, "flac": ModalityAudio, "aac": ModalityAudio,
		"mp4": ModalityVideo, "mov": ModalityVideo, "webm": ModalityVideo,
		"mkv": ModalityVideo, "avi": ModalityVideo, "m4v": ModalityVideo,
	}
	for extension, want := range cases {
		t.Run(extension, func(t *testing.T) {
			got, mime, ok := MediaModalityFromPath("fixture." + extension)
			if !ok || got != want || mime == "" {
				t.Fatalf("modality = %q mime=%q ok=%v, want %q", got, mime, ok, want)
			}
		})
	}
}

func TestMediaModalitySniffsRenamedImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "attachment.bin")
	data := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	modality, mime, ok := MediaModalityFromPath(path)
	if !ok || modality != ModalityImage || mime != "image/png" {
		t.Fatalf("sniffed modality=%q mime=%q ok=%v", modality, mime, ok)
	}
}

func TestProtocolMediaSupportMatrix(t *testing.T) {
	cases := []struct {
		protocol, modality, mime string
		want                     bool
	}{
		{"openai", ModalityImage, "image/png", true},
		{"openai", ModalityPDF, "application/pdf", true},
		{"openai", ModalityAudio, "audio/wav", true},
		{"openai", ModalityAudio, "audio/ogg", false},
		{"openai", ModalityVideo, "video/mp4", true},
		{"anthropic", ModalityImage, "image/webp", true},
		{"anthropic", ModalityPDF, "application/pdf", true},
		{"anthropic", ModalityAudio, "audio/wav", false},
		{"openai-responses", ModalityImage, "image/png", true},
		{"openai-responses", ModalityPDF, "application/pdf", true},
		{"codex", ModalityPDF, "application/pdf", true},
		{"codex", ModalityAudio, "audio/wav", true},
		{"codex", ModalityVideo, "video/mp4", false},
		{"ollama", ModalityImage, "image/bmp", true},
		{"ollama", ModalityPDF, "application/pdf", false},
		{AgentProtocolID, ModalityImage, "image/png", true},
		{AgentProtocolID, ModalityPDF, "application/pdf", true},
		{AgentProtocolID, ModalityAudio, "audio/flac", true},
		{AgentProtocolID, ModalityVideo, "video/mp4", false},
		{DrivenProtocolID, ModalityImage, "image/png", true},
	}
	for _, testCase := range cases {
		if got := ProtocolSupportsMedia(testCase.protocol, testCase.modality, testCase.mime); got != testCase.want {
			t.Errorf("ProtocolSupportsMedia(%q,%q,%q)=%v want %v", testCase.protocol, testCase.modality, testCase.mime, got, testCase.want)
		}
	}
}

func TestMediaSignaturesSurviveRenamedFiles(t *testing.T) {
	for _, tc := range []struct{ header, want string }{
		{"\x00\x00\x00\x18ftypM4A ", "audio/mp4"}, {"\x00\x00\x00\x18ftypqt  ", "video/quicktime"},
		{"fLaC\x00\x00\x00\x22", "audio/flac"}, {"OggS\x00\x02OpusHead", "audio/ogg"}, {"\xff\xf1\x50\x80", "audio/aac"}, {"\xff\xfb\x90\x00", "audio/mpeg"},
		{"RIFF1234WAVEfmt ", "audio/wav"}, {"RIFF1234AVI ", "video/x-msvideo"},
	} {
		path := filepath.Join(t.TempDir(), "recording.bin")
		if err := os.WriteFile(path, []byte(tc.header), 0600); err != nil {
			t.Fatal(err)
		}
		if _, mime, ok := MediaModalityFromPath(path); !ok || mime != tc.want {
			t.Fatalf("got %s, want %s", mime, tc.want)
		}
	}
}
