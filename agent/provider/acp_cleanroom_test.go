package provider

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestCleanRoomAddressRoundTrip(t *testing.T) {
	raw := "acp:cleanroom?account=main&account=helper&net=registries&allow=Example.COM&allow=*.pkg.dev"
	address, err := ParseAgentAddress(raw)
	if err != nil {
		t.Fatal(err)
	}
	room := address.CleanRoom
	if room == nil || !slices.Equal(room.Accounts, []string{"main", "helper"}) || room.NetworkPolicy() != CleanRoomNetworkRegistries || !slices.Equal(room.Allow, []string{"example.com", "*.pkg.dev"}) {
		t.Fatalf("parsed %+v", room)
	}
	again, err := ParseAgentAddress(address.String())
	if err != nil {
		t.Fatal(err)
	}
	if again.String() != address.String() {
		t.Fatalf("%q became %q", address.String(), again.String())
	}
	if !strings.HasPrefix(address.ID(), "acp:cleanroom:") || strings.Contains(address.ID(), "main") {
		t.Fatalf("ID %q", address.ID())
	}
}

func TestCleanRoomAddressDefaultsToNoNetwork(t *testing.T) {
	for _, raw := range []string{CleanRoomAccountAddress("a", ""), CleanRoomAccountAddress("a", CleanRoomNetworkOff), "acp:cleanroom?account=a&net=off"} {
		address, err := ParseAgentAddress(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if address.CleanRoom.NetworkPolicy() != CleanRoomNetworkOff || strings.Contains(address.String(), "net=") {
			t.Fatalf("%s: %+v %s", raw, address.CleanRoom, address.String())
		}
	}
}

func TestCleanRoomAddressRefusesBadValues(t *testing.T) {
	for _, raw := range []string{
		"acp:cleanroom",
		"acp:cleanroom?net=open",
		"acp:cleanroom?account=a&net=everything",
		"acp:cleanroom?account=a&allow=http://evil.example",
		"acp:cleanroom?account=a&allow=localhost",
		"acp:cleanroom?account=a&path=/bin/sh",
	} {
		if _, err := ParseAgentAddress(raw); err == nil {
			t.Errorf("%s was accepted", raw)
		}
	}
}

func TestCleanRoomIDKeepsSessionsAcrossNetworks(t *testing.T) {
	off, _ := ParseAgentAddress(CleanRoomAccountAddress("a", ""))
	open, _ := ParseAgentAddress(CleanRoomAccountAddress("a", CleanRoomNetworkOpen))
	other, _ := ParseAgentAddress(CleanRoomAccountAddress("b", ""))
	if off.ID() != open.ID() {
		t.Fatal("the network changed the clean room's agent identity")
	}
	if off.ID() == other.ID() {
		t.Fatal("two accounts gave the same clean room identity")
	}
	if off.String() == open.String() {
		t.Fatal("two networks gave the same address")
	}
}

func TestCleanRoomOf(t *testing.T) {
	room, ok := CleanRoomOf(Template{APIStandard: AgentProtocolID, ProviderURL: CleanRoomAccountAddress("a", CleanRoomNetworkOpen)})
	if !ok || room.Accounts[0] != "a" || room.NetworkPolicy() != CleanRoomNetworkOpen {
		t.Fatalf("room = %+v %t", room, ok)
	}
	if _, ok := CleanRoomOf(Template{APIStandard: AgentProtocolID, ProviderURL: "acp:claude-acp"}); ok {
		t.Fatal("a registry agent read as a clean room")
	}
	if _, ok := CleanRoomOf(Template{APIStandard: "openai", ProviderURL: CleanRoomAccountAddress("a", "")}); ok {
		t.Fatal("another protocol read as a clean room")
	}
	template := Template{Name: "Clean room", APIStandard: AgentProtocolID, ProviderURL: CleanRoomAccountAddress("a", ""), AuthType: AuthNone}
	if err := template.Validate(); err != nil {
		t.Fatalf("a clean room account is not valid: %v", err)
	}
}

func TestCredentialHeadersHoldOnlyCredentials(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	p := FromPreset("openai", "sk-secret", server.URL)
	headers, err := p.CredentialHeaders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if headers.Get("Authorization") != "Bearer sk-secret" {
		t.Fatalf("headers = %v", headers)
	}
	full, err := p.RequestHeaders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name := range headers {
		if full.Get(name) == "" {
			t.Errorf("%s is not a header of the provider's requests", name)
		}
	}
	if len(headers) >= len(full) && len(full) > 1 {
		t.Errorf("credential headers %v hold every request header %v", headers, full)
	}
}
