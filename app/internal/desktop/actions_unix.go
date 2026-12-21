//go:build !windows && !darwin

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"crude/assets"
)

const entryName = "io.github.opencrude.Crude.Open.desktop"

// The desktop entry has a string escape layer, an argument quoting layer
// and field codes. Only the final, unquoted %F is a field code.
func desktopExec(script string) string {
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`, `%`, `%%`).Replace(script)
	// GIO checks argv[0] before expanding even a literal %%. Use a fixed
	// interpreter and a script file, never a command string or sh -c.
	return `/bin/sh "` + strings.ReplaceAll(quoted, `\`, `\\`) + `" %F`
}

func (i installation) actions(ctx context.Context, state *manifest, _ string) error {
	root := filepath.Dir(i.dir)
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(os.Getenv("HOME"), ".config")
	}
	var result error
	put := func(key, path string, data []byte, mode os.FileMode) bool {
		changed, err := state.file(key, path, data, mode, state.Disabled)
		result = errors.Join(result, err)
		return changed
	}
	openID := strings.TrimSuffix(entryName, filepath.Ext(entryName))
	icon := filepath.Join(root, "icons", "hicolor", "512x512", "apps", openID+".png")
	put("icon", icon, assets.IconPNG, 0644)
	script := []byte("#!/bin/sh\n[ \"$#\" -gt 0 ] || exit 0\nexec " + quoteShell(i.program) + " --desktop-open \"$@\"\n")
	helper := filepath.Join(i.dir, "open-selection")
	if _, err := state.file("helper", helper, script, 0755, state.Disabled); err != nil {
		// Never point a new menu at somebody else's shell script.
		result = errors.Join(result, err)
		if !state.Disabled {
			return result
		}
	}
	command := desktopExec(helper)
	action := "Name=Open with Crude\nIcon=" + openID + "\nExec=" + command + "\n"
	// Do not advertise inode/directory as an application association. On
	// desktops without an explicit default that can replace the file manager.
	application := "[Desktop Entry]\nType=Application\nName=Crude\nNoDisplay=true\nTerminal=false\nIcon=" + openID +
		"\nExec=" + command + "\nMimeType=text/plain;application/x-zerosize;application/json;application/xml;application/javascript;application/x-yaml;\n"
	apps := filepath.Join(root, "applications")
	changed := put("open", filepath.Join(apps, entryName), []byte(application), 0644)
	// Dolphin service menus (including pre-5.85 KDE), and Thunar's Send To
	// directory do not change the default application for any MIME type.
	service := "[Desktop Entry]\nType=Service\nMimeType=all/all;inode/directory;\nX-KDE-Protocols=file\nActions=Crude;\n\n[Desktop Action Crude]\n" + action
	put("dolphin", filepath.Join(root, "kio", "servicemenus", entryName), []byte(service), 0755)
	legacy := strings.Replace(service, "Type=Service\n", "Type=Service\nServiceTypes=KonqPopupMenu/Plugin\n", 1)
	put("dolphin5", filepath.Join(root, "kservices5", "ServiceMenus", entryName), []byte(legacy), 0755)
	put("thunar", filepath.Join(root, "Thunar", "sendto", entryName), []byte("[Desktop Entry]\nType=Application\nTerminal=false\n"+action), 0644)

	// The GNOME file managers provide selected local paths as individual
	// arguments. Their environment lists lose literal newline characters.
	for name, base := range map[string]string{"nautilus": root, "nemo": root, "caja": config} {
		put(name, filepath.Join(base, name, "scripts", "Open with Crude"), script, 0755)
	}
	// PCManFM and PCManFM-Qt read the file-manager actions specification.
	pcman := "[Desktop Entry]\nType=Action\nName=Open with Crude\nIcon=" + openID +
		"\nProfiles=local;\n\n[X-Action-Profile local]\nName=Open with Crude\nSchemes=file;\nExec=" + command + "\n"
	put("pcman", filepath.Join(root, "file-manager", "actions", entryName), []byte(pcman), 0644)
	if changed {
		result = errors.Join(result, refresh(ctx, "update-desktop-database", apps))
	}
	return result
}

// Prefer the installed Crude window, then the desktop's preferred terminal.
// Never pass user paths to sh -c or to a terminal's command-string option.
func terminalCommand(program string) (string, []string, error) {
	window := filepath.Join(filepath.Dir(program), "crude-window")
	if dir, err := desktopDir(); err == nil {
		if data, err := readRegular(filepath.Join(dir, "desktop.json")); err == nil {
			var state manifest
			if json.Unmarshal(data, &state) == nil && state.Program == program && state.Files["window"] != "" {
				if script, err := readRegular(window); err == nil && digest(script) == state.Files["window"] && executable(window) {
					return window, nil, nil
				}
			}
		}
	}
	for _, term := range []struct{ name, option string }{
		{"xdg-terminal-exec", "--"}, {"x-terminal-emulator", "-e"},
		{"gnome-terminal", "--"}, {"kgx", "--"}, {"konsole", "-e"},
		{"xfce4-terminal", "-x"}, {"mate-terminal", "-x"}, {"ghostty", "-e"},
		{"kitty", "--"}, {"alacritty", "-e"}, {"wezterm", "start"},
		{"foot", "--"}, {"lxterminal", "-e"}, {"xterm", "-e"},
	} {
		if path, err := exec.LookPath(term.name); err == nil && filepath.IsAbs(path) {
			if term.name == "wezterm" {
				return path, []string{"start", "--", program}, nil
			}
			return path, []string{term.option, program}, nil
		}
	}
	return "", nil, errors.New("install a terminal or run the Crude installer with --gui")
}

func executable(path string) bool {
	_, err := exec.LookPath(path)
	return err == nil
}

func openWindows(ctx context.Context, program, option string, paths, env []string) error {
	terminal, prefix, err := terminalCommand(program)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		cmd := exec.Command(terminal, append(prefix, option, path)...)
		cmd.Env = env
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("open Crude in %s: %w", terminal, err)
		}
		_ = cmd.Process.Release()
	}
	return nil
}
