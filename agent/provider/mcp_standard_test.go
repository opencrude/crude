package provider

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestDrivenAddressRoundTrip(t *testing.T) {
	folder := t.TempDir()
	address, err := ParseDrivenAddress("mcp:serve?listen=100.64.0.7:7341&url=https://box.tailnet.ts.net/&folder=" + url.QueryEscape(folder))
	if err != nil {
		t.Fatal(err)
	}
	want := DrivenAddress{Listen: "100.64.0.7:7341", PublicURL: "https://box.tailnet.ts.net", Folder: folder}
	if address != want {
		t.Fatalf("address = %+v", address)
	}
	again, err := ParseDrivenAddress(address.String())
	if err != nil || again != address {
		t.Fatalf("round trip = %+v, %v", again, err)
	}
	if got := address.Endpoint("key/with space"); got != "https://box.tailnet.ts.net/mcp/key%2Fwith%20space" {
		t.Fatalf("endpoint = %q", got)
	}
	plain, err := ParseDrivenAddress("mcp:serve")
	if err != nil || plain.Listen != DefaultDrivenListen {
		t.Fatalf("default address = %+v, %v", plain, err)
	}
	if got := (DrivenAddress{Listen: "0.0.0.0:9000"}).Endpoint("k"); got != "http://127.0.0.1:9000/mcp/k" {
		t.Fatalf("wildcard endpoint = %q", got)
	}
}

func TestDrivenAddressRejectsBadValues(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:7341",
		"mcp:other",
		"mcp:serve?listen=nope",
		"mcp:serve?listen=127.0.0.1:99999",
		"mcp:serve?url=ftp://host",
		"mcp:serve?folder=relative/path",
		"mcp:serve?token=secret",
	} {
		if _, err := ParseDrivenAddress(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestDrivenTemplateIsAnAccountWithoutAModelAPI(t *testing.T) {
	template := DefaultTemplates()[DrivenTemplateID]
	if err := template.Validate(); err != nil {
		t.Fatalf("template: %v", err)
	}
	template.AuthType = AuthBearer
	if err := template.Validate(); err == nil {
		t.Fatal("an MCP client template took another authentication")
	}
	wrong := DefaultTemplates()["openai"]
	wrong.ProviderURL = "mcp:serve"
	if err := wrong.Validate(); err == nil || !strings.Contains(err.Error(), "MCP client") {
		t.Fatalf("an mcp: address on a model API = %v", err)
	}
	p := FromPreset(DrivenTemplateID, "access-key-access-key", "")
	if !p.IsDriven() || p.IsExternalAgent() || p.HasModelAPI() {
		t.Fatalf("provider kinds: driven=%v external=%v api=%v", p.IsDriven(), p.IsExternalAgent(), p.HasModelAPI())
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Client(); !errors.Is(err, ErrExternalAgent) {
		t.Fatalf("client = %v", err)
	}
	for _, protocol := range ModelAPIProtocols() {
		if protocol.Info().ID == DrivenProtocolID {
			t.Fatal("the MCP client protocol is listed as a model API")
		}
	}
	if !Permanent(&SetupError{Message: "Choose another model."}) {
		t.Fatal("a setup error is retried")
	}
}
