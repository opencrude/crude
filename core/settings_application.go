package core

import (
	"context"
	"crude/types/usertext"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	captypes "crude/types/capability"
	"crude/types/setting"
)

// prepareApplicationSettings retains private committed snapshots only in this
// closure. Responses never transport credentials or authorize publication.
func (a *actor) prepareApplicationSettings(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, func(coreprotocol.Response), bool) {
	bad := func(code string, err error) (func(context.Context) coreprotocol.Response, func(coreprotocol.Response), bool) {
		return func(context.Context) coreprotocol.Response { return rpccall.FaultOf(request, code, err) }, nil, true
	}
	var operation func(context.Context) (setting.App, coreprotocol.Value, error)
	var publishApp bool
	var capabilityFailure func(error) string
	switch request.Method {
	case coreprotocol.AccountChange:
		var in coreprotocol.AccountChangeRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		before, exists := a.ws.AllAccounts()[in.ID]
		if in.ID == "" {
			return bad("invalid_request", errors.New("account identity is required"))
		}
		if in.BeforeRevision != "" && (!exists || in.BeforeRevision != entityRevision(before)) {
			return bad("stale_revision", setting.ErrAccountChanged)
		}
		if (in.After == nil || in.ForgetCompaction) && !exists {
			return bad("account_changed", usertext.InputError("The account changed. Review it and try again."))
		}
		change := setting.AccountChange{ID: in.ID, ProviderID: before.ProviderID, RemovalPreview: in.RemovalPreview, ForgetCompaction: in.ForgetCompaction}
		change.RequireMatch = in.BeforeRevision != ""
		if exists {
			copy := provider.CloneAccount(before)
			change.Before = &copy
		}
		if in.After != nil {
			if in.After.ID != in.ID {
				return bad("invalid_request", errors.New("account identity differs"))
			}
			after, err := resolveAccount(*in.After, before)
			if err != nil {
				return bad("invalid_request", err)
			}
			change.After = &after
			change.ProviderID = after.ProviderID
			if exists && !reflect.DeepEqual(before.Connection.OpenRouter, after.Connection.OpenRouter) && !change.RequireMatch {
				return bad("stale_revision", setting.ErrAccountChanged)
			}
			if change.DisconnectsChatGPT() && in.BeforeRevision != entityRevision(before) {
				return bad("account_changed", usertext.InputError("The sign-in changed. Open the account again."))
			}
		}
		commit := a.ws.OnAppAccountCommit
		if commit == nil {
			return bad("settings_unavailable", errors.New("application account persistence unavailable"))
		}
		operation = func(ctx context.Context) (setting.App, coreprotocol.Value, error) {
			s, err := commit(change)
			if change.After == nil {
				return s, wire(coreprotocol.AccountView{ID: in.ID}), err
			}
			return s, wire(publicAccount(s.Accounts[in.ID])), err
		}
		publishApp = true
	case coreprotocol.ApplicationPreferencesSave:
		var in coreprotocol.ApplicationPreferencesRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		before := a.ws.AppDefaults()
		if err := setting.ValidateEdits(setting.App{}, in.Edits); err != nil {
			return bad("invalid_request", err)
		}
		if err := setting.ValidateAnalysisEdits(setting.ScopeApplication, in.Edits); err != nil {
			return bad("invalid_request", err)
		}
		if err := setting.ValidatePredictionEdits(setting.ScopeApplication, in.Edits); err != nil {
			return bad("invalid_request", err)
		}
		for _, edit := range in.Edits {
			if len(edit.Path) == 0 || edit.Path[0] == "accounts" || edit.Path[0] == "capabilities" && (len(edit.Path) < 2 || edit.Path[1] != "acquisition") {
				return bad("invalid_request", errors.New("accounts and capabilities require entity operations"))
			}
		}
		// Secrets never enter the ordinary projection. Keep leaves the stored
		// proxy untouched, even if another preference form was opened earlier.
		privateEdits := slices.Clone(in.Edits)
		privateEdits = slices.DeleteFunc(privateEdits, func(e setting.Edit) bool { return slices.Equal(e.Path, []string{"network", "proxy_url"}) })
		proxy, err := resolveSecret(in.ProxyURL, before.Network.ProxyURL)
		if err != nil {
			return bad("invalid_request", err)
		}
		if proxy, err = setting.RestoreProxyPassword(proxy, before.Network.ProxyURL); err != nil {
			return bad("invalid_request", err)
		}
		if !in.ProxyURL.Keep {
			raw, _ := json.Marshal(proxy)
			privateEdits = append(privateEdits, setting.Edit{Path: []string{"network", "proxy_url"}, After: raw})
		}
		commit := a.ws.OnAppPreferencesCommit
		if commit == nil {
			return bad("settings_unavailable", errors.New("application persistence unavailable"))
		}
		operation = func(ctx context.Context) (setting.App, coreprotocol.Value, error) {
			s, err := commit(privateEdits)
			return s, wire(coreprotocol.ApplicationPreferencesResult{Value: publicApp(s), Revision: entityRevision(s)}), err
		}
		publishApp = true
	case coreprotocol.CapabilitySnapshot, coreprotocol.CapabilityAcquisitionPreview, coreprotocol.CapabilityAction:
		appBefore := a.ws.AppDefaults()
		appCommit := a.ws.OnAppPreferencesCommit
		var in coreprotocol.CapabilityActionRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		overlayCommit := a.ws.PrepareCapabilityOverlayCommit(in.Action)
		effectiveBefore := a.ws.LoadAppSettings()
		capabilityFailure = func(err error) string {
			return publicCapabilityFailure(err, effectiveBefore, in.Action)
		}
		secretBefore := effectiveBefore.Capabilities
		if in.Action.Scope == captypes.ScopeApplication {
			secretBefore = appBefore.Capabilities
		}
		if in.Action.Operation == "save-connection" || in.Action.Operation == "test" {
			if err := resolveConnectionSecrets(&in, secretBefore); err != nil {
				return bad("invalid_request", err)
			}
		}
		if in.Action.Operation == "save-source" {
			if in.Action.Source == nil || in.Action.Source.ID != in.Action.ID {
				return bad("invalid_request", errors.New("source identity differs"))
			}
			location, err := resolveSecret(in.SourceLocation, secretBefore.Sources[in.Action.ID].Location)
			if err != nil {
				return bad("invalid_request", err)
			}
			in.Action.Source.Location = location
		}

		prepared, err := a.ws.PrepareCapabilities(func(ctx context.Context, before, after setting.App, scope captypes.Scope) (setting.App, error) {
			if scope == captypes.ScopeApplication {
				if appCommit == nil {
					return setting.App{}, errors.New("application persistence unavailable")
				}
				return appCommit(setting.Edits(before, after))
			}
			return overlayCommit(ctx, before, after, scope)
		})
		if err != nil {
			return bad("capability_unavailable", err)
		}
		publishApp = in.Action.Scope == captypes.ScopeApplication
		switch request.Method {
		case coreprotocol.CapabilitySnapshot:
			operation = func(ctx context.Context) (setting.App, coreprotocol.Value, error) {
				s, e := prepared.Snapshot(ctx)
				return setting.App{}, wire(publicCapabilityResult(s, nil, "")), e
			}
		case coreprotocol.CapabilityAcquisitionPreview:
			operation = func(ctx context.Context) (setting.App, coreprotocol.Value, error) {
				p, e := prepared.Preview(ctx, in.Action)
				return setting.App{}, wire(coreprotocol.CapabilityPreviewResult{Preview: publicCapabilityPreview(p)}), e
			}
		default:
			run := prepared.PrepareAction(in.Action)
			operation = func(ctx context.Context) (setting.App, coreprotocol.Value, error) {
				s, entries, content, published, e := run(ctx)
				return published, wire(publicCapabilityResult(s, entries, content)), e
			}
		}
	case coreprotocol.SkillInput:
		var in coreprotocol.SkillInputRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		run, err := a.ws.PrepareSkillActivation(in.AgentID, in.ID, in.Arguments)
		if err != nil {
			return bad("agent_missing", err)
		}
		operation = func(ctx context.Context) (setting.App, coreprotocol.Value, error) {
			input, e := run(ctx)
			return setting.App{}, wire(coreprotocol.SkillInputResult{Input: input}), e
		}
	default:
		return nil, nil, false
	}
	var mu sync.Mutex
	var once sync.Once
	var out coreprotocol.Response
	var retained setting.App
	run := func(ctx context.Context) coreprotocol.Response {
		mu.Lock()
		defer mu.Unlock()
		once.Do(func() {
			if ctx.Err() != nil {
				out = rpccall.Fault(request, "cancelled", "settings operation cancelled")
				return
			}
			var value coreprotocol.Value
			var err error
			retained, value, err = operation(ctx)
			if err != nil {
				if errors.Is(err, setting.ErrAccountChanged) {
					out = rpccall.FaultOf(request, "stale_revision", err)
				} else if capabilityFailure != nil {
					out = rpccall.FaultOf(request, "capability_failed", usertext.InputError(capabilityFailure(err)))
				} else {
					out = rpccall.FaultOf(request, "settings_failed", err)
				}
				return
			}
			out = rpccall.RespondValue(request, value)
		})
		return out
	}
	apply := func(result coreprotocol.Response) {
		mu.Lock()
		defer mu.Unlock()
		if result.Error != nil || out.Error != nil || len(out.Payload) == 0 {
			return
		}
		// Preview, discovery and runtime observation do not commit preferences.
		// Publishing their zero return used to reset application defaults after a
		// preview, so its exact source could never pass the subsequent approval.
		if reflect.DeepEqual(retained, setting.App{}) {
			return
		}
		if publishApp {
			a.ws.SetAppDefaults(retained)
		} else if request.Method == coreprotocol.CapabilityAction {
			a.ws.SetAppDefaults(a.ws.AppDefaults())
		}
	}
	return run, apply, true
}

func publicCapabilityResult(s captypes.Snapshot, entries []captypes.Entry, content string) coreprotocol.CapabilityResult {
	revision := entityRevision(s.Settings)
	presence := make(map[string]coreprotocol.ConnectionSecretPresence)
	s.Settings = publicCapabilities(s.Settings, presence)
	s.Entries = publicCapabilityEntries(s.Entries)
	entries = publicCapabilityEntries(entries)
	s.Error = ""
	for i := range s.Connections {
		s.Connections[i].Error = ""
		s.Connections[i].Logs = nil
		s.Connections[i].AuthURL = ""
	}
	// Detached connection tests and auth state can contain credential diagnostics.
	// Structured content is restricted to non-secret data reads by the caller.
	return coreprotocol.CapabilityResult{Revision: revision, Snapshot: s, ConnectionSecretFields: presence, Entries: entries, Content: content}
}

func publicCapabilityEntries(entries []captypes.Entry) []captypes.Entry {
	out := append([]captypes.Entry(nil), entries...)
	for i := range out {
		out[i].Reason = ""
		out[i].Repository = publicURL(out[i].Repository)
		out[i].Website = publicURL(out[i].Website)
	}
	return out
}

func publicCapabilityPreview(p captypes.AcquisitionPreview) captypes.AcquisitionPreview {
	p.Source.Location = publicURL(p.Source.Location)
	p.Candidate = publicCapabilityEntries([]captypes.Entry{p.Candidate})[0]
	if p.Existing != nil {
		value := publicCapabilityEntries([]captypes.Entry{*p.Existing})[0]
		p.Existing = &value
	}
	return p
}

func resolveConnectionSecrets(in *coreprotocol.CapabilityActionRequest, before captypes.Settings) error {
	if in.Action.Connection == nil || in.Action.Connection.ID != in.Action.ID {
		return errors.New("connection identity differs")
	}
	value := in.Action.Connection
	if len(value.Environment)+len(value.Headers)+len(value.SecretRefs)+len(value.Args) != 0 || value.CredentialRef != "" {
		return errors.New("use write-only connection secret updates")
	}
	old := before.Connections[in.Action.ID]
	updates := in.ConnectionSecrets
	if updates.CredentialRef.Keep && (value.OAuthClientID != old.OAuthClientID || value.OAuthIssuer != old.OAuthIssuer) {
		return errors.New("OAuth client ID or issuer changed; enter the secret reference again or clear it")
	}
	var err error
	if value.URL, err = resolveSecret(updates.Endpoint, old.URL); err != nil {
		return err
	}
	if value.Args, err = resolveSecret(updates.Args, old.Args); err != nil {
		return err
	}
	if value.Environment, err = updates.Environment.Resolve(old.Environment); err != nil {
		return err
	}
	if value.Headers, err = updates.Headers.Resolve(old.Headers); err != nil {
		return err
	}
	if value.SecretRefs, err = updates.SecretRefs.Resolve(old.SecretRefs); err != nil {
		return err
	}
	if value.CredentialRef, err = resolveSecret(updates.CredentialRef, old.CredentialRef); err != nil {
		return err
	}
	return nil
}
