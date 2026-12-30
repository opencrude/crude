#!/usr/bin/env python3
"""Exercise the actual Linux installer, intercepting only its HTTPS transport."""

import argparse
import hashlib
import io
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest


ROOT = Path(__file__).resolve().parent.parent
RELEASE_DIR = None
RELEASE_VERSION = None
WINDOW_ASSET = None

WINDOW_VERSION = "1.4.0"
WINDOW_ID = "io.github.opencrude.Crude"
WINDOW_IMAGE = f"Ghostty-{WINDOW_VERSION}-x86_64.AppImage"


class InstallerTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="crude-installer-", dir=os.environ.get("CRUDE_TEMP_DIR"))
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.home = self.root / "home with spaces"
        self.home.mkdir()
        self.fixtures = self.root / "fixtures"
        self.fixtures.mkdir()
        self.bin = self.root / "tools"
        self.bin.mkdir()
        self.log = self.root / "requests"
        # Production URLs, pinned checksums, extraction and installation stay
        # unchanged. No test endpoint or checksum bypass exists in the shipped
        # installer, so this harness only replaces the network client.
        curl = self.bin / "curl"
        curl.write_text("""#!/usr/bin/env python3
import os, pathlib, shutil, sys
a = sys.argv[1:]
assert '--proto' in a and a[a.index('--proto')+1] == '=https'
assert '--proto-redir' in a and a[a.index('--proto-redir')+1] == '=https'
url = a[-1]
assert url.startswith('https://github.com/')
with open(os.environ['REQUEST_LOG'], 'a') as f: f.write(url+'\\n')
if os.environ.get('NETWORK_FAIL'): sys.exit(22)
if '--head' in a:
    print('https://github.com/opencrude/crude/releases/tag/'+os.environ['LATEST'], end='')
    sys.exit(0)
source = pathlib.Path(os.environ['FIXTURES']) / url.rsplit('/', 1)[-1]
if not source.exists(): sys.exit(22)
if '--output' in a: shutil.copyfile(source, a[a.index('--output')+1])
else: sys.stdout.buffer.write(source.read_bytes())
""")
        curl.chmod(0o755)
        self.env = dict(os.environ, HOME=str(self.home), SHELL="/bin/bash", TMPDIR=str(self.root),
                        PATH=str(self.bin) + os.pathsep + os.environ["PATH"],
                        FIXTURES=str(self.fixtures), REQUEST_LOG=str(self.log), LATEST="v0.1.0")
        for name in ("CRUDE_INSTALL_DIR", "ZDOTDIR", "XDG_DATA_HOME", "XDG_CONFIG_HOME"):
            self.env.pop(name, None)
        self.dest = self.home / ".local/bin/crude"
        self.window_root = self.home / ".local/share/crude/window"
        self.window = self.window_root / f"ghostty-{WINDOW_VERSION}"
        self.window_config = self.window_root / "ghostty.conf"
        self.desktop = self.home / f".local/share/applications/{WINDOW_ID}.desktop"

    # ---- Fixtures ----------------------------------------------------------
    def archive(self, version="v0.1.0", reported=None, extra=None, icon=False, rtl_font=False):
        name = f"crude_{version}_linux_amd64.tar.gz"
        with tarfile.open(self.fixtures / name, "w:gz") as archive:
            executable = f"""#!/bin/sh
if [ "$1" = --desktop ]; then
    if [ "$2" = check-window ]; then exit "${{CHECK_WINDOW_STATUS:-0}}"; fi
    printf '%s:%s\\n' "$0" "$2" >> "$HOME/desktop-calls"
    exit 0
fi
printf '%s\\n' 'crude {reported or version} (0123456789abcdef0123456789abcdef01234567; 2026-10-18T00:00:00Z; linux/amd64)'
"""
            members = {"crude": executable, "LICENSE-MIT": "MIT fixture", "LICENSE-APACHE": "Apache fixture",
                       "README.md": "fixture", "licenses/dependency/LICENSE": "dependency fixture"}
            if icon:
                members["crude-icon.png"] = "png fixture"
                members["crude-icon.svg"] = "svg fixture"
                members["crude-icon.ico"] = "ico fixture"
            if rtl_font:
                members["fonts/CrudeRTL-Regular.ttf"] = "rtl font fixture"
                members["fonts/LICENSE-DejaVu"] = "DejaVu license fixture"
                members["fonts/LICENSE-Vazir-Code"] = "Vazir Code license fixture"
            for path, text in members.items():
                data = text.encode()
                member = tarfile.TarInfo(path)
                member.mode = 0o755 if path == "crude" else (0o444 if path.startswith("licenses/") else 0o644)
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
            if extra:
                member = tarfile.TarInfo(extra)
                member.size = 1
                archive.addfile(member, io.BytesIO(b"!"))
        digest = hashlib.sha256((self.fixtures / name).read_bytes()).hexdigest()
        (self.fixtures / "SHA256SUMS").write_text(f"{digest}  {name}\n")
        return name

    def installed_window(self, config_valid=True, fonts=True):
        """A window install that is already present, so no download is needed."""
        gui = self.window / "bin/ghostty"
        gui.parent.mkdir(parents=True)
        gui.write_text("#!/bin/sh\n"
                       f'if [ "$1" = +validate-config ]; then exit {0 if config_valid else 1}; fi\n'
                       'printf "%s\\n" "$@"\n')
        gui.chmod(0o755)
        if not fonts:
            return
        fonts = self.home / ".local/share/fonts/JetBrainsMonoNerdFont"
        fonts.mkdir(parents=True)
        (fonts / "JetBrainsMonoNerdFont-Regular.ttf").write_bytes(b"font")
        (fonts / ".crude-font").write_text("v3.5.1\n")

    def legacy_window(self):
        """The private installation that the Linux updater must retire."""
        legacy = self.window_root / "wezterm-20240203-110809-5046fc22"
        legacy.mkdir(parents=True)
        (self.window_root / "wezterm.lua").write_text("Previous Crude configuration")
        launcher = self.dest.with_name("crude-window")
        launcher.parent.mkdir(parents=True, exist_ok=True)
        launcher.write_text("#!/bin/sh\nprintf 'old launcher\\n'\n")
        launcher.chmod(0o755)
        desktop = self.desktop.with_name("crude.desktop")
        desktop.parent.mkdir(parents=True)
        desktop.write_text(f'[Desktop Entry]\nName=Crude\nStartupWMClass=crude\nExec="{launcher}"\n')
        return legacy, desktop, launcher

    def run_installer(self, *args, success=True, yes=True):
        command = ["bash", str(ROOT / "install.sh")]
        if yes:
            command.append("--yes")
        result = subprocess.run([*command, *args], env=self.env, text=True, capture_output=True, timeout=60)
        if success:
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertFalse(list(self.dest.parent.glob(".crude-install*")))
        self.assertFalse(list(self.root.glob("crude-install.*")))
        self.assertFalse(list(self.window_root.glob(".install.*")))
        return result

    def run_in_pty(self, answers, *args, command=None):
        """Run the installer in a terminal, answering each question in order.

        The terminal is the controlling terminal, as in a real login, so
        /dev/tty reaches it even when the installer's input is a pipe.
        """
        import fcntl
        import pty
        import select
        import termios
        master, slave = pty.openpty()
        process = subprocess.Popen(command or ["bash", str(ROOT / "install.sh"), *args], env=self.env,
                                   stdin=slave, stdout=slave, stderr=slave, close_fds=True,
                                   start_new_session=True, preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0))
        os.close(slave)
        output, pending, answered = b"", list(answers), 0
        try:
            while True:
                ready, _, _ = select.select([master], [], [], 20)
                if not ready:
                    break
                try:
                    chunk = os.read(master, 4096)
                except OSError:
                    break
                if not chunk:
                    break
                output += chunk
                # Every prompt prints "  ? " and ends with "? [..] ", so two hits
                # mark one question.
                prompts = output.count(b"? ") // 2
                if prompts > answered:
                    if answered >= len(pending):
                        break
                    os.write(master, pending[answered].encode() + b"\n")
                    answered += 1
        finally:
            try:
                process.wait(timeout=20)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            os.close(master)
        return process.returncode, output.decode(errors="replace")

    def assert_no_window(self):
        self.assertFalse((self.home / ".local/bin/crude-window").exists())
        self.assertFalse(self.desktop.exists())

    # ---- Consent and reporting --------------------------------------------
    def test_consent_and_quiet_reporting(self):
        # Without a terminal there is nobody to ask: the install shows the
        # warning and continues; --yes is never required.
        self.archive()
        result = subprocess.run(["bash", str(ROOT / "install.sh"), "--no-gui"], env=self.env, input="", text=True,
                                capture_output=True, timeout=60)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("active development", result.stdout + result.stderr)
        self.assertNotIn("--yes", result.stderr)

        self.archive()
        installed = self.run_installer("--no-gui")
        self.assertIn("Version v0.1.0", installed.stderr)
        self.assertIn("SHA-256 matches", installed.stderr)
        self.assertIn("Next: open a new terminal, then run: crude", installed.stderr)
        self.assertNotIn("beta-testing", installed.stderr)
        self.assertNotIn("WARNING:", installed.stderr)
        self.assertNotIn("SETUP WARNING", installed.stderr)
        self.assertTrue((self.dest.parent / ".crude-licenses").is_dir())

    def test_path_is_added_once_and_updates_replace_only_the_program(self):
        (self.home / ".bashrc").write_text("# keep my shell settings\n")
        (self.home / ".crude").mkdir()
        (self.home / ".crude/config.json").write_text("do not touch")
        self.archive()
        self.run_installer("--no-gui")
        before = (self.home / ".bashrc").read_text()
        self.assertIn("# keep my shell settings", before)
        self.assertIn("export PATH=", before)
        self.assertEqual(before.count("export PATH="), 1)
        self.run_installer("--no-gui")
        self.assertEqual((self.home / ".bashrc").read_text(), before)
        self.archive("v0.2.0")
        self.env["LATEST"] = "v0.2.0"
        self.run_installer("--no-gui")
        self.assertIn("v0.2.0", subprocess.check_output([str(self.dest), "--version"], text=True))
        self.assertEqual((self.home / ".crude/config.json").read_text(), "do not touch")

    # ---- Refusals ---------------------------------------------------------
    def test_damaged_archives_change_nothing(self):
        self.archive("v0.1.0", extra="tool")
        result = self.run_installer("--no-gui", success=False)
        self.assertIn("unexpected file", result.stderr)
        self.assertFalse(self.dest.exists())

        self.archive("v0.1.0", reported="v9.9.9")
        result = self.run_installer("--no-gui", success=False)
        self.assertIn("not v0.1.0", result.stderr)
        self.assertFalse(self.dest.exists())

        name = self.archive()
        (self.fixtures / "SHA256SUMS").write_text(f"{'0' * 64}  {name}\n")
        result = self.run_installer("--no-gui", success=False)
        self.assertIn("does not match its checksum", result.stderr)
        self.assertFalse(self.dest.exists())

        self.env["NETWORK_FAIL"] = "1"
        result = self.run_installer("--no-gui", success=False)
        self.assertIn("Could not read the latest release for 'opencrude/crude'.", result.stderr)
        self.assertIn("Check its Releases page on GitHub.", result.stderr)
        self.assertFalse(self.dest.exists())

    # ---- A running Crude --------------------------------------------------
    def start_running_crude(self):
        """The installed path itself is busy, which is what an update faces."""
        busy = f"cp /bin/sleep {shlex.quote(str(self.dest))} && exec {shlex.quote(str(self.dest))} 120 &"
        subprocess.run(["sh", "-c", busy], check=True, timeout=15)
        for _ in range(100):
            for entry in Path("/proc").iterdir():
                if not entry.name.isdigit():
                    continue
                try:
                    if os.readlink(entry / "exe") == str(self.dest):
                        return int(entry.name)
                except OSError:
                    continue
            subprocess.run(["sleep", "0.1"], check=True)
        self.fail("the busy program did not start")

    def alive(self, pid):
        return Path(f"/proc/{pid}").exists()

    def test_a_running_crude_is_never_stopped_without_an_answer(self):
        self.archive()
        self.run_installer("--no-gui")
        pid = self.start_running_crude()
        try:
            result = self.run_installer("--no-gui", success=False)
            self.assertIn("Crude is still running", result.stderr)
            self.assertIn("--stop", result.stderr)
            self.assertTrue(self.alive(pid), "a refusal must not stop the running program")

            kept = self.run_installer("--no-gui", "--no-stop")
            self.assertIn("stays open", kept.stderr)
            self.assertTrue(self.alive(pid))

            stopped = self.run_installer("--no-gui", "--stop")
            self.assertIn("Crude is closed", stopped.stderr)
            self.assertFalse(self.alive(pid))
        finally:
            if self.alive(pid):
                os.kill(pid, 9)

    def test_a_refused_stop_leaves_the_old_program_in_place(self):
        self.archive()
        self.run_installer("--no-gui")
        pid = self.start_running_crude()
        before = self.dest.read_bytes()
        try:
            self.archive("v0.2.0")
            self.env["LATEST"] = "v0.2.0"
            result = self.run_installer("--no-gui", success=False)
            self.assertIn("Crude is still running", result.stderr)
            self.assertTrue(self.alive(pid))
            self.assertEqual(self.dest.read_bytes(), before, "a refused update must not replace the program")
            self.assertEqual(len(list((self.dest.parent / ".crude-licenses").iterdir())), 1,
                             "a refused update must not publish the new notices")
        finally:
            if self.alive(pid):
                os.kill(pid, 9)

    # ---- The desktop window -----------------------------------------------
    def test_window_starts_crude_and_appears_in_the_menu(self):
        self.archive(icon=True, rtl_font=True)
        self.installed_window()
        self.run_installer("--gui")
        launcher = self.home / ".local/bin/crude-window"
        selected = str(self.home / "--a file; $HOME ' سلام.txt")
        subprocess.check_call([str(launcher), "--", selected], env=self.env)
        # The window's own messages go to Crude's log folder, not to a lost
        # standard error. The terminal gets a private font cache; Crude keeps
        # the user's cache setting.
        log = (self.home / ".crude/logs/window.log").read_text()
        argv = [line for line in log.splitlines() if not line.endswith(" window start")]
        self.assertEqual(argv, ["--config-default-files=false", f"--config-file={self.window_config}",
                                "--gtk-single-instance=false", f"--class={WINDOW_ID}", "-e",
                                "env", "-u", "XDG_CACHE_HOME", "CRUDE_LAUNCHER=window", str(self.dest), "--", selected])
        config = self.window_config.read_text()
        for required in ("font-family = JetBrainsMono NF", "font-family = Crude RTL",
                         "U+FE70-U+FEFC=Crude RTL", "U+10C000-U+10C2E4=Crude RTL", "U+10D000-U+10D0FF=Crude RTL",
                         "font-feature = -rlig",
                         "window-theme = system", "window-decoration = server", "maximize = true", "keybind = clear",
                         "mouse-shift-capture = always", "gtk-horizontal-tab-scroll = false",
                         "keybind = ctrl+equal=increase_font_size:1",
                         "keybind = ctrl+minus=decrease_font_size:1",
                         "keybind = ctrl+zero=reset_font_size",
                         "keybind = ctrl+shift+equal=increase_font_size:1",
                         "keybind = ctrl+shift+minus=decrease_font_size:1"):
            self.assertIn(required, config, f"the window configuration needs '{required}'")
        desktop = self.desktop.read_text()
        self.assertIn(f'Exec=/bin/bash "{launcher}" %f', desktop)
        self.assertIn(f"StartupWMClass={WINDOW_ID}", desktop)
        self.assertIn(f"Icon={self.home}/.local/share/crude/icons/crude.png", desktop)
        self.assertEqual((self.home / ".local/share/crude/icons/crude.png").read_text(), "png fixture")
        self.assertEqual((self.home / "desktop-calls").read_text(), f"{self.dest}:sync-window\n")

    def test_window_retries_a_stale_font_cache_and_logs_a_failure(self):
        """A stale shared font cache closed the Linux window at once (FontconfigNoMatch).

        The launcher gives the window's terminal its own cache, builds it again
        once after that error, and keeps the terminal's messages in window.log.
        """
        self.archive(rtl_font=True)
        self.installed_window()
        self.run_installer("--gui")
        gui = self.window / "bin/ghostty"
        cache = self.window_root / "cache"
        gui.write_text("#!/bin/sh\n"
                       'if [ -e "$XDG_CACHE_HOME/fontconfig/stale" ]; then\n'
                       '  echo "warning(gtk_ghostty_surface): failed to initialize surface err=error.FontconfigNoMatch" >&2\n'
                       "  exit 0\nfi\n"
                       'echo "cache=$XDG_CACHE_HOME"\n')
        (cache / "fontconfig").mkdir(parents=True, exist_ok=True)
        (cache / "fontconfig/stale").write_text("stale")
        launcher = self.home / ".local/bin/crude-window"
        subprocess.check_call([str(launcher)], env=self.env)
        log = (self.home / ".crude/logs/window.log").read_text()
        self.assertEqual(log.count(" window start"), 2, "one retry after the font error")
        self.assertIn("FontconfigNoMatch", log, "the first failure stays in the log")
        self.assertIn(f"cache={cache}", log, "the window terminal uses its private cache")
        self.assertFalse((cache / "fontconfig").exists(), "the stale cache is built again")
        self.assertNotIn("window failed", log, "the retry opened the window")

        gui.write_text("#!/bin/sh\necho 'warning(gtk_ghostty_surface): failed to initialize surface err=error.SurfaceError' >&2\n")
        failed = subprocess.run([str(launcher)], env=self.env, capture_output=True)
        self.assertEqual(failed.returncode, 1, "a window with no surface must not report a successful start")
        log = (self.home / ".crude/logs/window.log").read_text()
        self.assertIn("window failed", log, "a window that does not open leaves its reason in the log")

    def test_window_uses_its_own_font_when_font_discovery_fails(self):
        self.archive(rtl_font=True)
        self.installed_window()
        gui = self.window / "bin/ghostty"
        gui.write_text("#!/bin/sh\n"
                       'if [ "$1" = +list-fonts ]; then echo "error: FontconfigNoMatch" >&2; exit 1; fi\n'
                       'printf "%s\\n" "$@"\n')
        result = self.run_installer("--gui")
        self.assertIn("the window cannot read the installed fonts", result.stderr)
        self.assertIn("FontconfigNoMatch", (self.home / ".crude/logs/window.log").read_text())
        config = self.window_config.read_text()
        self.assertNotIn("font-family", config, "a family the terminal cannot find would close the window")
        self.assertNotIn("font-codepoint-map", config)
        self.assertTrue((self.home / ".local/bin/crude-window").is_file(), "the window still installs")

    def test_window_names_only_fonts_it_provides(self):
        self.archive()
        self.installed_window(fonts=False)
        fc_list = self.bin / "fc-list"
        fc_list.write_text("#!/bin/sh\nexit 1\n")
        fc_list.chmod(0o755)
        result = self.run_installer("--gui")
        self.assertIn("the font for the window is missing", result.stderr)
        self.assertTrue(self.window_config.is_file(), "a missing font must not stop the window install")
        config = self.window_config.read_text()
        self.assertNotIn("font-family", config, "the window must not name a family it does not install")
        self.assertNotIn("font-codepoint-map", config, "the right-to-left map needs the Crude RTL family")
        for required in ("keybind = ctrl+minus=decrease_font_size:1",
                         "keybind = ctrl+equal=increase_font_size:1",
                         "keybind = ctrl+zero=reset_font_size"):
            self.assertIn(required, config, "font zoom stays available without the window font")
        self.assertTrue((self.home / ".local/bin/crude-window").is_file())

    def test_window_skips_without_gui_or_when_it_cannot_start(self):
        self.archive()
        self.run_installer("--no-gui")
        self.assert_no_window()
        self.installed_window(config_valid=False)
        broken = self.run_installer("--gui")
        self.assertIn("cannot load the window configuration", broken.stderr)
        self.assert_no_window()

    def test_the_window_is_one_short_question(self):
        self.archive()
        self.installed_window()
        self.env["DISPLAY"] = ":0"
        code, output = self.run_in_pty(["y", "y"], "--no-path")
        self.assertEqual(code, 0, output)
        self.assertIn("Do you want the GUI version as well? [Y/n]", output)
        # A broken colour escape would show as a literal bracket code.
        self.assertNotIn("\x1b[\u2713", output.replace("\x1b[32m", ""))
        self.assertTrue((self.home / ".local/bin/crude-window").exists(), "a yes answer adds the window")
        for discouraged in ("noob", "fallback", "beginner", "not a developer", "simple users"):
            self.assertNotIn(discouraged, output.lower())

        decline = self.root / "declined"
        decline.mkdir()
        self.env["HOME"] = str(decline)
        code, output = self.run_in_pty(["y", "n"], "--no-path")
        self.assertEqual(code, 0, output)
        self.assertFalse((decline / ".local/bin/crude-window").exists(), "a no answer adds nothing")

    def test_an_installed_window_is_updated_without_asking(self):
        self.archive()
        self.installed_window()
        old, old_menu, launcher = self.legacy_window()
        user_wezterm = self.home / ".wezterm.lua"
        user_wezterm.write_text("Do not change my terminal")
        self.window_config.write_text("stale configuration\n")
        self.env["DISPLAY"] = ":0"
        code, output = self.run_in_pty(["y"], "--no-path")
        self.assertEqual(code, 0, output)
        self.assertNotIn("Do you want the GUI version", output)
        self.assertNotIn("wezterm", output.lower())
        self.assertIn("gtk-horizontal-tab-scroll = false", self.window_config.read_text())
        for path in (old, old_menu, self.window_root / "wezterm.lua"):
            self.assertFalse(path.exists(), f"the update must remove {path}")
        self.assertTrue(self.desktop.exists())
        self.assertTrue(self.window.is_dir())
        self.assertIn("--gtk-single-instance=false", launcher.read_text())
        self.assertEqual(user_wezterm.read_text(), "Do not change my terminal")
        self.run_installer()
        self.assertNotIn(WINDOW_IMAGE, self.log.read_text(), "reuse the installed pin")

    def test_updates_keep_no_old_notices_or_window_terminals(self):
        self.archive()
        self.installed_window()
        old_terminal = self.window_root / "ghostty-1.3.0"
        (old_terminal / "bin").mkdir(parents=True)
        self.run_installer("--gui")
        self.assertFalse(old_terminal.exists(), "an unused older window terminal is removed")
        self.assertTrue(self.window.is_dir(), "the pinned terminal stays")
        self.archive(version="v0.2.0")
        self.env["LATEST"] = "v0.2.0"
        self.run_installer()
        notices = sorted(p.name for p in (self.dest.parent / ".crude-licenses").iterdir())
        self.assertEqual(len(notices), 1, notices)
        self.assertTrue(notices[0].startswith("v0.2.0-"), notices)

    def test_release_files_from_a_folder_need_no_download(self):
        """Crude's automatic update downloads and checks the files itself."""
        self.archive(version="v0.3.0")
        self.env["NETWORK_FAIL"] = "1"
        self.run_installer("--no-gui", "--version", "v0.3.0", "--from", str(self.fixtures))
        self.assertEqual((self.home / "desktop-calls").read_text(), f"{self.dest}:sync\n")
        self.assertIn("v0.3.0", subprocess.check_output([str(self.dest)], env=self.env, text=True))
        self.assertFalse(self.log.exists() and self.log.read_text().strip(), "no download was attempted")
        missing = self.run_installer("--no-gui", "--version", "v0.4.0", "--from", str(self.fixtures), success=False)
        self.assertIn("has no crude_v0.4.0_linux_amd64.tar.gz", missing.stderr)
        no_version = self.run_installer("--no-gui", "--from", str(self.fixtures), success=False)
        self.assertIn("--from needs --version", no_version.stderr)

    def test_failed_migration_keeps_the_old_window(self):
        self.archive()
        old, old_menu, launcher = self.legacy_window()
        result = self.run_installer()
        self.assertIn("cannot download the window", result.stderr)
        self.assertTrue(old.is_dir())
        self.assertTrue(old_menu.is_file())
        self.assertTrue((self.window_root / "wezterm.lua").is_file())
        self.assertEqual(subprocess.check_output([str(launcher)], text=True), "old launcher\n")
        self.assertFalse(self.desktop.exists())
        self.assertTrue(self.dest.exists())

    def test_a_window_kept_by_no_gui_is_not_left_silently_stale(self):
        self.archive()
        self.installed_window()
        self.run_installer("--gui")
        self.window_config.write_text("stale configuration\n")
        result = self.run_installer("--no-gui")
        self.assertIn("not updated", result.stderr)
        self.assertEqual(self.window_config.read_text(), "stale configuration\n")
        self.assertTrue((self.home / ".local/bin/crude-window").exists())

    def test_a_window_that_cannot_write_its_configuration_reports_it(self):
        self.archive()
        self.installed_window()
        self.run_installer("--gui")
        config = self.window_config
        config.write_text("previous configuration\n")
        # Fail only the rename of the configuration, so the rest of the install
        # is a real success and the window step is the one that fails.
        mv = self.bin / "mv"
        mv.write_text("#!/bin/sh\nfor last; do :; done\n"
                      f'case "$last" in {shlex.quote(str(config))}) echo "read-only file system" >&2; exit 1 ;; esac\n'
                      'exec /bin/mv "$@"\n')
        mv.chmod(0o755)
        result = self.run_installer("--gui")
        self.assertIn("cannot write the window configuration", result.stderr)
        self.assertIn("the window is not up to date", result.stderr)
        self.assertEqual(config.read_text(), "previous configuration\n",
                         "a failed write must keep the configuration that worked")
        self.assertTrue((self.home / ".local/bin/crude").exists(), "the program install must stand")
        self.assertTrue((self.home / ".local/bin/crude-window").exists(), "the launcher must stand")

    def test_a_customized_window_launcher_survives_an_update(self):
        self.archive()
        self.installed_window()
        self.run_installer("--gui")
        launcher = self.dest.with_name("crude-window")
        launcher.write_text("custom desktop launcher")
        self.env["CHECK_WINDOW_STATUS"] = "1"
        result = self.run_installer("--gui")
        self.assertIn("not up to date", result.stderr)
        self.assertEqual(launcher.read_text(), "custom desktop launcher")
        self.assertTrue((self.home / "desktop-calls").read_text().endswith(f"{self.dest}:sync\n"))

    def test_a_window_without_an_icon_names_no_missing_file(self):
        self.archive()
        self.installed_window()
        self.run_installer("--gui")
        desktop = self.desktop.read_text()
        self.assertNotIn("Icon=", desktop)
        self.assertIn('Exec=/bin/bash "' + str(self.home / ".local/bin/crude-window") + '"', desktop)

    def test_a_window_download_that_fails_a_checksum_installs_no_window(self):
        self.archive()
        window = self.fixtures / WINDOW_IMAGE
        window.write_bytes(b"not the pinned window")
        result = self.run_installer("--gui")
        self.assertIn("does not match its checksum", result.stderr)
        self.assert_no_window()
        self.assertFalse(self.window.exists(), "a failed window download must leave no partial folder")
        self.assertTrue(self.dest.exists(), "the program install must survive a failed window download")

    def test_actual_portable_bundle_installs_without_fuse_and_reuses_the_pin(self):
        if WINDOW_ASSET is None:
            self.skipTest("real portable bundle supplied with --window-image")
        self.archive()
        shutil.copyfile(WINDOW_ASSET, self.fixtures / WINDOW_IMAGE)
        old, old_menu, launcher = self.legacy_window()
        fonts = self.home / ".local/share/fonts/JetBrainsMonoNerdFont"
        fonts.mkdir(parents=True)
        (fonts / "JetBrainsMonoNerdFont-Regular.ttf").write_bytes(b"font")
        (fonts / ".crude-font").write_text("v3.5.1\n")
        self.run_installer("--no-path")
        self.assertTrue(launcher.is_file())
        self.assertTrue(self.desktop.is_file())
        self.assertFalse(old.exists())
        self.assertFalse(old_menu.exists())
        self.assertFalse(self.window.is_symlink(), "retain the extracted tree, not the extraction link")
        gui = self.window / "bin/ghostty"
        version = subprocess.check_output([gui, "--version"], env=self.env, text=True, timeout=10)
        self.assertIn(f"Ghostty {WINDOW_VERSION}", version)
        subprocess.run([gui, "+validate-config", f"--config-file={self.window_config}"],
                       env=self.env, check=True, timeout=10)
        self.run_installer("--no-path")
        self.assertEqual(self.log.read_text().count(WINDOW_IMAGE), 1)

    def test_another_platform_is_refused_with_a_next_step(self):
        uname = self.bin / "uname"
        for system, machine, expected in (("Darwin", "arm64", "no macOS release yet"),
                                          ("Linux", "aarch64", "Only Linux x86-64 is available")):
            uname.write_text(f"#!/bin/sh\ncase \"$1\" in -s) echo {system} ;; -m) echo {machine} ;; esac\n")
            uname.chmod(0o755)
            with self.subTest(system=system):
                result = self.run_installer("--no-gui", success=False)
                self.assertIn(expected, result.stderr)
                self.assertFalse(self.log.exists(), "a refused platform must not use the network")
                self.assertFalse(self.dest.exists())

    def test_explicit_prerelease_and_custom_path(self):
        self.archive("v0.2.0-rc.1")
        destination = self.home / "custom bin"
        self.run_installer("--version", "v0.2.0-rc.1", "--install-dir", str(destination), "--no-path", "--no-gui")
        self.assertTrue((destination / "crude").is_file())
        self.assertFalse((self.home / ".profile").exists())
        self.assertNotIn("releases/latest", self.log.read_text())

    def test_network_or_manifest_failure_preserves_existing_binary(self):
        self.archive()
        self.run_installer("--no-gui")
        before = self.dest.read_bytes()
        self.env["NETWORK_FAIL"] = "1"
        self.run_installer("--no-gui", success=False)
        self.env.pop("NETWORK_FAIL")
        self.archive("v0.2.0")
        self.env["LATEST"] = "v0.2.0"
        checksum = self.fixtures / "SHA256SUMS"
        for value in ["0" * 64 + "  crude_v0.2.0_linux_amd64.tar.gz\n", "", checksum.read_text() * 2]:
            checksum.write_text(value)
            self.run_installer("--no-gui", success=False)
            self.assertEqual(self.dest.read_bytes(), before)

    def test_missing_asset_or_wrong_version(self):
        self.run_installer("--version", "v0.1.0", "--no-gui", success=False)
        self.archive(reported="v9.9.9")
        self.run_installer("--no-gui", success=False)
        self.assertFalse(self.dest.exists())

    def test_archive_traversal_is_rejected(self):
        self.archive(extra="../escaped")
        self.run_installer("--no-gui", success=False)
        self.assertFalse((self.root / "escaped").exists())
        self.assertFalse(self.dest.exists())

    def test_symlinks_are_rejected(self):
        name = self.archive()
        with tarfile.open(self.fixtures / name, "r:gz") as source:
            members = []
            for item in source.getmembers():
                extracted = source.extractfile(item)
                assert extracted is not None, item.name
                members.append((item, extracted.read()))
        with tarfile.open(self.fixtures / name, "w:gz") as target:
            for item, data in members:
                target.addfile(item, io.BytesIO(data))
            link = tarfile.TarInfo("licenses/linked")
            link.type = tarfile.SYMTYPE
            link.linkname = "/tmp"
            target.addfile(link)
        digest = hashlib.sha256((self.fixtures / name).read_bytes()).hexdigest()
        (self.fixtures / "SHA256SUMS").write_text(f"{digest}  {name}\n")
        self.run_installer("--no-gui", success=False)

    def test_validation_precedes_network(self):
        for args in [("--version", "../bad"), ("--version", "v01.2.3"), ("--version", "v1.2.3-beta.01"),
                     ("--repository", "../other"), ("--install-dir", "relative"), ("--unknown",), ("--version",)]:
            with self.subTest(args=args):
                self.run_installer(*args, "--no-gui", success=False)
        self.assertFalse(self.log.exists())

    def test_install_lock_and_final_rename_failure_preserve_existing(self):
        self.archive()
        self.run_installer("--no-gui")
        before = self.dest.read_bytes()
        lock = self.dest.parent / ".crude-install.lock"
        lock.mkdir()
        (lock / "owner").write_text(f"{os.getpid()}\n")
        result = subprocess.run(["bash", str(ROOT / "install.sh"), "--yes"], env=self.env, capture_output=True,
                                text=True, timeout=30)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"another installer (process {os.getpid()}) is running", result.stderr)
        self.assertTrue(lock.exists())
        subprocess.run(["rm", "-rf", str(lock)], check=True)
        stale = self.dest.parent / ".crude-install.lock"
        stale.mkdir()
        (stale / "owner").write_text("999999\n")
        self.run_installer("--no-gui")
        self.assertFalse(stale.exists(), "a lock from a stopped installer must not block the update")
        mv = self.bin / "mv"
        mv.write_text("#!/bin/sh\nexit 1\n")
        mv.chmod(0o755)
        self.run_installer("--no-gui", success=False)
        self.assertEqual(self.dest.read_bytes(), before)

    # ---- The website command ----------------------------------------------
    # curl -fsSL https://opencrude.github.io/linux.sh | sh runs site/linux.sh,
    # which runs the installer of the latest release. Only curl is replaced.
    SITE_COMMAND = ROOT / "site/linux.sh"
    LATEST_INSTALLER = "https://github.com/opencrude/crude/releases/latest/download/install.sh"

    def publish_installer(self):
        shutil.copyfile(ROOT / "install.sh", self.fixtures / "install.sh")

    def run_site_command(self, *args):
        """Run the website command with no terminal at all, as in a container."""
        with self.SITE_COMMAND.open("rb") as script:
            return subprocess.run(["sh", "-s", "--", *args], env=self.env, stdin=script,
                                  capture_output=True, timeout=60, start_new_session=True)

    def test_site_command_asks_at_the_terminal_when_piped(self):
        self.archive()
        self.publish_installer()
        piped = f"cat {shlex.quote(str(self.SITE_COMMAND))} | sh -s -- --no-gui"
        code, output = self.run_in_pty(["y"], command=["sh", "-c", piped])
        self.assertEqual(code, 0, output)
        self.assertIn("Install anyway? [y/N]", output, "a piped install must still ask at the terminal")
        self.assertIn("Crude v0.1.0 is ready.", output)
        self.assertTrue(self.dest.exists())
        self.assertEqual(self.log.read_text().splitlines()[0], self.LATEST_INSTALLER)

        refused = self.root / "refused"
        refused.mkdir()
        self.env["HOME"] = str(refused)
        code, output = self.run_in_pty(["n"], command=["sh", "-c", piped])
        self.assertNotEqual(code, 0, output)
        self.assertIn("you did not accept the warning", output)
        self.assertFalse((refused / ".local/bin/crude").exists(), "a refusal installs nothing")

    def test_site_command_without_a_terminal_installs_unattended_with_its_options(self):
        self.archive()
        self.publish_installer()
        self.env["LATEST"] = "v9.9.9"  # the options must select v0.1.0
        result = self.run_site_command("--no-gui", "--version", "v0.1.0")
        output = result.stdout.decode() + result.stderr.decode()
        self.assertEqual(result.returncode, 0, output)
        self.assertIn("active development", output)
        self.assertNotIn("Install anyway?", output, "nobody is there to answer")
        self.assertIn("Crude v0.1.0 is ready.", output)

    def test_site_command_download_failure_changes_nothing(self):
        self.publish_installer()
        self.env["NETWORK_FAIL"] = "1"
        result = self.run_site_command()
        stderr = result.stderr.decode()
        self.assertNotEqual(result.returncode, 0, stderr)
        self.assertIn("Could not download the Crude installer.", stderr)
        self.assertIn("Check your connection to GitHub, then run the install command again.", stderr)
        self.assertFalse(self.dest.exists())

    def test_actual_release_binary_install_and_repeat(self):
        if RELEASE_DIR is None or RELEASE_VERSION is None:
            self.skipTest("real archive supplied only in release smoke")
        version = RELEASE_VERSION
        name = f"crude_{version}_linux_amd64.tar.gz"
        shutil.copyfile(RELEASE_DIR / name, self.fixtures / name)
        shutil.copyfile(RELEASE_DIR / "SHA256SUMS", self.fixtures / "SHA256SUMS")
        self.env["LATEST"] = version
        for _ in range(2):
            self.run_installer("--no-path", "--no-gui")
            result = subprocess.check_output([str(self.dest), "--version"], env=self.env, text=True)
            self.assertTrue(result.startswith(f"crude {version} ("), result)
            data = self.home / ".local/share"
            for name in ("CrudeRTL-Regular.ttf", "CrudeRTL-Bold.ttf", "LICENSE-DejaVu", "LICENSE-Vazir-Code"):
                self.assertEqual((data / "fonts/CrudeRTL" / name).read_bytes(), (ROOT / "assets/fonts" / name).read_bytes())
            self.assertIn('open-selection" %F', (data / f"applications/{WINDOW_ID}.Open.desktop").read_text())
            self.assertIn(str(self.dest), (data / "crude/open-selection").read_text())
        self.assertFalse((self.home / ".crude").exists(), "--version must not open a profile or core")


def main():
    global RELEASE_DIR, RELEASE_VERSION, WINDOW_ASSET
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--release-dir", help="also install a combined release artifact set")
    parser.add_argument("--version", "--release-version", dest="version", help="version of that artifact set")
    parser.add_argument("--window-image", type=Path, help="also exercise the exact pinned Ghostty AppImage")
    parser.add_argument("-v", "--verbose", action="store_true", help="list each test")
    args = parser.parse_args()
    if (args.release_dir is None) != (args.version is None):
        parser.error("--release-dir and --version must be given together")
    RELEASE_DIR = Path(args.release_dir) if args.release_dir else None
    RELEASE_VERSION = args.version
    WINDOW_ASSET = args.window_image
    suite = unittest.defaultTestLoader.loadTestsFromTestCase(InstallerTests)
    return 0 if unittest.TextTestRunner(verbosity=2 if args.verbose else 1).run(suite).wasSuccessful() else 1


if __name__ == "__main__":
    sys.exit(main())
