package capability

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"crude/agent/skills"
	captypes "crude/types/capability"
)

// PreviewAcquisition reports what an install would change and issues a review token.
func (s *Service) PreviewAcquisition(ctx context.Context, id string, scope captypes.Scope, operation string) (captypes.AcquisitionPreview, error) {
	if err := ctx.Err(); err != nil {
		return captypes.AcquisitionPreview{}, err
	}
	if operation != "install" && operation != "update" || scope != captypes.ScopeApplication && scope != captypes.ScopeWorkspace {
		return captypes.AcquisitionPreview{}, errors.New("select an install/update operation and application/workspace scope")
	}
	s.mu.RLock()
	candidate, exists := s.candidates[id]
	settings := captypes.Clone(s.settings)
	s.mu.RUnlock()
	if !exists {
		return captypes.AcquisitionPreview{}, errors.New("refresh Discover and inspect the exact source revision before installing or updating")
	}
	if candidate.Entry.State == "unsupported" {
		return captypes.AcquisitionPreview{}, fmt.Errorf("unsupported catalog entry: %s", candidate.Entry.Reason)
	}
	source, exists := settings.Sources[candidate.Entry.Source]
	if !exists || !source.Trusted || source.Disabled {
		return captypes.AcquisitionPreview{}, errors.New("candidate source is disabled, untrusted or unavailable")
	}
	resolved, err := resolveSkillDirectoryCandidate(s.route.Context(ctx), candidate, settings.Acquisition)
	if err != nil {
		return captypes.AcquisitionPreview{}, err
	}
	if resolved.ArchiveURL != candidate.ArchiveURL || resolved.Entry.Version != candidate.Entry.Version || resolved.Subpath != candidate.Subpath {
		s.mu.Lock()
		if current, currentExists := s.candidates[id]; !currentExists || current.Entry != candidate.Entry ||
			current.Repository != candidate.Repository || current.SkillID != candidate.SkillID || s.settings.Sources[source.ID] != source {
			s.mu.Unlock()
			return captypes.AcquisitionPreview{}, errors.New("the source changed. Search again")
		}
		s.candidates[id] = resolved
		s.mu.Unlock()
		candidate = resolved
	}
	preview := captypes.AcquisitionPreview{ID: id, Kind: candidate.Entry.Kind, Scope: scope, Operation: operation, Candidate: candidate.Entry, Source: source}
	preview.Requirements = append(preview.Requirements, candidate.Requirements...)
	var existing any
	if skill, installed := settings.Skills[id]; installed {
		existing = skill
		preview.Existing = &captypes.Entry{ID: id, Kind: captypes.KindSkill, Name: skill.Name, Source: skill.Source, Version: skill.Version, Digest: skill.Digest, Origin: skill.Scope, Path: skill.Path, Managed: skill.Managed, Installed: true}
	}
	if connection, installed := settings.Connections[id]; installed {
		existing = connection
		preview.Existing = &captypes.Entry{ID: id, Kind: captypes.KindMCP, Name: connection.Name, Source: connection.Source, Version: connection.Version, Origin: connection.Scope, ConnectionID: id, Installed: true}
	}
	if operation == "update" && preview.Existing == nil {
		return captypes.AcquisitionPreview{}, errors.New("update requires an installed binding")
	}
	if candidate.Connection != nil {
		connection, starts := candidate.Connection, "It runs only after you approve it."
		if connection.Transport == "stdio" {
			preview.Requirements = append(preview.Requirements, "It runs "+strings.Join(append([]string{connection.Command}, connection.Args...), " ")+" on this computer with your permissions.")
		} else {
			preview.Requirements = append(preview.Requirements, "It connects to "+connection.URL)
			starts = "It connects when an agent needs it."
		}
		preview.RequestedAccess = []string{"Crude saves the server. " + starts, "Each tool call follows your permission mode. Crude cannot undo what a server changes."}
	} else {
		preview.RequestedAccess = []string{"Agents can read its instructions. Its scripts still follow your permission mode."}
		// Directory review already read the pinned definition. Only local
		// candidates have paths that can be inspected on this host.
		skill := candidate.directorySkill
		if candidate.ArchiveURL == "" && candidate.Entry.Path != "" {
			local, err := skills.Inspect(candidate.Entry.Path)
			if err != nil {
				return captypes.AcquisitionPreview{}, err
			}
			skill = &local
		}
		if skill != nil {
			preview.Requirements = append(preview.Requirements, skill.Compatibility)
			for key, value := range skill.Metadata {
				preview.Requirements = append(preview.Requirements, key+": "+value)
			}
			preview.RequestedAccess = append(preview.RequestedAccess, skill.AllowedTools...)
		} else {
			preview.Requirements = append(preview.Requirements, "Crude checks what the skill needs after the download.")
		}
	}
	preview.Requirements = slices.DeleteFunc(preview.Requirements, func(value string) bool { return value == "" })
	sort.Strings(preview.Requirements)
	encoded, err := json.Marshal(struct {
		Preview   captypes.AcquisitionPreview
		Candidate Candidate
		Existing  any
		Budgets   captypes.AcquisitionSettings
	}{preview, candidate, existing, settings.Acquisition})
	if err != nil {
		return captypes.AcquisitionPreview{}, err
	}
	digest := sha256.Sum256(encoded)
	preview.Token = hex.EncodeToString(digest[:])
	return preview, nil
}

// AcquireReviewed applies a preview only while the candidate still matches its token.
func (s *Service) AcquireReviewed(ctx context.Context, preview captypes.AcquisitionPreview) (captypes.Settings, error) {
	verify := func() error {
		current, err := s.PreviewAcquisition(ctx, preview.ID, preview.Scope, preview.Operation)
		if err != nil {
			return err
		}
		if preview.Token == "" || current.Token != preview.Token {
			return errors.New("capability/source/binding changed after preview; review again")
		}
		return nil
	}
	if err := verify(); err != nil {
		return captypes.Settings{}, err
	}
	acquired, err := s.Acquire(ctx, preview.ID, preview.Scope)
	if err != nil {
		return captypes.Settings{}, err
	}
	if err := verify(); err != nil {
		return captypes.Settings{}, err
	}
	return acquired, nil
}
