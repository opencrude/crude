package settingspages

import (
	"encoding/json"
	"strings"
	"testing"

	"crude/core/shellport/remote"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

func TestMCPTransportSwitchRetainsDraftAndSendsOnlyActiveFields(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindMCP)
	catalog := root.capCatalog
	capabilityAction(catalog, "add")
	draft := model.capabilityDraft
	set := func(id, value string) {
		t.Helper()
		draft.SetValue(id, ui.StringValue(value))
		catalog.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed", Payload: id})
		host.MarkLayout()
		host.Layout()
	}
	host.Resize(38, 19)
	set("name", "Documentation")
	set("id", "docs-test")
	set("url", "https://example.test/mcp")
	if catalog.form.Field("command") != nil || editorView(draft).Field("oauth-client") != nil {
		t.Fatal("a remote server without sign-in shows local or OAuth controls")
	}
	set("auth", "oauth")
	if editorView(draft).Field("oauth-client") == nil {
		t.Fatal("choosing OAuth did not reveal registration fields")
	}
	set("oauth-client", "docs-client")
	set("transport", "stdio")
	if catalog.form.Field("url") != nil || editorView(draft).Field("oauth-client") != nil || catalog.form.Field("command") == nil {
		t.Fatal("local server did not get a local-only editor")
	}
	set("command", "docs-server")
	request, err := catalog.draftAction()
	if err != nil || request.Connection == nil || request.Connection.Command != "docs-server" || request.Connection.URL != "" || request.Connection.OAuthClientID != "" {
		t.Fatalf("local draft included remote settings: %v", err)
	}
	set("args", `"unfinished`)
	set("transport", "http")
	request, err = catalog.draftAction()
	if err != nil || request.Connection == nil || request.Connection.OAuthClientID != "docs-client" || request.Connection.Command != "" || len(request.Connection.Args) != 0 {
		t.Fatalf("inactive arguments affected a remote draft: %v", err)
	}
	set("transport", "stdio")
	if model.capabilityDraft != draft || draft.Field("args").Value.String() != `"unfinished` {
		t.Fatal("switching transport lost unfinished local edits")
	}
}

func TestMCPConnectionOAuthSettingsPreserveWriteOnlyReference(t *testing.T) {
	model, root, _ := capabilityFixture(t, captypes.KindMCP)
	catalog := root.capCatalog
	const id = "registered"
	config := captypes.ConnectionConfig{
		ID: id, Name: "Registered", URL: "https://mcp.example.test/mcp", Transport: "http", Auth: "oauth",
		OAuthClientID: "native-client", OAuthIssuer: "https://issuer.example.test",
		CredentialRef: remote.StoredSecret,
	}
	model.capabilities.Connections[id] = config
	catalog.openItem(id, pageOverview)
	capabilityAction(catalog, "edit")
	form := model.capabilityDraft
	ref := form.Field("oauth-secret-ref")
	if ref == nil || ref.Type != ui.FieldPassword || ref.Placeholder != "Stored" || ref.Value.String() != "" {
		t.Fatal("the existing secret reference must be write-only in the editor")
	}
	form.SetValue("name", ui.StringValue("Renamed"))
	action, err := catalog.draftAction()
	if err != nil || action.Operation != "save-connection" || action.Connection.CredentialRef != remote.StoredSecret || action.Connection.OAuthIssuer != config.OAuthIssuer {
		t.Fatalf("an unrelated edit did not keep the stored reference: %v", err)
	}
	form.SetValue("oauth-issuer", ui.StringValue("https://other.example.test"))
	if _, err := catalog.draftAction(); err == nil {
		t.Fatal("an unchanged masked field silently transferred its secret reference to another issuer")
	}
	form.SetValue("oauth-secret-ref", ui.StringValue("secret:SECOND_CLIENT"))
	action, err = catalog.draftAction()
	if err != nil || action.Connection.CredentialRef != "secret:SECOND_CLIENT" {
		t.Fatalf("the explicit write-only replacement was not staged: %v", err)
	}
	safeBytes, err := json.Marshal(captypes.SafeConnection(*action.Connection))
	if err != nil || strings.Contains(string(safeBytes), "SECOND_CLIENT") || !strings.Contains(string(safeBytes), "https://other.example.test") {
		t.Fatal("the preview leaked the reference or hid the public issuer")
	}
	form.SetValue("oauth-secret-ref", ui.StringValue("-"))
	form.SetValue("oauth-issuer", ui.StringValue(""))
	form.SetValue("oauth-client", ui.StringValue(""))
	form.SetValue("oauth-metadata", ui.StringValue("https://client.example.test/crude.json"))
	action, err = catalog.draftAction()
	if err != nil || action.Connection.CredentialRef != "" || action.Connection.OAuthMetadataURL != "https://client.example.test/crude.json" {
		t.Fatalf("switching to the public metadata registration failed: %v", err)
	}
	b, err := action.Connection.MarshalMsg(nil)
	if err != nil {
		t.Fatal(err)
	}
	var restored captypes.ConnectionConfig
	if _, err := restored.UnmarshalMsg(b); err != nil || restored.OAuthMetadataURL != action.Connection.OAuthMetadataURL || restored.CredentialRef != "" {
		t.Fatal("OAuth settings did not survive the normal connection wire format")
	}
}

// The ways to sign in without the browser cannot work without their values, so
// the editor shows these right after the choice, and only these.
func TestMCPSignInWaysShowAndSendTheirOwnFields(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindMCP)
	catalog := root.capCatalog
	capabilityAction(catalog, "add")
	draft := model.capabilityDraft
	host.Resize(38, 19)
	set := func(id, value string) {
		t.Helper()
		draft.SetValue(id, ui.StringValue(value))
		catalog.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed", Payload: id})
		host.MarkLayout()
		host.Layout()
	}
	set("name", "Documentation")
	set("url", "https://example.test/mcp")
	set("oauth-client", "crude")
	set("oauth-issuer", "https://id.example.test")
	set("oauth-secret-ref", "secret:KEY")
	set("identity-issuer", "https://work.example.test")
	set("identity-client", "crude-at-work")
	set("identity-token", "env:WORK_TOKEN")
	for _, way := range []struct {
		auth   string
		first  string // fields right after the choice
		token  string
		issuer string
	}{
		{captypes.AuthService, "oauth-client oauth-secret-ref oauth-issuer", "", ""},
		{captypes.AuthWorkload, "oauth-client oauth-secret-ref oauth-issuer identity-token", "env:WORK_TOKEN", ""},
		{captypes.AuthCompany, "oauth-client oauth-secret-ref oauth-issuer identity-issuer identity-client identity-secret identity-token", "env:WORK_TOKEN", "https://work.example.test"},
		{captypes.AuthBrowser, "", "", ""},
	} {
		set("auth", way.auth)
		var first []string
		chosen := false
		for _, field := range editorView(draft).Fields() {
			own := strings.HasPrefix(field.ID, "oauth-") || strings.HasPrefix(field.ID, "identity-")
			if chosen && !own {
				break
			}
			if own {
				first = append(first, field.ID)
			}
			chosen = chosen || field.ID == "auth"
		}
		if got := strings.Join(first, " "); got != way.first {
			t.Errorf("%s shows %q after the choice, want %q", way.auth, got, way.first)
		}
		request, err := catalog.draftAction()
		if err != nil || request.Connection == nil {
			t.Fatalf("%s: %v", way.auth, err)
		}
		if c := request.Connection; c.Auth != way.auth || c.IdentityToken != way.token || c.IdentityIssuer != way.issuer || c.OAuthClientID != "crude" || c.CredentialRef != "secret:KEY" {
			t.Errorf("%s sends %+v", way.auth, c)
		}
	}
}
