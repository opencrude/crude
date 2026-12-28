package network

import "net/url"

// ProxyAddress is a proxy URL in the parts that people enter.
type ProxyAddress struct {
	// Scheme is http, https, socks4, socks4a, socks5 or socks5h.
	Scheme string
	// Host is the server and its port.
	Host     string
	User     string
	Password string
}

// ParseProxyAddress reads a proxy URL. An address without a scheme is an HTTP
// proxy, and one without a port gets the usual port of its scheme.
func ParseProxyAddress(raw string) (ProxyAddress, error) {
	parsed, err := parseProxyURL(raw, true)
	if err != nil {
		return ProxyAddress{}, err
	}
	password, _ := parsed.User.Password()
	return ProxyAddress{Scheme: parsed.Scheme, Host: parsed.Host, User: parsed.User.Username(), Password: password}, nil
}

// String returns the URL. It includes the password.
func (a ProxyAddress) String() string {
	address := url.URL{Scheme: a.Scheme, Host: a.Host}
	switch {
	case a.Password != "":
		address.User = url.UserPassword(a.User, a.Password)
	case a.User != "":
		address.User = url.User(a.User)
	}
	return address.String()
}
