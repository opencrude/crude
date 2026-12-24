package settingspages

import (
	"strconv"
	"strings"

	"crude/internal/network"
	"crude/tui/ui"
	"crude/types/setting"
)

const (
	fieldNetworkConnectTimeout         = "network-connect-timeout"
	fieldNetworkTLSHandshakeTimeout    = "network-tls-handshake-timeout"
	fieldNetworkKeepAlive              = "network-keep-alive"
	fieldNetworkKeepAliveInterval      = "network-keep-alive-interval"
	fieldNetworkKeepAliveCount         = "network-keep-alive-count"
	fieldNetworkIdleConnTimeout        = "network-idle-connection-timeout"
	fieldNetworkMaxIdleConnsPerHost    = "network-max-idle-connections-per-host"
	fieldNetworkDisableHTTP2           = "network-disable-http2"
	fieldNetworkHTTP2PingInterval      = "network-http2-ping-interval"
	fieldNetworkHTTP2PingTimeout       = "network-http2-ping-timeout"
	fieldNetworkProxyMode              = "network-proxy-mode"
	fieldNetworkProxyURL               = "network-proxy-url"
	fieldNetworkNoProxy                = "network-no-proxy"
	fieldNetworkTLSMinimumVersion      = "network-tls-minimum-version"
	fieldNetworkCAFile                 = "network-ca-file"
	fieldNetworkClientCertificateFile  = "network-client-certificate-file"
	fieldNetworkClientKeyFile          = "network-client-key-file"
	fieldNetworkClientCertificateHost  = "network-client-certificate-host"
	fieldNetworkTrustedCertificateHost = "network-trusted-certificate-host"
	fieldNetworkTrustedCertificatePin  = "network-trusted-certificate-sha256"
)

func (m *Model) buildNetworkConnectionForm(settings network.Settings) *ui.FormModel {
	settings = m.networkDisplaySettings(settings)
	fields := []*ui.FieldState{
		ui.SeparatorFieldState("network-connect", "New connections"),
		networkPositiveIntField(fieldNetworkConnectTimeout, "Stop connecting after", "seconds", settings.ConnectTimeoutSeconds,
			"How long a server can take to accept a connection. Waiting for an answer is a setting of each account."),
		networkPositiveIntField(fieldNetworkTLSHandshakeTimeout, "Secure setup within", "seconds", settings.TLSHandshakeTimeoutSeconds,
			"How long the encryption can take to start."),
		ui.SeparatorFieldState("network-reuse", "Open connections"),
		networkPositiveIntField(fieldNetworkKeepAlive, "First check after", "seconds", settings.KeepAliveSeconds,
			"Crude checks an open connection that is quiet for this time."),
		networkPositiveIntField(fieldNetworkKeepAliveInterval, "Then check every", "seconds", settings.KeepAliveIntervalSeconds,
			"The time between two checks without a reply."),
		networkPositiveIntField(fieldNetworkKeepAliveCount, "Close after", "checks", settings.KeepAliveCount,
			"The number of checks without a reply before Crude connects again."),
		networkPositiveIntField(fieldNetworkIdleConnTimeout, "Close unused after", "seconds", settings.IdleConnTimeoutSeconds,
			"How long a connection stays open for the next request."),
		networkPositiveIntField(fieldNetworkMaxIdleConnsPerHost, "Kept per server", "connections", settings.MaxIdleConnsPerHost,
			"How many unused connections stay open for each server."),
		ui.SeparatorFieldState("network-http", "HTTP protocol"),
		ui.BoolFieldState(fieldNetworkDisableHTTP2, "Use only HTTP/1.1", settings.DisableHTTP2,
			"Turn on if HTTP/2 fails in your network."),
		networkPositiveIntField(fieldNetworkHTTP2PingInterval, "HTTP/2 check after", "seconds", settings.HTTP2PingIntervalSeconds,
			"Crude checks an HTTP/2 connection that is quiet for this time."),
		networkPositiveIntField(fieldNetworkHTTP2PingTimeout, "HTTP/2 reply within", "seconds", settings.HTTP2PingTimeoutSeconds,
			"If the check has no reply in this time, Crude closes the connection."),
	}
	return m.networkForm("connection", fields...)
}

func (m *Model) buildNetworkProxyForm(settings network.Settings) *ui.FormModel {
	settings = m.networkDisplaySettings(settings)
	mode := ui.SegmentedFieldState(fieldNetworkProxyMode, "Proxy", []ui.FormOption{
		{ID: network.ProxyModeEnvironment, Label: "From environment"},
		{ID: network.ProxyModeDirect, Label: "None"},
		{ID: network.ProxyModeCustom, Label: "Custom URL"},
	}, settings.ProxyMode, "From environment uses HTTP_PROXY, HTTPS_PROXY and NO_PROXY. None connects directly. Custom URL uses the proxy below.")
	proxyURL := ui.PasswordFieldState(fieldNetworkProxyURL, "Proxy URL", settings.ProxyURL,
		"For Custom URL: http, https, socks4 or socks5. socks4a and socks5h use remote DNS. Crude hides the password.")
	proxyURL.Placeholder = "http://proxy.example:8080 or socks5h://host:1080"
	proxyURL.Validator = func(value ui.FieldValue) []string {
		if proxyURL.ReadOnly {
			return nil
		}
		raw := strings.TrimSpace(value.String())
		if m.value(catNetworkProxy, fieldNetworkProxyMode) == network.ProxyModeCustom && raw == "" {
			return []string{"Enter a proxy URL for Custom mode."}
		}
		return nil
	}
	noProxy := ui.TextAreaFieldState(fieldNetworkNoProxy, "Connect directly to", settings.NoProxy,
		"Hosts, domains and IP addresses that do not use the proxy, with commas between them.")
	noProxy.Rows = 3
	return m.networkForm("proxy",
		ui.SeparatorFieldState("network-proxy-routing", "Routing"),
		mode,
		proxyURL,
		noProxy,
	)
}

func (m *Model) buildNetworkCertificatesForm(settings network.Settings) *ui.FormModel {
	settings = m.networkDisplaySettings(settings)
	systemTrust := ui.TextFieldState("network-system-trust", "System certificates", "Always used",
		"Crude always checks the certificate and the name of a server.")
	systemTrust.ReadOnly = true
	caFile := certificateFileField(fieldNetworkCAFile, "Extra CA file", settings.CAFile)
	trustedHost := ui.TextFieldState(fieldNetworkTrustedCertificateHost, "Only for host", settings.TrustedCertificateHost,
		"The exception covers this host and no other.")
	trustedPin := ui.TextFieldState(fieldNetworkTrustedCertificatePin, "Its SHA-256", settings.TrustedCertificateSHA256,
		"Crude accepts this one certificate for this host, also a self-signed one.")
	trustedPin.Validator = optionalSHA256Validator
	clientHost := ui.TextFieldState(fieldNetworkClientCertificateHost, "Send only to host", settings.ClientCertificateHost,
		"Crude shows your certificate to this host and no other.")
	form := m.networkForm("certificates",
		ui.SeparatorFieldState("network-server-trust", "Servers you trust"),
		systemTrust,
		networkTLSMinimumField(settings.TLSMinimumVersion),
		caFile,
		ui.SeparatorFieldState("network-certificate-exception", "Trust one certificate"),
		trustedHost,
		trustedPin,
		ui.SeparatorFieldState("network-client-identity", "Your certificate"),
		certificateFileField(fieldNetworkClientCertificateFile, "Certificate", settings.ClientCertificateFile),
		certificateFileField(fieldNetworkClientKeyFile, "Private key", settings.ClientKeyFile),
		clientHost,
	)
	return form
}

func networkTLSMinimumField(current string) *ui.FieldState {
	return ui.SegmentedFieldState(fieldNetworkTLSMinimumVersion, "Oldest TLS allowed", []ui.FormOption{
		{ID: network.TLSMinimumVersion12, Label: "TLS 1.2"},
		{ID: network.TLSMinimumVersion13, Label: "TLS 1.3"},
	}, current, "TLS 1.3 is stricter. Some old servers need TLS 1.2.")
}

func networkPositiveIntField(id, label, unit string, value int, description string) *ui.FieldState {
	field := ui.NumberFieldState(id, label, value, unit, description)
	field.Validator = func(value ui.FieldValue) []string {
		parsed, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err != nil || parsed < 1 {
			return []string{"Enter a positive whole number."}
		}
		return nil
	}
	return field
}

func optionalSHA256Validator(value ui.FieldValue) []string {
	fingerprint := canonicalSHA256(value.String())
	if fingerprint == "" {
		return nil
	}
	if len(fingerprint) != 64 {
		return []string{"Enter the 64 hexadecimal digits of the leaf DER SHA-256."}
	}
	for _, r := range fingerprint {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return []string{"Enter the 64 hexadecimal digits of the leaf DER SHA-256."}
		}
	}
	return nil
}

func canonicalSHA256(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimPrefix(value, "sha256:")
	value = strings.ReplaceAll(value, ":", "")
	value = strings.ReplaceAll(value, " ", "")
	return value
}

func (m *Model) networkDisplaySettings(settings network.Settings) network.Settings {
	if m != nil && m.Scope() == setting.ScopeWorkspace {
		settings = m.appDefaults.Network
	}
	return network.Normalize(settings)
}

func (m *Model) networkForm(page string, fields ...*ui.FieldState) *ui.FormModel {
	if m == nil || m.Scope() != setting.ScopeWorkspace {
		return formModel(fields...)
	}
	for _, field := range fields {
		if field == nil || field.Type == ui.FieldSeparator || field.Type == ui.FieldSpacer || field.IsSection() {
			continue
		}
		field.ReadOnly = true
		field.Inherited = true
		field.InheritedFrom = "Application"
	}
	scope := ui.TextFieldState("network-"+page+"-scope", "Workspace policy", "Inherited from Application Settings",
		"Network routing, trust, and credential paths are application-owned. This workspace cannot edit or override them.")
	scope.ReadOnly = true
	return formModel(append([]*ui.FieldState{
		ui.SeparatorFieldState("network-"+page+"-inheritance", "Application-owned network policy"),
		scope,
	}, fields...)...)
}

func (m *Model) networkSettingsFromForms() network.Settings {
	defaults := network.DefaultSettings()
	return network.Settings{
		RemoteAccessEnabled:        m.value(catNetworkRemoteAccess, fieldRemoteEnabled) == "on",
		RemoteListenAddress:        strings.TrimSpace(m.value(catNetworkRemoteAccess, fieldRemoteListen)),
		RemotePublicURL:            strings.TrimSpace(m.value(catNetworkRemoteAccess, fieldRemotePublicURL)),
		RemoteCertificateID:        m.value(catNetworkRemoteAccess, fieldRemoteCertificateID),
		RemoteCertificateFile:      strings.TrimSpace(m.value(catNetworkRemoteAccess, fieldRemoteCertificate)),
		RemoteKeyFile:              strings.TrimSpace(m.value(catNetworkRemoteAccess, fieldRemoteKey)),
		SessionGraceSeconds:        networkIntValue(m.value(catNetworkRemoteAccess, fieldRemoteGrace), defaults.SessionGraceSeconds),
		ProxyMode:                  defaultString(strings.TrimSpace(m.value(catNetworkProxy, fieldNetworkProxyMode)), defaults.ProxyMode),
		ProxyURL:                   strings.TrimSpace(m.value(catNetworkProxy, fieldNetworkProxyURL)),
		NoProxy:                    strings.TrimSpace(m.value(catNetworkProxy, fieldNetworkNoProxy)),
		ConnectTimeoutSeconds:      networkIntValue(m.value(catNetworkConnection, fieldNetworkConnectTimeout), defaults.ConnectTimeoutSeconds),
		TLSHandshakeTimeoutSeconds: networkIntValue(m.value(catNetworkConnection, fieldNetworkTLSHandshakeTimeout), defaults.TLSHandshakeTimeoutSeconds),
		KeepAliveSeconds:           networkIntValue(m.value(catNetworkConnection, fieldNetworkKeepAlive), defaults.KeepAliveSeconds),
		KeepAliveIntervalSeconds:   networkIntValue(m.value(catNetworkConnection, fieldNetworkKeepAliveInterval), defaults.KeepAliveIntervalSeconds),
		KeepAliveCount:             networkIntValue(m.value(catNetworkConnection, fieldNetworkKeepAliveCount), defaults.KeepAliveCount),
		IdleConnTimeoutSeconds:     networkIntValue(m.value(catNetworkConnection, fieldNetworkIdleConnTimeout), defaults.IdleConnTimeoutSeconds),
		MaxIdleConnsPerHost:        networkIntValue(m.value(catNetworkConnection, fieldNetworkMaxIdleConnsPerHost), defaults.MaxIdleConnsPerHost),
		DisableHTTP2:               m.value(catNetworkConnection, fieldNetworkDisableHTTP2) == "on",
		HTTP2PingIntervalSeconds:   networkIntValue(m.value(catNetworkConnection, fieldNetworkHTTP2PingInterval), defaults.HTTP2PingIntervalSeconds),
		HTTP2PingTimeoutSeconds:    networkIntValue(m.value(catNetworkConnection, fieldNetworkHTTP2PingTimeout), defaults.HTTP2PingTimeoutSeconds),
		TLSMinimumVersion:          defaultString(strings.TrimSpace(m.value(catNetworkCertificates, fieldNetworkTLSMinimumVersion)), defaults.TLSMinimumVersion),
		CAFile:                     strings.TrimSpace(m.value(catNetworkCertificates, fieldNetworkCAFile)),
		ClientCertificateFile:      strings.TrimSpace(m.value(catNetworkCertificates, fieldNetworkClientCertificateFile)),
		ClientKeyFile:              strings.TrimSpace(m.value(catNetworkCertificates, fieldNetworkClientKeyFile)),
		ClientCertificateHost:      strings.TrimSpace(m.value(catNetworkCertificates, fieldNetworkClientCertificateHost)),
		TrustedCertificateHost:     strings.TrimSpace(m.value(catNetworkCertificates, fieldNetworkTrustedCertificateHost)),
		TrustedCertificateSHA256:   canonicalSHA256(m.value(catNetworkCertificates, fieldNetworkTrustedCertificatePin)),
	}
}

func networkIntValue(value string, fallback int) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return parsed
}

func (m *Model) collectNetwork(settings *network.Settings) {
	if settings == nil {
		return
	}
	if m.Scope() == setting.ScopeWorkspace {
		*settings = network.Normalize(m.appDefaults.Network)
		return
	}
	*settings = network.Normalize(m.networkSettingsFromForms())
}

func (m *Model) rebuildNetworkForms() {
	if m == nil || len(m.categories) <= catNetworkRemoteAccess {
		return
	}
	settings := m.appDefaults.Network
	forms := []struct {
		index int
		form  *ui.FormModel
	}{
		{catNetworkConnection, m.buildNetworkConnectionForm(settings)},
		{catNetworkProxy, m.buildNetworkProxyForm(settings)},
		{catNetworkCertificates, m.buildNetworkCertificatesForm(settings)},
		{catNetworkRemoteAccess, m.buildRemoteAccessForm(settings)},
	}
	for _, item := range forms {
		m.categories[item.index].Form = item.form
		m.bindForm(item.index)
	}
}

func (m *Model) validateNetworkSettings() (int, string, bool) {
	if m == nil || m.Scope() != setting.ScopeApplication {
		return 0, "", true
	}
	changed := false
	for _, edit := range m.Edits() {
		if len(edit.Path) != 0 && edit.Path[0] == "network" {
			changed = true
			break
		}
	}
	if !changed {
		return 0, "", true
	}
	for _, category := range []int{catNetworkConnection, catNetworkProxy, catNetworkCertificates, catNetworkRemoteAccess} {
		form := m.categories[category].Form
		form.ValidateAll()
		for _, field := range form.Fields() {
			if field.HasErrors() {
				return category, field.ID, false
			}
		}
	}
	if err := m.networkSettingsFromForms().Validate(); err != nil {
		category, fieldID := networkValidationTarget(err.Error())
		if field := m.fieldAt(category, fieldID); field != nil {
			field.Errors = append(field.Errors, err.Error())
		}
		return category, fieldID, false
	}
	return 0, "", true
}

func networkValidationTarget(message string) (int, string) {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "remote_listen"):
		return catNetworkRemoteAccess, fieldRemoteListen
	case strings.Contains(lower, "remote_public"):
		return catNetworkRemoteAccess, fieldRemotePublicURL
	case strings.Contains(lower, "remote_certificate"):
		return catNetworkRemoteAccess, fieldRemoteCertificate
	case strings.Contains(lower, "remote_key"):
		return catNetworkRemoteAccess, fieldRemoteKey
	case strings.Contains(lower, "session_grace"):
		return catNetworkRemoteAccess, fieldRemoteGrace
	case strings.Contains(lower, "no_proxy"), strings.Contains(lower, "no proxy"):
		return catNetworkProxy, fieldNetworkNoProxy
	case strings.Contains(lower, "proxy_mode"), strings.Contains(lower, "proxy mode"):
		return catNetworkProxy, fieldNetworkProxyMode
	case strings.Contains(lower, "proxy"):
		return catNetworkProxy, fieldNetworkProxyURL
	case strings.Contains(lower, "connect timeout"), strings.Contains(lower, "connect_timeout"):
		return catNetworkConnection, fieldNetworkConnectTimeout
	case strings.Contains(lower, "handshake"), strings.Contains(lower, "tls_handshake"):
		return catNetworkConnection, fieldNetworkTLSHandshakeTimeout
	case strings.Contains(lower, "keep_alive_interval"):
		return catNetworkConnection, fieldNetworkKeepAliveInterval
	case strings.Contains(lower, "keep_alive_count"):
		return catNetworkConnection, fieldNetworkKeepAliveCount
	case strings.Contains(lower, "keepalive"), strings.Contains(lower, "keep-alive"), strings.Contains(lower, "keep_alive"):
		return catNetworkConnection, fieldNetworkKeepAlive
	case strings.Contains(lower, "max_idle"):
		return catNetworkConnection, fieldNetworkMaxIdleConnsPerHost
	case strings.Contains(lower, "idle"):
		return catNetworkConnection, fieldNetworkIdleConnTimeout
	case strings.Contains(lower, "http2_ping_interval"):
		return catNetworkConnection, fieldNetworkHTTP2PingInterval
	case strings.Contains(lower, "http2_ping_timeout"):
		return catNetworkConnection, fieldNetworkHTTP2PingTimeout
	case strings.Contains(lower, "http2"), strings.Contains(lower, "http/2"):
		return catNetworkConnection, fieldNetworkDisableHTTP2
	case strings.Contains(lower, "client key"), strings.Contains(lower, "client_key"):
		return catNetworkCertificates, fieldNetworkClientKeyFile
	case strings.Contains(lower, "client certificate host"), strings.Contains(lower, "identity host"), strings.Contains(lower, "client_certificate_host"):
		return catNetworkCertificates, fieldNetworkClientCertificateHost
	case strings.Contains(lower, "client certificate"), strings.Contains(lower, "client_certificate"):
		return catNetworkCertificates, fieldNetworkClientCertificateFile
	case strings.Contains(lower, "sha"), strings.Contains(lower, "fingerprint"), strings.Contains(lower, "pin"):
		return catNetworkCertificates, fieldNetworkTrustedCertificatePin
	case strings.Contains(lower, "trusted certificate host"), strings.Contains(lower, "exception host"), strings.Contains(lower, "trusted_certificate_host"):
		return catNetworkCertificates, fieldNetworkTrustedCertificateHost
	case strings.Contains(lower, "ca_file"), strings.Contains(lower, "custom ca"):
		return catNetworkCertificates, fieldNetworkCAFile
	case strings.Contains(lower, "tls"):
		return catNetworkCertificates, fieldNetworkTLSMinimumVersion
	default:
		return catNetworkConnection, fieldNetworkConnectTimeout
	}
}
