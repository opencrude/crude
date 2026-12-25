package syntax

import (
	_ "embed"
	"encoding/json"
	"errors"
	"sync"

	"crude/types/syntaxdata"
)

//go:embed tag_profiles.json
var tagProfileData []byte

type tagProfile struct {
	Start, End, Element string
	Names, Void         []string
	Fold                bool
}

var tagProfiles = sync.OnceValues(func() (map[syntaxdata.LanguageID]tagProfile, error) {
	var data struct {
		Source   string
		Profiles map[syntaxdata.LanguageID]tagProfile
	}
	if err := json.Unmarshal(tagProfileData, &data); err != nil {
		return nil, err
	}
	for _, rule := range data.Profiles {
		if rule.Start == "" || rule.End == "" || rule.Element == "" || len(rule.Names) == 0 {
			return nil, errors.New("invalid tag profile")
		}
	}
	return data.Profiles, nil
})

// TagRange is a detached, half-open range in the exact source revision.
type TagRange struct{ Start, End int }
