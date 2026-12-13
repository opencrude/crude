package providersim

import (
	"encoding/base64"
	"strings"
	"testing"
)

// A request that carries a large data URL validates as before, and a long
// string that breaks a length rule is still refused. Neither error text nor
// the work spent on rejected schema branches grows with the payload.
func TestSchemaValidationOfLongStrings(t *testing.T) {
	b, err := wireBundle(Chat)
	if err != nil {
		t.Fatal(err)
	}
	image := "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, 4<<20))
	request := map[string]any{
		"model": "gpt-4o-mini",
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "Look."},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": image}},
		}}},
	}
	if err := b.validate(chatRequestSchema, request); err != nil {
		t.Fatalf("valid image request refused: %.200v", err)
	}
	request["safety_identifier"] = strings.Repeat("x", 4096)
	err = b.validate(chatRequestSchema, request)
	if err == nil {
		t.Fatal("over-long safety_identifier was accepted")
	}
	if !strings.Contains(err.Error(), "maxLength") {
		t.Fatalf("refusal does not name the length rule: %.300v", err)
	}
	if strings.Contains(err.Error(), image[:200]) {
		t.Fatal("refusal copies the image payload")
	}
	request["safety_identifier"] = strings.Repeat("x", 128)
	if err := b.validate(chatRequestSchema, request); err != nil {
		t.Fatalf("safety_identifier at its limit refused: %.300v", err)
	}
}
