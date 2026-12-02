#!/usr/bin/env python3
"""Create a fresh, disposable 2,000-submodule Git performance fixture."""

import argparse
import os
from pathlib import Path
import shutil
import subprocess


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path, help="a directory that does not exist")
    options = parser.parse_args()
    root = options.destination.resolve()
    root.mkdir()
    parent, source = root / "parent", root / "source"
    env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)

    def git(directory, *args, data=None):
        return subprocess.run(
            ["git", "-C", str(directory), "-c", "user.name=Fixture",
             "-c", "user.email=fixture@example.invalid", *args],
            env=env, input=data, capture_output=True, check=True,
        ).stdout

    for directory in (parent, source):
        directory.mkdir()
        git(directory, "init", "-q", "-b", "main")
        (directory / "README").write_bytes(b"committed\n")
        git(directory, "add", "README")
        git(directory, "commit", "-qm", "Initial")

    oid = git(source, "rev-parse", "HEAD").strip()
    config, index = [], []
    for i in range(2000):
        relative = f"libs/module-{i:04d}"
        worktree = parent / relative
        worktree.mkdir(parents=True)
        gitdir = parent / ".git" / "modules" / relative
        template = source / ".git"
        gitdir.mkdir(parents=True)
        for name in ("HEAD", "config", "index"):
            shutil.copyfile(template / name, gitdir / name)
        for name in ("refs", "objects"):
            shutil.copytree(template / name, gitdir / name)
        (worktree / ".git").write_bytes(f"gitdir: ../../.git/modules/{relative}\n".encode())
        (worktree / "README").write_bytes(b"committed\n")
        config.append(f'[submodule "{relative}"]\n\tpath = {relative}\n\turl = ../source\n')
        index.append(b"160000 " + oid + b"\t" + relative.encode() + b"\0")

    (parent / ".gitmodules").write_bytes("".join(config).encode())
    git(parent, "add", ".gitmodules")
    git(parent, "update-index", "-z", "--index-info", data=b"".join(index))
    git(parent, "commit", "-qm", "Register modules")
    (parent / "README").write_bytes(b"parent edit\n")
    child = parent / "libs" / "module-1999"
    (child / "README").write_bytes(b"child edit\n")
    (child / "local.txt").write_bytes(b"child untracked\n")
    print(parent)


if __name__ == "__main__":
    main()
