#!/usr/bin/env python3
"""Check real GoReleaser notes in isolated first/subsequent-tag repositories."""
import os
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

root = Path(__file__).resolve().parents[2]
binary = shutil.which(os.environ.get("GORELEASER_BIN", "goreleaser"))
if not binary:
    raise SystemExit("Install GoReleaser or set GORELEASER_BIN to its absolute path")
binary = str(Path(binary).resolve())
source = (root / ".goreleaser.yaml").read_text()
section = re.search(r"(?ms)^changelog:.*?(?=^[A-Za-z_][\w-]*:|\Z)", source)
if section is None:
    raise SystemExit("Missing changelog configuration")

with tempfile.TemporaryDirectory(prefix="loom-release-notes-") as temp:
    base = Path(temp)
    repo = base / "repo"
    repo.mkdir()

    def run(*args, **kwargs):
        return subprocess.run(args, cwd=repo, check=True, text=True, **kwargs)

    run("git", "init", "-q", "-b", "main")
    for key, value in (
        ("user.name", "Loom release test"),
        ("user.email", "release-test@example.invalid"),
        ("commit.gpgsign", "false"),
        ("tag.gpgsign", "false"),
    ):
        run("git", "config", key, value)
    run("git", "remote", "add", "origin", "https://github.com/amirzre/loom")
    (repo / "go.mod").write_text(
        "module example.invalid/loom-release-fixture\n\ngo 1.25.0\n"
    )
    (repo / "main.go").write_text("package main\nfunc main() {}\n")
    (repo / ".gitignore").write_text("dist/\n")
    (repo / ".goreleaser.yaml").write_text(
        """version: 2
project_name: loom-notes-test
builds:
  - main: .
    goos: [linux]
    goarch: [amd64]
    env: [CGO_ENABLED=0]
archives:
  - formats: [tar.gz]
    files: [go.mod]
"""
        + section.group()
        + "release:\n  draft: false\n"
    )
    run("git", "add", ".")
    run("git", "commit", "-qm", "feat: initial database proxy")
    run("git", "tag", "manual-demo")
    run("git", "tag", "v0.00.1")
    run("git", "commit", "--allow-empty", "-qm", "feat: first public release")
    run("git", "tag", "-a", "v0.1.0-rc.1", "-m", "release candidate fixture")
    run("git", "tag", "-a", "v0.1.0", "-m", "first release fixture")

    def release(tag, log_name):
        before = run("git", "show-ref", "--tags", stdout=subprocess.PIPE).stdout
        prepared = base / "release.yaml"
        run(
            sys.executable,
            str(root / ".github/scripts/release-tags.py"),
            "prepare",
            tag,
            str(repo / ".goreleaser.yaml"),
            str(prepared),
        )
        env = os.environ | {"GORELEASER_CURRENT_TAG": tag, "GORELEASER_PREVIOUS_TAG": ""}
        with (base / log_name).open("w") as log:
            try:
                run(
                    binary,
                    "release",
                    "--config",
                    str(prepared),
                    "--skip=publish",
                    "--clean",
                    "--parallelism=1",
                    "--timeout=3m",
                    env=env,
                    stdout=log,
                    stderr=subprocess.STDOUT,
                )
            except subprocess.CalledProcessError:
                raise SystemExit((base / log_name).read_text())
        paths = [repo / "dist" / name for name in ("CHANGELOG.md", "changelog.md")]
        notes = next((path.read_text() for path in paths if path.exists()), None)
        if notes is None:
            raise SystemExit("No generated changelog found in dist")
        metadata = json.loads((repo / "dist/metadata.json").read_text())
        assert metadata["tag"] == tag, metadata
        assert (
            before
            == run("git", "show-ref", "--tags", stdout=subprocess.PIPE).stdout
        ), "tag preparation changed refs"
        assert not run(
            "git", "status", "--porcelain", stdout=subprocess.PIPE
        ).stdout, "release preparation dirtied source"
        return notes

    for tag in ("v0.1.0-rc.1", "v0.1.0"):
        first = release(tag, "first.log")
        assert (
            "Features" in first
            and "initial database proxy" in first
            and "first public release" in first
        ), first

    for subject in (
        "feat: typed query visibility",
        "fix: release pinned transaction",
        "docs: clarify setup",
        "feat!: change diagnostic output",
        "chore: refresh build tools",
        "test: cover reset recovery",
    ):
        run("git", "commit", "--allow-empty", "-qm", subject)
    run("git", "tag", "manual-demo-two")
    run("git", "tag", "v99.01.0")
    run("git", "commit", "--allow-empty", "-qm", "docs: prepare second release")
    run("git", "tag", "-a", "v0.2.0", "-m", "second release fixture")
    second = release("v0.2.0", "second.log")
    for expected in (
        "Breaking changes",
        "Features",
        "Fixes",
        "Documentation",
        "Tests",
        "Maintenance",
        "change diagnostic output",
        "typed query visibility",
        "release pinned transaction",
        "clarify setup",
        "refresh build tools",
        "cover reset recovery",
    ):
        assert expected in second, (expected, second)
    assert "initial database proxy" not in second, second

    # Preparation must fail closed without overwriting an existing source config.
    helper = str(root / ".github/scripts/release-tags.py")
    source_config = repo / ".goreleaser.yaml"
    original = source_config.read_bytes()
    for tag, destination in (
        ("v01.0.0", base / "invalid.yaml"),
        ("v0.1.0", base / "wrong-head.yaml"),
        ("v0.2.0", source_config),
    ):
        result = subprocess.run(
            [
                sys.executable,
                helper,
                "prepare",
                tag,
                str(source_config),
                str(destination),
            ],
            cwd=repo,
            text=True,
            capture_output=True,
        )
        assert result.returncode != 0, (tag, destination)
        assert source_config.read_bytes() == original
        if destination != source_config:
            assert not destination.exists(), destination

print(
    "PASS: exact RC/stable event tags on one commit, first/subsequent version-only "
    "ranges, unrelated/malformed tags, phase-prefixed groups and breaking changes"
)
