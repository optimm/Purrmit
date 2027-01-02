#!/usr/bin/env python3
"""Render the Purrmit formula and cask for a release."""

import argparse
import re
from pathlib import Path
from string import Template


TAG = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?")
CHECKSUM = re.compile(r"([0-9A-Fa-f]{64}) [ *]([0-9A-Za-z._-]+)")
TEMPLATES = Path(__file__).resolve().parent


def read_checksums(path):
    checksums = {}
    for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if not line.strip():
            continue
        match = CHECKSUM.fullmatch(line)
        if not match:
            raise ValueError(f"{path}:{number}: expected a SHA-256 checksum and an asset basename")
        digest, filename = match.groups()
        if filename in checksums:
            raise ValueError(f"{path}:{number}: duplicate checksum for {filename}")
        checksums[filename] = digest.lower()
    return checksums


def render(packages, values):
    return {
        package: Template((TEMPLATES / f"{package.name}.in").read_text(encoding="utf-8")).substitute(values)
        for package in packages
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True, help="GitHub release tag such as v0.1.0-alpha.1")
    parser.add_argument("--checksums", required=True, type=Path, help="Release checksums.txt")
    parser.add_argument("--tap-dir", required=True, type=Path, help="Path to the Homebrew tap checkout")
    args = parser.parse_args()

    tag = TAG.fullmatch(args.tag)
    if not tag:
        parser.error(f"invalid release tag {args.tag!r}")
    prerelease = tag.group(4)
    if prerelease and any(part.isdigit() and part.startswith("0") and len(part) > 1 for part in prerelease.split(".")):
        parser.error(f"invalid release tag {args.tag!r}")
    if not args.tap_dir.is_dir():
        parser.error(f"tap directory does not exist: {args.tap_dir}")

    version = args.tag[1:]
    assets = {
        f"{platform}_{architecture}": f"purrmit_{version}_{platform}_{architecture}.tar.gz"
        for platform in ("darwin", "linux")
        for architecture in ("arm64", "amd64")
    }
    assets["desktop"] = f"Purrmit-{args.tag}-macos-arm64.zip"
    try:
        checksums = read_checksums(args.checksums)
        missing = sorted(set(assets.values()) - checksums.keys())
        if missing:
            raise ValueError(f"missing checksums for {', '.join(missing)}")

        values = {name: checksums[filename] for name, filename in assets.items()}
        values["version"] = version
        packages = [Path("Formula/purrmit.rb"), Path("Casks/purrmit-desktop.rb")]
        for package, contents in render(packages, values).items():
            path = args.tap_dir / package
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(contents, encoding="utf-8")
    except (OSError, ValueError) as error:
        parser.exit(1, f"{error}\n")


if __name__ == "__main__":
    main()
