package setting

import (
	"encoding/json"
	"slices"

	"crude/internal/network"
	"crude/types/usertext"
)

// workspaceNetworkFields are the network fields that a workspace can store.
var workspaceNetworkFields = []string{"proxy_mode", "proxy_url", "no_proxy", "proxy_local_dns", "proxy_direct_programs", "proxy_direct_calls"}

// WorkspaceProxy returns the workspace's own proxy choice, or nil when it uses
// the application's. The choice is complete: nothing in it comes from the
// application. Connection limits, certificates and remote access are never
// workspace settings. Data that cannot be read gives a choice that blocks the
// network, not the application's proxy.
func WorkspaceProxy(ws WorkspaceOverrides) *network.Proxy {
	own := StoredWorkspaceProxy(ws)
	if own.Mode == "" {
		return nil
	}
	return &own
}

// StoredWorkspaceProxy also returns the address that a workspace keeps while
// it uses the application's proxy, so the person can go back to it. Its Mode
// is then empty.
func StoredWorkspaceProxy(ws WorkspaceOverrides) network.Proxy {
	var stored network.Proxy
	if len(ws.Network) != 0 && json.Unmarshal(ws.Network, &stored) != nil {
		return network.Proxy{Mode: "unreadable"}
	}
	return stored
}

// ValidateWorkspaceNetworkEdits lets a workspace change only its proxy.
func ValidateWorkspaceNetworkEdits(edits []Edit) error {
	for _, edit := range edits {
		if len(edit.Path) == 0 || edit.Path[0] != "network" || len(edit.Path) == 1 && edit.After == nil {
			continue
		}
		if len(edit.Path) != 2 || !slices.Contains(workspaceNetworkFields, edit.Path[1]) {
			return usertext.InputError("A workspace can change only its proxy. Change the other network settings in Application settings.")
		}
	}
	return nil
}

// PublicProxyURL returns a proxy address for a shell. StoredSecret stands for
// its password.
func PublicProxyURL(raw string) string {
	address, err := network.ParseProxyAddress(raw)
	if err != nil {
		return "" // the text can hold a password in a form that Crude cannot find
	}
	if address.Password != "" {
		address.Password = StoredSecret
	}
	return address.String()
}

// KeepsProxyPassword reports whether a password that was entered for one proxy
// address can go to another: only to the same server and port, and never from
// an encrypted connection to one that is not.
func KeepsProxyPassword(entered, next string) bool {
	before, err := network.ParseProxyAddress(entered)
	if err != nil {
		return false
	}
	after, err := network.ParseProxyAddress(next)
	return err == nil && before.Host == after.Host && (before.Scheme != "https" || after.Scheme == "https")
}

// RestoreProxyPassword puts the stored password back in an address from a
// shell, if KeepsProxyPassword allows it.
func RestoreProxyPassword(raw, stored string) (string, error) {
	address, err := network.ParseProxyAddress(raw)
	if err != nil || address.Password != StoredSecret {
		return raw, nil // validation reports a bad address
	}
	before, err := network.ParseProxyAddress(stored)
	if err != nil || before.Password == "" || !KeepsProxyPassword(stored, raw) {
		return "", usertext.InputError("Enter the password of the proxy again.")
	}
	address.Password = before.Password
	return address.String(), nil
}

// RestoreProxyEdit applies RestoreProxyPassword to the edit of the address.
func RestoreProxyEdit(edits []Edit, stored string) ([]Edit, error) {
	edits = slices.Clone(edits)
	for i, edit := range edits {
		var raw string
		if !slices.Equal(edit.Path, []string{"network", "proxy_url"}) || json.Unmarshal(edit.After, &raw) != nil {
			continue
		}
		restored, err := RestoreProxyPassword(raw, stored)
		if err != nil {
			return nil, err
		}
		edits[i].After, _ = json.Marshal(restored)
	}
	return edits, nil
}
