#!/usr/bin/env python3
"""Pin the Python runtime that `mouthpiece setup` downloads.

Usage: scripts/update-runtime.py > internal/setup/runtime.txt

Reads requirements.txt, and takes each file's size and SHA-256 from PyPI, and
Python itself from python-build-standalone. Run it after changing either
version, then run the setup test.
"""

import json
import re
import sys
import urllib.parse
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

PYTHON, BUILD = "3.12.16", "20261215"
# What speaking imports. pokka-tts asks for more, for training and its own commands.
USED = ["numpy", "pokka-tts", "regex", "safetensors", "tokenizers"]
MACOS = 14  # the oldest that is supported; also in internal/setup


def get(url):
    request = urllib.request.Request(url, headers={"User-Agent": "runtime-lock"})
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


def wheel(requirement):
    name, version = requirement
    best = None
    for file in get(f"https://pypi.org/pypi/{name}/{version}/json")["urls"]:
        match = re.fullmatch(r".*-(py3|py2\.py3|cp312|cp3\d+)-(none|cp312|abi3)-(any|macosx_(\d+)_\d+_arm64)\.whl", file["filename"])
        if file["packagetype"] != "bdist_wheel" or not match:
            continue
        python, abi, _, system = match.groups()
        if python.startswith("cp") and (int(python[3:]) > 12 or abi == "none") or system and int(system) > MACOS:
            continue
        rank = int(system or 0)  # made for this system before one for any
        if best is None or rank > best[0]:
            best = rank, file
    if best is None:
        sys.exit(f"{name} {version} has no wheel that fits")
    file = best[1]
    return f"{file['digests']['sha256']} {file['size']} packages {file['url']}"


def python():
    name = f"cpython-{PYTHON}+{BUILD}-aarch64-apple-darwin-install_only_stripped.tar.gz"
    release = get(f"https://api.github.com/repos/astral-sh/python-build-standalone/releases/tags/{BUILD}")
    for asset in release["assets"]:
        if asset["name"] == name:
            return f"{asset['digest'].removeprefix('sha256:')} {asset['size']} python {asset['browser_download_url']}"
    sys.exit(f"{name} was not found")


lines = (Path(__file__).parent.parent / "requirements.txt").read_text().splitlines()
versions = dict(line.strip().split("==") for line in lines if "==" in line)
requirements = [(name, versions[name]) for name in USED]
print("# Made by scripts/update-runtime.py: SHA-256, size, step, address")
print(python())
with ThreadPoolExecutor(max_workers=8) as pool:
    print("\n".join(pool.map(wheel, requirements)))
