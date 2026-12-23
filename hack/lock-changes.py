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

# /// script
# requires-python = ">=3.10"
# dependencies = ["packaging==26.4"]
# ///

"""Prints how the versions pinned in two uv-generated requirements files differ.

Usage: uv run --script hack/lock-changes.py OLD NEW

Prints a Markdown list item for each package that NEW adds, removes, raises or
lowers compared with OLD, sorted by name, and nothing when the pins are the
same. hack/refresh-downloader-lock.sh puts this list in the refresh pull
request, and skips the refresh when a package was lowered.

Exit status: 0 when no package moved to a lower version; 3 when one did; 2 on
any error. uv exits 1 or 2 when it can't run the script, so neither a uv
failure nor an error here is read as a lowered package.
"""

import re
import sys
import traceback

from packaging.version import Version

PIN = re.compile(r"^([A-Za-z0-9][A-Za-z0-9_.-]*)==([^\s;\\]+)", re.M)
LOWERED = 3


def read_pins(path):
    """Return {name: version} for every `name==version` line of a requirements file."""
    with open(path) as f:
        return dict(PIN.findall(f.read()))


def compare_pins(old, new):
    """Return (name, old_version, new_version) for each package whose pin differs; a missing side is None."""
    names = sorted(old.keys() | new.keys())
    return [(name, old.get(name), new.get(name)) for name in names if old.get(name) != new.get(name)]


def is_lowered(old_version, new_version):
    return old_version is not None and new_version is not None and Version(new_version) < Version(old_version)


def format_change(name, old_version, new_version):
    if old_version is None:
        return f"- `{name}`: added {new_version}"
    if new_version is None:
        return f"- `{name}`: removed {old_version}"
    lowered = " (lowered)" if is_lowered(old_version, new_version) else ""
    return f"- `{name}`: {old_version} → {new_version}{lowered}"


def main(argv):
    if len(argv) != 2:
        print("usage: lock-changes.py OLD NEW", file=sys.stderr)
        return 2
    locks = [(path, read_pins(path)) for path in argv]
    for path, pins in locks:
        if not pins:
            print(f"lock-changes: no name==version pins found in {path}", file=sys.stderr)
            return 2
    changes = compare_pins(locks[0][1], locks[1][1])
    for change in changes:
        print(format_change(*change))
    return LOWERED if any(is_lowered(old_version, new_version) for _, old_version, new_version in changes) else 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except Exception:
        # Python exits 1 on an uncaught exception; keep every error at 2.
        traceback.print_exc()
        sys.exit(2)
