#!/usr/bin/env python3
"""Run the full Go suite with bounded, exhaustive large-package groups."""

import argparse
import re
import subprocess


LARGE_PACKAGES = {
    "crude/app": "./app",
    "crude/core": "./core",
    "crude/core/projectpath": "./core/projectpath",
    "crude/agent/session": "./agent/session",
    "crude/agent/turnloop": "./agent/turnloop",
    "crude/tui/imagepreview": "./tui/imagepreview",
    "crude/tui/viewmodel": "./tui/viewmodel",
    "crude/workspace": "./workspace",
    "crude/workspace/gitrepo": "./workspace/gitrepo",
}
# These take about half of the full run, so CI can run them beside the rest.
UI_PACKAGES = {"crude/tui/imagepreview", "crude/tui/viewmodel"}
STRESS_TESTS = {
    "TestBrowseHugeFlatDirectoryAndOffset",
    "TestUploadBlackholeRecoveryDurableOwners",
    # Each drives every provider wire through a real tool loop; under the race
    # detector they take about 2.5 and 1.5 minutes, so together they used up
    # a group's five minutes.
    "TestAllWireTransitionsResumeAndContinueTheToolLoop",
    "TestRequestPrefixSurvivesReopenOnEveryWire",
    # The first math and diagram drawings take more than a minute under the
    # race detector on a CI runner.
    "TestChatDrawingsKeepTextAndThumbUnderTheWheel",
    # These save, reopen and reset every value of every Settings page on a real
    # core. Under the race detector both together took 200 of the 300 seconds
    # of the group that they shared.
    "TestEveryApplicationSettingSavesReopensAndGoesBack",
    "TestEveryWorkspaceSettingSavesReopensAndGoesBack",
}


def partition(names, count=4):
    """Every top-level case runs once; each stress case has its own group."""
    names = sorted(set(names))
    ordinary = [name for name in names if name not in STRESS_TESTS]
    # Keep suite growth from exhausting a group's shared deadline before a
    # newly started test can finish. This is not a retry or a larger timeout.
    # 190 viewmodel cases took up to 280 of the 300 seconds of a race group.
    count = max(count, (len(ordinary) + 149) // 150)
    groups = [ordinary[index::count] for index in range(count)]
    groups += [[name] for name in names if name in STRESS_TESTS]
    groups = [group for group in groups if group]
    assert sorted(name for group in groups for name in group) == names
    return groups


def pattern(names):
    return "^(" + "|".join(re.escape(name) for name in names) + ")$"


def run(args):
    print("+ " + " ".join(args), flush=True)
    subprocess.run(args, check=True)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--race", action="store_true", help="enable the Go race detector")
    parser.add_argument("--part", choices=("ui", "rest"),
                        help="run only the large UI packages, or only everything else; the default runs both")
    args = parser.parse_args(argv)
    packages = subprocess.check_output(["go", "list", "./..."], text=True).splitlines()
    rest = [package for package in packages if package not in LARGE_PACKAGES]
    flags = ["go", "test", "-p", "2", "-count=1", "-timeout=300s" if args.race else "-timeout=180s"]
    if args.race:
        flags.append("-race")
    if args.part != "ui":
        run(flags + rest)
    for name, package in LARGE_PACKAGES.items():
        if args.part and (name in UI_PACKAGES) != (args.part == "ui"):
            continue
        listing = subprocess.check_output(["go", "test", package, "-list", "."], text=True)
        names = [line for line in listing.splitlines() if re.fullmatch(r"(?:Test|Example|Fuzz)\w*", line)]
        if not names:
            raise RuntimeError("no test cases discovered for " + package)
        groups = partition(names)
        for index, group in enumerate(groups, 1):
            print(f"{'Race' if args.race else 'Go'} {package}: group {index}/{len(groups)}, {len(group)} cases", flush=True)
            run(flags + [package, "-run", pattern(group)])
    scope = f"{args.part.upper()}_PART_OF" if args.part else "FULL"
    print(f"{scope}_{'RACE' if args.race else 'GO'}_SUITE_PASSED", flush=True)


if __name__ == "__main__":
    main()
