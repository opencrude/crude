package coreprotocol

import (
	"maps"
	"strings"
	"testing"
)

// A shell keeps, replaces, adds and removes single stored entries by name
// without ever receiving a stored value; a name it can no longer keep fails
// closed instead of guessing.
func TestSecretMapResolvesEntriesByName(t *testing.T) {
	stored := map[string]string{"X-Tenant": "tenant-secret", "X-Trace": "trace-secret"}
	for _, test := range []struct {
		name   string
		update SecretMap
		want   map[string]string
		err    string
	}{
		{name: "keep all", update: SecretMap{Keep: true}, want: stored},
		{name: "keep one, add one, drop one", update: SecretMap{KeepKeys: []string{"X-Tenant"}, Value: map[string]string{"X-Region": "eu"}},
			want: map[string]string{"X-Tenant": "tenant-secret", "X-Region": "eu"}},
		{name: "replace one", update: SecretMap{KeepKeys: []string{"X-Trace"}, Value: map[string]string{"X-Tenant": "new"}},
			want: map[string]string{"X-Tenant": "new", "X-Trace": "trace-secret"}},
		{name: "clear", update: SecretMap{}, want: nil},
		{name: "kept name no longer stored", update: SecretMap{KeepKeys: []string{"X-Gone"}}, err: "X-Gone is no longer stored"},
		{name: "kept and replaced", update: SecretMap{KeepKeys: []string{"X-Tenant"}, Value: map[string]string{"X-Tenant": "x"}}, err: "cannot be kept and replaced"},
		{name: "keep with entries", update: SecretMap{Keep: true, Value: map[string]string{"X": "y"}}, err: "mutually exclusive"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.update.Resolve(stored)
			if test.err != "" {
				if err == nil || !strings.Contains(err.Error(), test.err) {
					t.Fatalf("error = %v, want %q", err, test.err)
				}
				return
			}
			if err != nil || !maps.Equal(got, test.want) {
				t.Fatalf("resolved %v, %v; want %v", got, err, test.want)
			}
		})
	}
	if stored["X-Tenant"] != "tenant-secret" || len(stored) != 2 {
		t.Fatal("resolving changed the stored map")
	}
}
