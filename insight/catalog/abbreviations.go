package catalog

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"sync"
)

// AbbreviationProfile associates a catalog language with an upstream expansion mode.
type AbbreviationProfile struct {
	Type   string   `json:"type"`
	Syntax string   `json:"syntax"`
	Prefer []string `json:"prefer,omitempty"`
}

//go:embed abbreviations.json
var abbreviationData string

var abbreviationProfiles = sync.OnceValue(func() map[string]AbbreviationProfile {
	var profiles map[string]AbbreviationProfile
	decoder := json.NewDecoder(strings.NewReader(abbreviationData))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&profiles); err != nil {
		return nil
	}
	for _, profile := range profiles {
		if profile.Syntax == "" || profile.Type != "markup" && profile.Type != "stylesheet" {
			return nil
		}
	}
	return profiles
})

// AbbreviationProfile returns the embedded editor rule for this exact language.
func (l Language) AbbreviationProfile() (AbbreviationProfile, bool) {
	profile, ok := abbreviationProfiles()[l.ID]
	profile.Prefer = slices.Clone(profile.Prefer)
	return profile, ok
}
