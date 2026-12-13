package coreclient

import "testing"

func TestLinkSocketURL(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"https://laptop.example.ts.net", "wss://laptop.example.ts.net/link"},
		{"https://laptop.example.ts.net/crude/", "wss://laptop.example.ts.net/crude/link"},
		{" https://host:8443/?x=1#pair=abc ", "wss://host:8443/link"},
		{"http://127.0.0.1:7340/", "ws://127.0.0.1:7340/link"},
		{"http://localhost:7340", "ws://localhost:7340/link"},
		{"http://[::1]:7340", "ws://[::1]:7340/link"},
	} {
		if got, err := LinkSocketURL(c.in); err != nil || got != c.want {
			t.Errorf("LinkSocketURL(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	// Plain http leaves this computer only through a TLS proxy.
	for _, bad := range []string{"http://laptop.example.ts.net", "ftp://host", "https://user@host", "host:7340", ""} {
		if got, err := LinkSocketURL(bad); err == nil {
			t.Errorf("LinkSocketURL(%q) = %q, want an error", bad, got)
		}
	}
}
