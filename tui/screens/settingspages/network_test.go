package settingspages

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"crude/internal/network"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

func TestSettingsNetworkGroupOrderAndSearch(t *testing.T) {
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		model := NewScoped(theme.DefaultDark(), setting.App{}, nil, scope, setting.App{}, setting.WorkspaceOverrides{})
		var headers []string
		var networkPages []string
		group := ""
		for _, item := range model.CategoryItems() {
			switch {
			case item.Header:
				headers = append(headers, item.Label)
				group = item.Label
			case !item.Spacer && group == "Network":
				networkPages = append(networkPages, item.Label)
			}
		}
		if want := []string{"IDE", "AI", "Security", "Network"}; !reflect.DeepEqual(headers, want) {
			t.Fatalf("scope %s group order = %v, want %v", scope, headers, want)
		}
		if want := []string{"Connection", "Proxy", "Certificates", "Remote access"}; !reflect.DeepEqual(networkPages, want) {
			t.Fatalf("scope %s Network pages = %v, want %v", scope, networkPages, want)
		}

		for query, want := range map[string]string{
			"HTTP_PROXY":  "Proxy",
			"self-signed": "Certificates",
			"keep-alive":  "Connection",
		} {
			if found := searchPages(model, query); len(found) != 1 || model.categories[found[0]].Name != want {
				t.Fatalf("scope %s query %q pages = %v, want %s", scope, query, found, want)
			}
		}
	}
}

func TestNetworkSettingsRoundTripAndValidation(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	configured := network.Settings{
		ProxyMode:                  network.ProxyModeCustom,
		ProxyURL:                   "socks5://user:password@proxy.example:1080",
		LocalDNS:                   true,
		DirectPrograms:             true,
		DirectCalls:                true,
		NoProxy:                    "localhost,.internal.example,10.0.0.0/8",
		ConnectTimeoutSeconds:      45,
		TLSHandshakeTimeoutSeconds: 12,
		KeepAliveSeconds:           40,
		KeepAliveIntervalSeconds:   12,
		KeepAliveCount:             4,
		IdleConnTimeoutSeconds:     120,
		MaxIdleConnsPerHost:        24,
		DisableHTTP2:               true,
		HTTP2PingIntervalSeconds:   20,
		HTTP2PingTimeoutSeconds:    7,
		TLSMinimumVersion:          network.TLSMinimumVersion13,
		CAFile:                     "/secure/roots.pem",
		ClientCertificateFile:      "/secure/client.pem",
		ClientKeyFile:              "/secure/client.key",
		ClientCertificateHost:      "api.example",
		TrustedCertificateHost:     "lab.example",
		TrustedCertificateSHA256:   pin,
	}
	model := New(theme.DefaultDark(), setting.App{Network: configured}, nil)
	if got, want := model.AppSettings().Network, network.Normalize(configured); !reflect.DeepEqual(got, want) {
		t.Fatalf("network settings round trip = %+v, want %+v", got, want)
	}

	model.SelectCategory(catNetworkConnection)
	model.SetValueForTest(catNetworkConnection, fieldNetworkMaxIdleConnsPerHost, "1001")
	if _, ok := model.PrepareSave(); ok {
		t.Fatal("out-of-range network setting emitted SaveMsg")
	}
	if model.SelectedCategory() != catNetworkConnection {
		t.Fatalf("invalid network save selected category %d, want Connection", model.SelectedCategory())
	}
	if field := model.fieldAt(catNetworkConnection, fieldNetworkMaxIdleConnsPerHost); field == nil || !field.HasErrors() {
		t.Fatal("network.Settings.Validate error was not attached to max idle connections")
	}

	model.SetValueForTest(catNetworkConnection, fieldNetworkMaxIdleConnsPerHost, "25")
	model.SetValueForTest(catNetworkCertificates, fieldNetworkClientKeyFile, "")
	model.SelectCategory(catNetworkCertificates)
	if _, ok := model.PrepareSave(); ok {
		t.Fatal("incomplete mTLS identity emitted SaveMsg")
	}
	if model.SelectedCategory() != catNetworkCertificates {
		t.Fatalf("incomplete mTLS identity selected category %d, want Certificates", model.SelectedCategory())
	}
	if field := model.fieldAt(catNetworkCertificates, fieldNetworkClientKeyFile); field == nil || !field.HasErrors() {
		t.Fatal("mTLS relationship error was not attached to the client key field")
	}
}

func TestWorkspaceChangesOnlyItsProxy(t *testing.T) {
	app := setting.App{Network: network.Settings{
		ProxyMode:                network.ProxyModeCustom,
		ProxyURL:                 "https://person@proxy.example:8443",
		ConnectTimeoutSeconds:    44,
		TrustedCertificateHost:   "lab.example",
		TrustedCertificateSHA256: strings.Repeat("cd", 32),
	}}
	setting.ApplyAppDefaults(&app)
	model := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeWorkspace, app, setting.WorkspaceOverrides{})
	for _, category := range []int{catNetworkConnection, catNetworkCertificates} {
		for _, field := range model.categories[category].Form.Fields() {
			if field.Type != ui.FieldSeparator && field.Type != ui.FieldSpacer && !field.ReadOnly {
				t.Fatalf("workspace network field %q on category %d is editable", field.ID, category)
			}
		}
	}
	model.SetValueForTest(catNetworkConnection, fieldNetworkConnectTimeout, "88")
	if got := model.value(catNetworkConnection, fieldNetworkConnectTimeout); got != "44" || len(model.Edits()) != 0 {
		t.Fatalf("workspace edited the application's time limit to %q", got)
	}

	// It starts with the application's proxy and shows which one that is.
	model.SelectCategory(catNetworkProxy)
	root := NewSurface(theme.DefaultDark(), model)
	plain := bufferPlain(paintAccountSurface(t, root, 110, 25))
	for _, want := range []string{"Same as application", "HTTPS · proxy.example:8443"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("the page does not show %q:\n%s", want, plain)
		}
	}
	apply := func() network.Proxy {
		t.Helper()
		message, ok := model.PrepareSave()
		if !ok {
			t.Fatalf("not saved: %s", model.SaveError())
		}
		overrides := model.storedOverrides
		if err := setting.ApplyEdits(&overrides, message.Edits); err != nil {
			t.Fatal(err)
		}
		model.FinishSave(nil)
		model.AcceptLayers(app, overrides)
		return setting.StoredWorkspaceProxy(overrides)
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyMode, network.ProxyModeCustom)
	if _, ok := model.PrepareSave(); ok || !strings.Contains(model.SaveError(), "Enter the address") {
		t.Fatalf("a proxy without an address was saved: %q", model.SaveError())
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyAddress, "127.0.0.1:8118")
	want := network.Proxy{Mode: network.ProxyModeCustom, URL: "http://127.0.0.1:8118", NoProxy: network.DefaultNoProxy}
	if got := apply(); got != want {
		t.Fatalf("workspace proxy = %+v, want %+v", got, want)
	}
	if !model.workspaceOverridesPage(catNetworkProxy) || model.workspaceOverridesPage(catNetworkConnection) {
		t.Fatal("the sidebar does not mark the page that the workspace changes")
	}
	// Going back keeps the address for the next time.
	model.SetValueForTest(catNetworkProxy, fieldProxyMode, proxyInherited)
	if got := apply(); got.Mode != "" || got.URL != want.URL {
		t.Fatalf("the workspace did not go back and keep its address: %+v", got)
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyMode, network.ProxyModeCustom)
	if got := apply(); got != want {
		t.Fatalf("the kept proxy = %+v, want %+v", got, want)
	}
}

func TestProxyPageUnderstandsWhatPeoplePaste(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{}, nil)
	model.SetValueForTest(catNetworkProxy, fieldProxyMode, network.ProxyModeCustom)
	model.SetValueForTest(catNetworkProxy, fieldProxyAddress, "socks5h://person:pass%20word@proxy.example:1080")
	for field, want := range map[string]string{fieldProxyType: "socks5", fieldProxyAddress: "proxy.example:1080", fieldProxyUser: "person", fieldProxyPassword: "pass word", fieldProxyLookup: lookupByProxy} {
		if got := model.value(catNetworkProxy, field); got != want {
			t.Fatalf("%s = %q, want %q", field, got, want)
		}
	}
	if got := model.AppSettings().Network; got.ProxyURL != "socks5://person:pass%20word@proxy.example:1080" || got.LocalDNS {
		t.Fatalf("stored proxy = %+v", got.Proxy())
	}
	// The risk is on the page, not only in help, for as long as it exists.
	model.SetValueForTest(catNetworkProxy, fieldProxyLookup, lookupHere)
	lookup := model.fieldAt(catNetworkProxy, fieldProxyLookup)
	if !lookup.DescriptionImportant || !lookup.DescriptionRisk || !strings.Contains(lookup.Description, "Risk") || !model.AppSettings().Network.LocalDNS {
		t.Fatalf("local name lookup has no warning: %+v", lookup)
	}
	if help := model.fieldAt(catNetworkProxy, fieldProxyCalls).Description; !strings.Contains(help, "only if your proxy cannot carry the call") {
		t.Errorf("direct voice help: %s", help)
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyCalls, "on")
	calls := model.fieldAt(catNetworkProxy, fieldProxyCalls)
	if !calls.DescriptionImportant || !calls.DescriptionRisk || !strings.Contains(calls.Description, "Risk") || !model.AppSettings().Network.DirectCalls {
		t.Fatalf("direct voice has no warning: %+v", calls)
	}
	// An HTTP proxy always looks up names itself.
	model.SetValueForTest(catNetworkProxy, fieldProxyType, "http")
	if model.fieldAt(catNetworkProxy, fieldProxyLookup) != nil || model.AppSettings().Network.LocalDNS {
		t.Fatal("an HTTP proxy kept the choice of a SOCKS proxy")
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyAddress, "proxy.example")
	if _, ok := model.PrepareSave(); ok || !model.fieldAt(catNetworkProxy, fieldProxyAddress).HasErrors() {
		t.Fatal("an address without a port was saved")
	}
}

// A person can also type a whole address. The page must not split it while
// they type.
func TestProxyPageWaitsForATypedAddress(t *testing.T) {
	const whole = "socks5://person:word@proxy.example:1080"
	model := New(theme.DefaultDark(), setting.App{}, nil)
	model.SelectCategory(catNetworkProxy)
	model.SetValueForTest(catNetworkProxy, fieldProxyMode, network.ProxyModeCustom)
	root := NewSurface(theme.DefaultDark(), model)
	paintAccountSurface(t, root, 110, 40)
	root.form.FocusField(fieldProxyAddress)
	for end := range len(whole) {
		model.SetValueForTest(catNetworkProxy, fieldProxyAddress, whole[:end+1])
		if got := model.value(catNetworkProxy, fieldProxyAddress); got != whole[:end+1] {
			t.Fatalf("the page changed %q to %q", whole[:end+1], got)
		}
	}
	if got := model.AppSettings().Network.ProxyURL; got != whole {
		t.Fatalf("a save before the next row stores %q", got)
	}
	root.form.FocusField(fieldProxyUser)
	for field, want := range map[string]string{fieldProxyType: "socks5", fieldProxyAddress: "proxy.example:1080", fieldProxyUser: "person", fieldProxyPassword: "word"} {
		if got := model.value(catNetworkProxy, field); got != want {
			t.Fatalf("%s = %q, want %q", field, got, want)
		}
	}
	if got := model.AppSettings().Network.ProxyURL; got != whole {
		t.Fatalf("stored = %q", got)
	}
}

func TestProxyPageNeverSendsAStoredPasswordElsewhere(t *testing.T) {
	stored := setting.PublicProxyURL("http://person:private@proxy.example:8080")
	model := New(theme.DefaultDark(), setting.App{Network: network.Settings{ProxyMode: network.ProxyModeCustom, ProxyURL: stored}}, nil)
	if len(model.Edits()) != 0 {
		t.Fatalf("opening the page changed the proxy: %v", model.Edits())
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyUser, "someone")
	model.SetValueForTest(catNetworkProxy, fieldProxyType, "socks5")
	if got := model.value(catNetworkProxy, fieldProxyPassword); got != setting.StoredSecret {
		t.Fatal("the same server asked for the password again")
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyAddress, "proxy.example:9090")
	if got := model.value(catNetworkProxy, fieldProxyPassword); got != "" || strings.Contains(model.AppSettings().Network.ProxyURL, "stored") {
		t.Fatal("another server kept the stored password")
	}
}

func TestProxyTestSaysWhatHappened(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{}, nil)
	model.SetValueForTest(catNetworkProxy, fieldProxyMode, network.ProxyModeCustom)
	if cmd := model.checkProxy(); cmd != nil || !model.fieldAt(catNetworkProxy, fieldProxyCheck).HasErrors() {
		t.Fatal("a test without an address started")
	}
	model.SetValueForTest(catNetworkProxy, fieldProxyAddress, "127.0.0.1:8118")
	cmd := model.checkProxy()
	if cmd == nil || model.checkProxy() != nil {
		t.Fatal("the test did not start exactly one time")
	}
	request, ok := cmd().(ProxyCheckRequestMsg)
	if !ok || request.Proxy == nil || request.Proxy.URL != "http://127.0.0.1:8118" {
		t.Fatalf("request = %#v", request)
	}
	model.applyProxyCheck(ProxyCheckResultMsg{Target: model, Generation: request.Generation, Result: network.CheckResult{Host: "api.example.com", Proxy: "127.0.0.1:8118"}})
	if field := model.fieldAt(catNetworkProxy, fieldProxyCheck); field.HasErrors() || !strings.Contains(field.Description, "api.example.com answered through 127.0.0.1:8118") {
		t.Fatalf("result = %+v", field)
	}
	// An edit makes the old answer untrue.
	model.SetValueForTest(catNetworkProxy, fieldProxyAddress, "127.0.0.1:8119")
	model.applyProxyCheck(ProxyCheckResultMsg{Target: model, Generation: request.Generation, Err: errors.New("late")})
	if field := model.fieldAt(catNetworkProxy, fieldProxyCheck); field.HasErrors() || strings.Contains(field.Description, "answered") {
		t.Fatalf("an old answer stayed: %+v", field)
	}
}

func TestNetworkScopeSwitchRebuildsApplicationOwnership(t *testing.T) {
	app := setting.App{Network: network.Settings{
		ProxyMode:             network.ProxyModeCustom,
		ProxyURL:              "https://user:password@proxy.example:8443",
		ConnectTimeoutSeconds: 41,
	}}
	setting.ApplyAppDefaults(&app)
	model := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, setting.WorkspaceOverrides{})
	root := NewSurface(theme.DefaultDark(), model)
	if field := model.fieldAt(catNetworkConnection, fieldNetworkConnectTimeout); field == nil || field.ReadOnly {
		t.Fatal("Application Network field is not editable")
	}

	model.SetScope(setting.ScopeWorkspace)
	root.SetModel(model)
	model.SelectCategory(catNetworkConnection)
	root.refreshForm()
	if field := model.fieldAt(catNetworkConnection, fieldNetworkConnectTimeout); field == nil || !field.ReadOnly || field.Value.String() != "41" {
		t.Fatalf("Workspace scope did not rebuild an inherited read-only Network field: %+v", field)
	}
	if root.showReset() {
		t.Fatal("Workspace Network scope exposed Reset section after switching")
	}

	model.SetScope(setting.ScopeApplication)
	root.SetModel(model)
	model.SelectCategory(catNetworkConnection)
	root.refreshForm()
	if field := model.fieldAt(catNetworkConnection, fieldNetworkConnectTimeout); field == nil || field.ReadOnly || field.Value.String() != "41" {
		t.Fatalf("Application scope did not restore editable Network fields: %+v", field)
	}
}

func TestNetworkDirtyDiscardAndAsyncSaveLifecycle(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{}, nil)
	root := NewSurface(theme.DefaultDark(), model)
	model.SetValueForTest(catNetworkProxy, fieldProxyMode, network.ProxyModeCustom)
	model.SetValueForTest(catNetworkProxy, fieldProxyAddress, "socks5h://user:password@proxy.example:1080")
	if !model.hasUnsavedPreferences() {
		t.Fatal("network edit did not mark settings dirty")
	}
	message, ok := model.PrepareSave()
	if !ok || !model.Saving() {
		t.Fatal("valid Network save did not enter the retained saving state")
	}
	settings := setting.CloneApp(model.layerBase)
	if ok {
		if err := setting.ApplyEdits(&settings, message.Edits); err != nil {
			t.Fatal(err)
		}
	}
	if !ok || message.Target != model || settings.Network.ProxyURL != "socks5://user:password@proxy.example:1080" {
		t.Fatalf("save message lost target or Network values: %#v", message)
	}
	model.SetValueForTest(catNetworkConnection, fieldNetworkConnectTimeout, "88")
	if _, ok := model.PrepareSave(); ok {
		t.Fatal("pending write started a duplicate save")
	}
	other := New(theme.DefaultDark(), setting.App{}, nil)
	if root.FinishSave(other, errors.New("wrong owner")) {
		t.Fatal("save result for a replacement model was accepted")
	}
	saveErr := usertext.InputError("Choose a certificate file that Crude can read.")
	if !root.FinishSave(model, saveErr) || model.Saving() || model.SaveError() != "Could not save the settings. Choose a certificate file that Crude can read." {
		t.Fatalf("failed save did not restore the retained draft: saving=%v error=%q", model.Saving(), model.SaveError())
	}
	if got := model.value(catNetworkProxy, fieldProxyAddress); got != "proxy.example:1080" || !model.hasUnsavedPreferences() {
		t.Fatalf("failed save lost the dirty proxy draft: value=%q dirty=%v", got, model.hasUnsavedPreferences())
	}

	if _, ok := model.PrepareSave(); !ok || !model.Saving() {
		t.Fatal("failed Network save could not be retried")
	}
	if !root.FinishSave(model, nil) || model.Saving() || model.hasUnsavedPreferences() || model.SaveError() != "" {
		t.Fatalf("successful save did not commit the retained baseline: saving=%v dirty=%v error=%q", model.Saving(), model.hasUnsavedPreferences(), model.SaveError())
	}
}

func TestNetworkPagesPaintAtDesktopAndNarrowSizes(t *testing.T) {
	for _, page := range []struct {
		category int
		field    string
		label    string
	}{
		{catNetworkConnection, fieldNetworkDisableHTTP2, "Use only HTTP/1.1"},
		{catNetworkProxy, fieldProxyCheck, "Test"},
		{catNetworkCertificates, fieldNetworkTrustedCertificatePin, "Its SHA-256"},
	} {
		for _, size := range []ui.Size{{W: 124, H: 30}, {W: 70, H: 18}} {
			model := New(theme.DefaultDark(), setting.App{}, nil)
			model.SelectCategory(page.category)
			root := NewSurface(theme.DefaultDark(), model)
			root.refreshForm()
			host := ui.NewHost(theme.DefaultDark(), root)
			host.Resize(size.W, size.H)
			host.Layout()
			if !root.form.FocusField(page.field) {
				t.Fatalf("category=%d cannot focus %q", page.category, page.field)
			}
			host.MarkLayout()
			host.Layout()
			buffer := surface.NewCellBuffer(size.W, size.H)
			host.Paint(buffer)
			plain := bufferPlain(buffer)
			if !strings.Contains(plain, page.label) || strings.Contains(plain, "[ Save ]") {
				t.Fatalf("category=%d size=%+v clipped Network control or footer:\n%s", page.category, size, plain)
			}
		}
	}
}
