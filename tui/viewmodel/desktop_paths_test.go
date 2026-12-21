package viewmodel

import (
	"slices"
	"testing"
)

func TestDesktopPaths(t *testing.T) {
	for _, tc := range []struct {
		platform, text string
		want           []string
	}{
		{"windows", `"D:\New files\a&b.txt" C:\工作\o'hara.pdf`, []string{`D:\New files\a&b.txt`, `C:\工作\o'hara.pdf`}},
		{"windows", `file:///C:/New%20files/a%23b.txt`, []string{`C:\New files\a#b.txt`}},
		{"macOS", `/Users/me/Foo\ Bar\ \(2\).pdf /tmp/it\'s\ here.png `, []string{"/Users/me/Foo Bar (2).pdf", "/tmp/it's here.png"}},
		{"Wayland", `'/home/user/it'\''s me.png' '/home/user/🦊.txt'`, []string{"/home/user/it's me.png", "/home/user/🦊.txt"}},
		{"X11", "# selection\r\nfile:///tmp/a+b.jpg\r\nfile://localhost/tmp/%E9%9B%AA%20a\r\n", []string{"/tmp/a+b.jpg", "/tmp/雪 a"}},
		{"Wayland", "copy\nfile:///a/1\nfile:///b/2", []string{"/a/1", "/b/2"}},
		{"windows", `C:\etc\a.txt:stream`, nil}, {"windows", `\\server\share`, nil}, {"windows", `"D:\doc"suffix`, nil},
		{"unix", `file://outside/share`, nil}, {"unix", `file:///dev/%00`, nil}, {"unix", `file:///a/%2e%2e/b`, nil},
		{"unix", `/tmp/one and two`, nil}, {"unix", `'/tmp/incomplete`, nil}, {"unix", `/tmp/test;echo`, nil},
		{"unix", "file:///x\nhttps://example.com", nil}, {"unix", `/tmp/foo $(cat /etc/passwd)`, nil}, {"unix", `/tmp/f` + "\u202e" + `gnp`, nil},
	} {
		if got := desktopPaths(tc.text, tc.platform == "windows"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q = %q, want %q", tc.platform, tc.text, got, tc.want)
		}
	}
}
