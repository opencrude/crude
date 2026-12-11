package catalog

import (
	_ "embed"
	"encoding/json"
	"slices"
	"sync"
)

// EditorPair is one admitted opening and closing sequence from VS Code data.
type EditorPair struct {
	Open, Close string
	NotIn       []string
}

// PairProfile holds automatic closing and selection surrounding rules.
type PairProfile struct {
	Source, SHA256, Before string
	Closing, Surrounding   []EditorPair
}

//go:embed editor_pairs.json
var pairProfileData []byte

var pairProfiles = sync.OnceValue(func() map[string]PairProfile {
	var profiles map[string]PairProfile
	if err := json.Unmarshal(pairProfileData, &profiles); err != nil {
		return nil
	}
	return profiles
})

// PairProfile returns detached data for the exact catalog language.
func (l Language) PairProfile() (PairProfile, bool) {
	profile, ok := pairProfiles()[l.ID]
	clone := func(pairs []EditorPair) []EditorPair {
		pairs = slices.Clone(pairs)
		for i := range pairs {
			pairs[i].NotIn = slices.Clone(pairs[i].NotIn)
		}
		return pairs
	}
	profile.Closing, profile.Surrounding = clone(profile.Closing), clone(profile.Surrounding)
	return profile, ok
}
