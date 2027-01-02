package setting

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"crude/agent/provider"
)

// BenchmarkEditsManyAccounts compares two drafts that differ in one switch, with
// the accounts of a person who tried many services. Every open settings page
// does it on the UI thread when a setting changes.
func BenchmarkEditsManyAccounts(b *testing.B) {
	before := App{Accounts: map[string]provider.Account{}}
	for i := range 40 {
		before.Accounts[fmt.Sprint("account-", i)] = provider.Account{Connection: provider.Template{ProviderURL: fmt.Sprint("https://service-", i, ".example/v1")}}
	}
	after := CloneApp(before)
	after.UI.ChatView = ChatViewFull
	b.ReportAllocs()
	for b.Loop() {
		if got := Edits(before, after); len(got) != 1 {
			b.Fatalf("edits %+v", got)
		}
	}
}

// The short way for plain values gives the same tree as the way through JSON.
func TestPlainSettingsMatchTheirJSON(t *testing.T) {
	type named string
	for _, value := range []any{"", "text", "\xff broken", named("n"), true, false, 0, -7, int64(1) << 60, uint8(9), 2.5, float32(0.1), math.Inf(1), time.Minute, json.Number("12"), []string{"a"}, []string(nil)} {
		var want any
		raw, _ := json.Marshal(value)
		_ = json.Unmarshal(raw, &want)
		if got := settingsTree(reflect.ValueOf(value)); !reflect.DeepEqual(got, want) {
			t.Errorf("%T %v: %#v, want %#v", value, value, got, want)
		}
	}
}
