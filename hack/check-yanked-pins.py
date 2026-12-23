#!/usr/bin/env python3
# MIT License
#
# Copyright (c) 2026 Advanced Micro Devices, Inc.
#
# Permission is hereby granted, free of charge, to any person obtaining a copy
# of this software and associated documentation files (the "Software"), to deal
# in the Software without restriction, including without limitation the rights
# to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
# copies of the Software, and to permit persons to whom the Software is
# furnished to do so, subject to the following conditions:
#
# The above copyright notice and this permission notice shall be included in all
# copies or substantial portions of the Software.
#
# THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
# IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
# FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
# AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
# LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
# OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
# SOFTWARE.

"""Fails when a version pinned in a uv-generated requirements file is yanked on PyPI.

Usage: check-yanked-pins.py REQUIREMENTS

`uv pip compile` keeps a version that its output file already pins, even after
that version is yanked, so a lock that still compiles unchanged can pin a
yanked release. This asks PyPI's JSON API about every `name==version` pin.

Exit status: 0 when no pin is yanked; 1 when one is, after printing each with
PyPI's reason; 2 when the file has no pins or PyPI can't be asked, so a failed
lookup never passes as "nothing yanked".
"""

import json
import re
import sys
import urllib.request
from concurrent.futures import ThreadPoolExecutor

PIN = re.compile(r"^([A-Za-z0-9][A-Za-z0-9_.-]*)==([^\s;\\]+)", re.M)
RELEASE_URL = "https://pypi.org/pypi/{name}/{version}/json"


class LookupFailed(Exception):
    """PyPI could not say whether a release is yanked."""


def read_pins(path):
    """Return {name: version} for every `name==version` line of a requirements file."""
    with open(path) as f:
        return dict(PIN.findall(f.read()))


def fetch_yanked_reason(name, version):
    """Return PyPI's reason for yanking a release ("" when it gave none), or None when it isn't yanked."""
    url = RELEASE_URL.format(name=name, version=version)
    try:
        with urllib.request.urlopen(url, timeout=30) as response:
            info = json.load(response)["info"]
    except (OSError, ValueError, KeyError) as error:
        raise LookupFailed(f"{name}=={version}: {url}: {error}") from error
    if not info.get("yanked"):
        return None
    return (info.get("yanked_reason") or "").strip()


def find_yanked_pins(pins, fetch_yanked_reason):
    """Return (name, version, reason) for each yanked pin, sorted by name."""
    names = sorted(pins)
    with ThreadPoolExecutor(max_workers=8) as pool:
        reasons = list(pool.map(lambda name: fetch_yanked_reason(name, pins[name]), names))
    return [(name, pins[name], reason) for name, reason in zip(names, reasons) if reason is not None]


def main(argv):
    if len(argv) != 1:
        print("usage: check-yanked-pins.py REQUIREMENTS", file=sys.stderr)
        return 2
    path = argv[0]
    try:
        pins = read_pins(path)
        if not pins:
            raise LookupFailed("no name==version pins found")
        yanked = find_yanked_pins(pins, fetch_yanked_reason)
    except (OSError, LookupFailed) as error:
        print(f"check-yanked-pins: can't check {path} for yanked versions: {error}", file=sys.stderr)
        return 2
    for name, version, reason in yanked:
        print(f"{name}=={version} is yanked on PyPI" + (f": {reason}" if reason else ""))
    return 1 if yanked else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
