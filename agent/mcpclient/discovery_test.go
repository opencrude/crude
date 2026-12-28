package mcpclient

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	captypes "crude/types/capability"
)

func TestIncompleteDiscoveryPreservesLastConnection(t *testing.T) {
	for _, malformed := range []struct{ method, result string }{
		{"resources/list", `{"resources":[null]}`},
		{"prompts/list", `{"prompts":[null]}`},
		{"prompts/list", `{"prompts":[{"name":"broken","arguments":[null]}]}`},
	} {
		t.Run(malformed.method, func(t *testing.T) {
			var broken atomic.Bool
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				var request struct {
					ID     json.RawMessage
					Method string
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				var result string
				switch request.Method {
				case "server/discover":
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not found"}}`, request.ID)
					return
				case "initialize":
					result = `{"protocolVersion":"2025-11-25","capabilities":{"resources":{},"prompts":{}},"serverInfo":{"name":"fixture","version":"1"}}`
				case "resources/list":
					result = `{"resources":[{"name":"valid","uri":"file:///valid"}]}`
				case "prompts/list":
					result = `{"prompts":[{"name":"original"}]}`
				default:
					w.WriteHeader(http.StatusAccepted)
					return
				}
				if broken.Load() && request.Method == malformed.method {
					result = malformed.result
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, request.ID, result)
			}))
			t.Cleanup(endpoint.Close)
			manager := New(t.TempDir(), nil)
			t.Cleanup(manager.Close)
			config := captypes.ConnectionConfig{ID: "fixture", Name: "Fixture", Transport: "http", URL: endpoint.URL}
			manager.Configure(map[string]captypes.ConnectionConfig{config.ID: config})
			if err := manager.Connect(t.Context(), config.ID); err != nil {
				t.Fatal(err)
			}
			broken.Store(true)
			if err := manager.Refresh(t.Context(), config.ID); err == nil {
				t.Fatal("incomplete discovery succeeded")
			}
			state := manager.States()[0]
			if state.State != "connected" || len(state.Prompts) != 1 || state.Prompts[0].Name != "original" {
				t.Fatalf("incomplete discovery published a partial connection: %#v", state)
			}
		})
	}
}
