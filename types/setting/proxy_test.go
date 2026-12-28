package setting

import (
	"testing"

	"crude/internal/network"
)

func TestStoredProxyPasswordStaysWithItsServer(t *testing.T) {
	const entered = "https://name:secret@proxy.example:8443"
	for _, test := range []struct{ scheme, host, user, password, want string }{
		{"https", "proxy.example:8443", "name", StoredSecret, entered},
		{"https", "proxy.example:8443", "other", StoredSecret, "https://other:secret@proxy.example:8443"},
		{"https", "elsewhere.example:1", "name", "new", "https://name:new@elsewhere.example:1"},
		{"https", "elsewhere.example:8443", "name", StoredSecret, ""},
		{"https", "proxy.example:9", "name", StoredSecret, ""},
		{"http", "proxy.example:8443", "name", StoredSecret, ""}, // not encrypted
	} {
		next := network.ProxyAddress{Scheme: test.scheme, Host: test.host, User: test.user, Password: test.password}
		got, err := RestoreProxyPassword(next.String(), entered)
		if got != test.want || (err == nil) != (test.want != "") {
			t.Errorf("%+v = %q, %v; want %q", next, got, err, test.want)
		}
	}
}
