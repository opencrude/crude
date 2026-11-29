"""Exercise the Linux capture driver's command boundaries without desktop input."""

import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest


DRIVER = Path(__file__).with_name("tuishot.sh")


class CaptureCommandTests(unittest.TestCase):
    def test_import_path_with_spaces_and_failure(self):
        # Run the production function, replacing only its desktop dependencies.
        match = re.search(r"(?ms)^shot\(\) \{.*?^\}", DRIVER.read_text())
        self.assertIsNotNone(match)
        assert match is not None
        function = match.group()
        with tempfile.TemporaryDirectory(dir=os.environ.get("CRUDE_TEMP_DIR")) as tmp:
            root = Path(tmp)
            importer = root / "image tools" / "capture import"
            importer.parent.mkdir()
            importer.write_text(
                '#!/bin/sh\nprintf "%s\\n" "$@" > "$ARGV_LOG"\nexit "$IMPORT_STATUS"\n'
            )
            importer.chmod(0o700)
            env = dict(os.environ, IMPORT=str(importer), WIN_ID="123",
                       OUTDIR=str(root / "output shots"), ARGV_LOG=str(root / "args"))
            script = "assert_running() { :; }\nxdotool() { :; }\nN=0\n" + function + "\nshot boot\n"
            for status in ("0", "7"):
                with self.subTest(status=status):
                    result = subprocess.run(
                        ["bash", "-c", script], env=dict(env, IMPORT_STATUS=status),
                        text=True, capture_output=True, check=False,
                    )
                    target = str(root / "output shots" / "01-boot.png")
                    self.assertEqual((root / "args").read_text().splitlines(),
                                     ["-window", "123", target])
                    if status == "0":
                        self.assertEqual(result.returncode, 0, result.stderr)
                        self.assertEqual(result.stdout.strip(), f"saved {target}")
                    else:
                        self.assertEqual(result.returncode, 1)
                        self.assertIn(f"SHOT FAILED {target}", result.stderr)
                        self.assertNotIn("saved", result.stdout)

    def test_missing_import_fails_before_starting_a_terminal(self):
        with tempfile.TemporaryDirectory(dir=os.environ.get("CRUDE_TEMP_DIR")) as tmp:
            env = dict(os.environ, CRUDE_TEMP_DIR=tmp, IMPORT_BIN=f"{tmp}/missing")
            env.pop("CRUDE_HOME", None)
            env.pop("CRUDE_CAPTURE_EVIDENCE", None)
            result = subprocess.run(
                ["bash", str(DRIVER), f"{tmp}/shots"], env=env,
                text=True, capture_output=True, check=False,
            )
            self.assertEqual(result.returncode, 1)
            self.assertIn("ImageMagick import not found", result.stderr)
            self.assertNotIn("building crude", result.stdout)
            self.assertEqual(list(Path(tmp).glob("crude-tuishot-*")), [])


if __name__ == "__main__":
    unittest.main()
