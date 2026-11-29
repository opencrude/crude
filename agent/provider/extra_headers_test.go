package provider

import (
	"strings"
	"testing"

	"crude/internal/providersim"
)

// Extra headers saved on an account reach every request the account makes:
// the chat request and the model list. The account's own credential header
// stays the account's.
func TestExtraHeadersReachEveryRequest(t *testing.T) {
	server := providersim.New(t)
	server.Script(providersim.Text("hi").WithoutUsage())
	p := &Provider{ID: "gateway", APIKey: "key"}
	template := Template{
		Name: "Gateway", ProviderURL: server.BaseURL(providersim.Chat), APIStandard: "openai", AuthType: AuthBearer,
		Headers: map[string]string{"X-Tenant": "acme", "X-Region": "eu-west"},
	}
	if err := template.Apply(p); err != nil {
		t.Fatal(err)
	}
	client, err := p.Client()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Complete(t.Context(), &ChatRequest{Model: "m", Messages: []ChatMessage{NewTextMessage("user", "hello")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	requests := server.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want chat and models", len(requests))
	}
	for _, request := range requests {
		if request.Header.Get("X-Tenant") != "acme" || request.Header.Get("X-Region") != "eu-west" {
			t.Errorf("%s %s lost the extra headers: %v", request.Method, request.Path, request.Header)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer key" {
			t.Errorf("%s %s authorization = %q", request.Method, request.Path, got)
		}
	}
}

// The editor rule names each problem in a sentence the user can act on. The
// part a request needs also guards Template.Validate, but stricter editor
// checks never stop an account that was saved before them.
func TestExtraHeaderProblems(t *testing.T) {
	for _, test := range []struct {
		names, values []string
		auth, header  string
		want          string
	}{
		{names: []string{"X-Tenant"}, values: []string{"acme"}},
		{names: []string{""}, values: []string{"acme"}, want: "Enter a name for each header."},
		{names: []string{"X Tenant"}, values: []string{"acme"}, want: `"X Tenant" is not a valid header name`},
		{names: []string{"X-Tenant"}, values: []string{" "}, want: "Enter a value for X-Tenant."},
		{names: []string{"X-Tenant"}, values: []string{"a\r\nInjected: yes"}, want: "contains a character that a header cannot carry"},
		{names: []string{"authorization"}, values: []string{"Bearer x"}, want: "Put credentials in API key"},
		{names: []string{"X-Key"}, values: []string{"x"}, auth: AuthCustomHeader, header: "x-key", want: "Put credentials in API key"},
		{names: []string{"Content-Type"}, values: []string{"text/plain"}, want: "Crude sets Content-Type itself"},
		{names: []string{"X-Tenant", "x-tenant"}, values: []string{"a", "b"}, want: "x-tenant is in the list twice"},
	} {
		got := ExtraHeadersProblem(test.names, test.values, test.auth, test.header)
		if test.want == "" && got != "" || !strings.Contains(got, test.want) {
			t.Errorf("%v=%v: problem %q, want %q", test.names, test.values, got, test.want)
		}
	}

	valid := Template{Name: "Gateway", ProviderURL: "https://gateway.example/v1", APIStandard: "openai", AuthType: AuthBearer}
	saved := valid
	saved.Headers = map[string]string{"X-Empty": ""}
	if err := saved.Validate(); err != nil {
		t.Fatalf("a saved account with an empty header value stopped working: %v", err)
	}
	broken := valid
	broken.Headers = map[string]string{"X Tenant": "acme"}
	if err := broken.Validate(); err == nil || !strings.Contains(err.Error(), "not a valid header name") {
		t.Fatalf("a header name that HTTP rejects was accepted: %v", err)
	}
}
