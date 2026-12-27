#!/usr/bin/env python3
"""Normal and race groups must preserve exact coverage and failure semantics."""

import re
import subprocess
import unittest
from unittest import mock

import test_go


class GoGroupsTests(unittest.TestCase):
    def test_every_case_runs_once(self):
        names = [f"TestCase{i}" for i in range(101)] + ["ExampleUsage", "FuzzParser", *test_go.STRESS_TESTS]
        groups = test_go.partition(names)
        self.assertCountEqual([name for group in groups for name in group], names)
        for name in names:
            self.assertEqual(sum(bool(re.fullmatch(test_go.pattern(group), name)) for group in groups), 1)
        # Each stress case runs alone, after the ordinary groups.
        self.assertEqual(groups[-len(test_go.STRESS_TESTS):], [[name] for name in sorted(test_go.STRESS_TESTS)])

    def test_empty_and_small_collections(self):
        self.assertEqual(test_go.partition([]), [])
        self.assertEqual(test_go.partition(["TestOne"]), [["TestOne"]])
        self.assertFalse(re.fullmatch(test_go.pattern(["TestOne"]), "TestOneMore"))

    def test_growing_inventory_keeps_each_group_bounded(self):
        names = [f"TestCase{i}" for i in range(1649)] + list(test_go.STRESS_TESTS)
        groups = test_go.partition(names)
        self.assertCountEqual([name for group in groups for name in group], names)
        self.assertTrue(all(0 < len(group) <= 150 for group in groups))
        self.assertEqual(groups[-1], ["TestUploadBlackholeRecoveryDurableOwners"])

    def test_both_modes_run_every_package_and_case_once(self):
        names = ["TestFirst", "TestLast", "ExampleUsage", "FuzzParser", *test_go.STRESS_TESTS]
        grouped = ("app", "core", "core/projectpath", "agent/session", "agent/turnloop",
                   "tui/imagepreview", "tui/viewmodel", "workspace", "workspace/gitrepo")
        listing = "\n".join([*names, "BenchmarkNotATest", "ok ignored timing output"])

        def inventory(command, *, text):
            self.assertTrue(text)
            if command == ["go", "list", "./..."]:
                return "\n".join(f"crude/{package}" for package in ("a", *grouped, "z"))
            self.assertIn(command, [["go", "test", "./" + package, "-list", "."] for package in grouped])
            return listing

        for race in (False, True):
            with self.subTest(race=race):
                commands = []
                with mock.patch.object(test_go.subprocess, "check_output", side_effect=inventory), \
                     mock.patch.object(test_go, "run", side_effect=commands.append):
                    test_go.main(["--race"] if race else [])
                self.assertEqual([arg for arg in commands[0] if arg.startswith("crude/")], ["crude/a", "crude/z"])
                for command in commands:
                    self.assertEqual("-race" in command, race)
                    self.assertIn("-count=1", command)
                    self.assertIn("-timeout=300s" if race else "-timeout=180s", command)
                    self.assertNotIn("-skip", command)
                for package in grouped:
                    patterns = [command[-1] for command in commands if "./" + package in command]
                    for name in names:
                        self.assertEqual(sum(bool(re.fullmatch(pattern, name)) for pattern in patterns), 1)
                    self.assertFalse(any(re.fullmatch(pattern, "BenchmarkNotATest") for pattern in patterns))
                    for stress in test_go.STRESS_TESTS:
                        self.assertIn(f"^({stress})$", patterns)

    def test_the_two_parts_together_are_the_full_run(self):
        def inventory(command, *, text):
            if command == ["go", "list", "./..."]:
                return "\n".join(["crude/a", *test_go.LARGE_PACKAGES, "crude/z"])
            return "TestFirst\nTestLast\n" + "\n".join(test_go.STRESS_TESTS)

        def commands(*argv):
            ran = []
            with mock.patch.object(test_go.subprocess, "check_output", side_effect=inventory), \
                 mock.patch.object(test_go, "run", side_effect=ran.append):
                test_go.main(["--race", *argv])
            return ran

        ui, rest = commands("--part", "ui"), commands("--part", "rest")
        self.assertTrue(ui)
        self.assertTrue(rest)
        self.assertCountEqual(ui + rest, commands())
        self.assertLessEqual(test_go.UI_PACKAGES, set(test_go.LARGE_PACKAGES))

    def test_a_failed_group_is_not_retried_or_hidden(self):
        failure = subprocess.CalledProcessError(1, ["go", "test"])
        with mock.patch.object(test_go.subprocess, "check_output", return_value="crude/a\n"), \
             mock.patch.object(test_go, "run", side_effect=failure) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                test_go.main([])
            self.assertEqual(run.call_count, 1)


if __name__ == "__main__":
    unittest.main()
