#!/usr/bin/env python3
"""Validate release tags and prepare an isolated GoReleaser configuration."""
import json
from pathlib import Path
import re
import subprocess
import sys


def valid_tag(tag):
    """Return True when tag is strict vMAJOR.MINOR.PATCH SemVer."""
    match = re.fullmatch(
        r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
        r"(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?"
        r"(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?",
        tag,
    )
    return bool(match) and not (
        match[4]
        and any(
            part.isdigit() and len(part) > 1 and part.startswith("0")
            for part in match[4].split(".")
        )
    )


def main():
    """Run `validate TAG` or `prepare TAG SOURCE_CONFIG TEMP_CONFIG`."""
    args = sys.argv[1:]
    if len(args) not in (2, 4) or args[0] not in ("validate", "prepare") or (
        args[0] == "validate"
    ) != (len(args) == 2):
        sys.exit(
            "usage: release-tags.py validate TAG | "
            "prepare TAG SOURCE_CONFIG TEMP_CONFIG"
        )

    command, tag = args[:2]
    if not valid_tag(tag):
        sys.exit(
            "invalid semantic version tag; expected "
            "vMAJOR.MINOR.PATCH[-prerelease][+build]"
        )
    if command == "validate":
        return

    def git(*arguments):
        return subprocess.check_output(["git", *arguments], text=True).strip()

    if git("rev-parse", "--verify", "--end-of-options", f"refs/tags/{tag}^{{commit}}") != git(
        "rev-parse", "HEAD"
    ):
        sys.exit("release configuration tag must match the checked-out commit")

    source, target = map(Path, args[2:])
    if source.resolve() == target.resolve():
        sys.exit("release configuration output must not overwrite the source")

    config = source.read_text()
    if re.search(r"(?m)^git\s*:", config):
        sys.exit(
            "review git configuration before combining it with release tag filtering"
        )

    # Git forbids glob metacharacters in ref names, so these exact names are
    # also safe exclusions for git describe. Keep every valid version tag:
    # GoReleaser searches the current commit's parents, retaining the previous
    # release boundary even when RC and stable aliases share HEAD.
    ignored = [name for name in git("tag", "--list").splitlines() if not valid_tag(name)]
    target.write_text(
        config.rstrip() + "\n\ngit:\n  ignore_tags: " + json.dumps(ignored) + "\n"
    )


if __name__ == "__main__":
    main()
