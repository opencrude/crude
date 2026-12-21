package desktop

import (
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
)

// Finder Quick Actions accept files and directories without claiming a UTI
// or replacing another editor. Automator passes each selected path as argv.
const serviceInfo = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>NSServices</key><array><dict>
<key>NSMenuItem</key><dict><key>default</key><string>Open with Crude</string></dict>
<key>NSMessage</key><string>runWorkflowAsService</string>
<key>NSRequiredContext</key><dict><key>NSApplicationIdentifier</key><string>com.apple.finder</string></dict>
<key>NSIconName</key><string>NSActionTemplate</string>
<key>NSSendFileTypes</key><array><string>public.item</string></array>
</dict></array></dict></plist>
`

const serviceWorkflow = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>AMDocumentVersion</key><string>2</string>
<key>actions</key><array><dict><key>action</key><dict>
<key>AMAccepts</key><dict><key>Container</key><string>List</string><key>Optional</key><false/>
<key>Types</key><array><string>com.apple.cocoa.string</string></array></dict>
<key>AMProvides</key><dict><key>Container</key><string>List</string>
<key>Types</key><array><string>com.apple.cocoa.string</string></array></dict>
<key>ActionBundlePath</key><string>/System/Library/Automator/Run Shell Script.action</string>
<key>ActionName</key><string>Run Shell Script</string>
<key>BundleIdentifier</key><string>com.apple.RunShellScript</string>
<key>Class Name</key><string>RunShellScriptAction</string>
<key>ActionParameters</key><dict>
<key>COMMAND_STRING</key><string>%s</string>
<key>inputMethod</key><integer>1</integer>
<key>shell</key><string>/bin/sh</string>
<key>source</key><string></string>
</dict></dict></dict></array>
<key>connectors</key><dict/>
<key>workflowMetaData</key><dict>
<key>applicationBundleID</key><string>com.apple.finder</string>
<key>serviceApplicationBundleID</key><string>com.apple.finder</string>
<key>serviceApplicationPath</key><string>/System/Library/CoreServices/Finder.app</string>
<key>inputTypeIdentifier</key><string>com.apple.Automator.fileSystemObject</string>
<key>outputTypeIdentifier</key><string>com.apple.Automator.nothing</string>
<key>presentationMode</key><integer>15</integer>
<key>processesInput</key><false/>
<key>useAutomaticInputType</key><false/>
<key>serviceInputTypeIdentifier</key><string>com.apple.Automator.fileSystemObject</string>
<key>serviceOutputTypeIdentifier</key><string>com.apple.Automator.nothing</string>
<key>serviceProcessesInput</key><integer>0</integer>
<key>workflowTypeIdentifier</key><string>com.apple.Automator.servicesMenu</string>
</dict></dict></plist>
`

func (i installation) actions(ctx context.Context, state *manifest, _ string) error {
	service := filepath.Join(os.Getenv("HOME"), "Library", "Services", "Open with Crude.workflow")
	dir := filepath.Join(service, "Contents")
	command := "exec " + quoteShell(i.program) + ` --desktop-open "$@"`
	workflow := fmt.Sprintf(serviceWorkflow, html.EscapeString(command))
	changed, err := state.file("workflow", filepath.Join(dir, "document.wflow"), []byte(workflow), 0644, state.Disabled)
	if err != nil {
		return err
	}
	info, err := state.file("service", filepath.Join(dir, "Info.plist"), []byte(serviceInfo), 0644, state.Disabled)
	if state.Disabled && err == nil && (info || changed) {
		// Remove only empty folders; never recursively remove a workflow.
		_ = os.Remove(dir)
		_ = os.Remove(service)
	}
	if changed || info {
		err = errors.Join(err, refresh(ctx, "/System/Library/CoreServices/pbs", "-update"))
	}
	return err
}

func openWindows(ctx context.Context, program, option string, paths, env []string) error {
	// Both the executable and the paths are data, not AppleScript source.
	const script = `on run argv
	set executable to quoted form of (item 1 of argv)
	set optionArg to quoted form of (item 2 of argv)
	set homePath to system attribute "CRUDE_HOME"
	if (item 2 of argv) is "--window-ticket" and homePath is not "" then
		set executable to "/usr/bin/env " & quoted form of ("CRUDE_HOME=" & homePath) & " " & executable
	end if
	tell application "Terminal"
		repeat with n from 3 to count of argv
			do script "exec " & executable & " " & optionArg & " " & quoted form of (item n of argv)
		end repeat
		activate
	end tell
end run`
	args := append([]string{"-e", script, program, option}, paths...)
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", args...)
	cmd.Env = env
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
