package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/types/statuscenter"
)

// StartupSnapshot reads current application configuration without opening a
// workspace. Missing configuration is first use; malformed data stays a repair.
func (a *App) StartupSnapshot(ctx context.Context) (coreprotocol.StartupSnapshot, error) {
	var out coreprotocol.StartupSnapshot
	if err := ctx.Err(); err != nil {
		return out, err
	}
	config, err := loadFileConfigFrom(ConfigPath())
	if os.IsNotExist(err) {
		if info, parentErr := os.Stat(filepath.Dir(ConfigPath())); parentErr == nil && !info.IsDir() {
			err = errors.New("configuration parent is not a directory")
		} else if parentErr != nil && !os.IsNotExist(parentErr) {
			err = parentErr
		}
	}
	if err != nil && !os.IsNotExist(err) {
		out.Issues = []statuscenter.OperationIssue{configStartupIssue(ConfigPath(), err)}
		a.configMu.Lock()
		settings := FileConfigToAppSettings(a.fc)
		out.Theme, out.NerdFont = settings.Theme, settings.UI.UseNerdFont
		a.configMu.Unlock()
		return out, nil
	}
	settings := FileConfigToAppSettings(config)
	out.Theme, out.NerdFont, out.Onboarding = settings.Theme, settings.UI.UseNerdFont, settings.Onboarding
	if out.Onboarding.IntroductionCompleted || len(config.Accounts) > 0 {
		return out, nil
	}
	used, err := hasSavedWorkspace(ctx, filepath.Join(DataDir(a.home), "workspaces"))
	if err != nil {
		out.Issues = append(out.Issues, statuscenter.OperationIssue{Title: "Profile state is not available", Summary: "Crude could not read saved workspace state.", Detail: err.Error()})
		return out, nil
	}
	out.ShowIntroduction = !used
	return out, nil
}

// hasSavedWorkspace stops at the first directory. It never opens databases or
// traverses project trees just to decide whether an introduction is necessary.
func hasSavedWorkspace(ctx context.Context, root string) (bool, error) {
	f, err := os.Open(root)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		entries, err := f.ReadDir(64)
		for _, entry := range entries {
			if entry.IsDir() {
				return true, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// SaveStartup saves introduction and reminder choices only.
func (a *App) SaveStartup(ctx context.Context, edits []setting.Edit) (setting.Onboarding, error) {
	if err := ctx.Err(); err != nil {
		return setting.Onboarding{}, err
	}
	for _, edit := range edits {
		if len(edit.Path) != 2 || edit.Path[0] != "onboarding" {
			return setting.Onboarding{}, errors.New("startup can save only introduction and reminder choices")
		}
	}
	if err := setting.ValidateEdits(setting.App{}, edits); err != nil {
		return setting.Onboarding{}, err
	}
	settings, err := a.commitCorePreferences(edits)
	return settings.Onboarding, err
}

// ReadStartupSettings reads the app settings that are needed before the core starts.
func (a *App) ReadStartupSettings(ctx context.Context) (setting.App, error) {
	if err := ctx.Err(); err != nil {
		return setting.App{}, err
	}
	config, err := loadFileConfigFrom(ConfigPath())
	if os.IsNotExist(err) {
		return setting.App{}, nil
	}
	if err != nil {
		return setting.App{}, err
	}
	return FileConfigToAppSettings(config), nil
}
