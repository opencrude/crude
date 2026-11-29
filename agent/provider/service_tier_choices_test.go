package provider

import (
	"reflect"
	"testing"
)

func TestServiceTierChoicesForMapsProtocolTiersToRoleChoices(t *testing.T) {
	for _, tc := range []struct {
		name          string
		offered, want []string
	}{
		{"default and flex", []string{"default", "flex"}, []string{"standard", "flex"}},
		// Priority is the earlier name of Fast: offered as Fast, never as a second choice.
		{"priority is offered as fast", []string{"priority"}, []string{"fast"}},
		{"protocol names do not change role order or duplicate choices", []string{"flex", "fast", "priority", "standard_only", "default", "auto"}, []string{"standard", "fast", "flex"}},
		{"responses speeds", []string{"auto", "default", "flex", "priority", "fast", "ultrafast"}, []string{"standard", "fast", "ultrafast", "flex"}},
		{"protocol without tiers", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ServiceTierChoicesFor(tc.offered); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("choices for %v = %#v, want %#v", tc.offered, got, tc.want)
			}
		})
	}
}

// A saved Priority choice keeps sending wherever Fast can be sent, and both
// native names read back as Fast.
func TestSavedPriorityFollowsFast(t *testing.T) {
	for _, offered := range [][]string{{"auto", "standard_only", "fast"}, {"standard", "flex", "priority"}, {"auto", "default", "flex", "priority", "fast"}} {
		if !ServiceTierOffered(offered, "priority") || !ServiceTierOffered(offered, "fast") {
			t.Fatalf("priority/fast not both offered by %v", offered)
		}
	}
	for _, native := range []string{"fast", "priority", "PRIORITY "} {
		if got := RoleServiceTier(native); got != "fast" {
			t.Fatalf("RoleServiceTier(%q) = %q, want fast", native, got)
		}
	}
	if got := RoleServiceTier("auto"); got != "" {
		t.Fatalf("auto has a role-level name %q", got)
	}
}
