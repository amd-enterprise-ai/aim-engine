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

"""Runs hf-download.sh in its simulation mode, which stands in for the hf CLI."""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).resolve().parents[1] / "hf-download.sh"
LOCK_ROOTS = ("target", "hf-home", "hub-cache", "xet-cache", "tmp")


class HfDownloadTests(unittest.TestCase):
    def setUp(self):
        self.tempdir = tempfile.TemporaryDirectory()
        self.root = Path(self.tempdir.name)
        self.roots = {name: self.root / name for name in LOCK_ROOTS}
        for path in self.roots.values():
            path.mkdir()

    def tearDown(self):
        self.tempdir.cleanup()

    def run_download(self, **env):
        # Only PATH comes from the caller: clean_locks deletes lock files under
        # HF_HOME, HF_HUB_CACHE, HF_XET_CACHE and TMPDIR (/tmp when unset), so
        # every one of them points into this test's directory.
        return subprocess.run(
            ["sh", str(SCRIPT), "hf://org/model", str(self.roots["target"])],
            env={
                "PATH": os.environ["PATH"],
                "HF_HOME": str(self.roots["hf-home"]),
                "HF_HUB_CACHE": str(self.roots["hub-cache"]),
                "HF_XET_CACHE": str(self.roots["xet-cache"]),
                "TMPDIR": str(self.roots["tmp"]),
                "AIM_DEBUG_SIMULATE_HF_DOWNLOAD": "1",
                "AIM_DEBUG_SIMULATE_HF_DURATION": "0",
                **env,
            },
            text=True,
            capture_output=True,
            check=False,
        )

    def test_removes_stale_locks_before_downloading(self):
        stale = [
            self.roots["target"] / ".cache/huggingface/download/model.safetensors.lock",
            self.roots["target"] / ".cache/huggingface/download/model.safetensors.lock.soft",
            self.roots["hf-home"] / "hub/.locks/models--org--model/0123abcd.lock",
            self.roots["hf-home"] / "hub/.locks/models--org--model/0123abcd.lock.soft",
            self.roots["hub-cache"] / ".locks/models--org--model/4567cdef.lock.soft",
            self.roots["xet-cache"] / "chunk-cache/89ab.lock",
            self.roots["tmp"] / "hf-transfer.lock.soft",
        ]
        kept = [
            self.roots["target"] / "config.json",
            self.roots["target"] / ".cache/huggingface/download/model.safetensors.metadata",
            # Outside every root, so it must survive the sweep.
            self.root / "outside.lock",
        ]
        for mode, env in {"protocol sequence": {"AIM_DOWNLOADER_PROTOCOL": "XET"}, "single attempt": {}}.items():
            with self.subTest(mode):
                for path in stale + kept:
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_text("")

                result = self.run_download(**env)

                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn(f"Cleaned {len(stale)} stale lock file(s)", result.stdout)
                self.assertEqual([path for path in stale if path.exists()], [])
                self.assertEqual([path for path in kept if not path.exists()], [])
                self.assertIn("[SIMULATE] Download SUCCEEDING", result.stdout)
                self.assertTrue((self.roots["target"] / "simulated_data").is_file())

    def test_falls_back_through_each_protocol_by_name(self):
        result = self.run_download(
            AIM_DOWNLOADER_PROTOCOL="XET,HF_TRANSFER,HTTP",
            AIM_DEBUG_SIMULATE_HF_FAIL_PROTOCOLS="XET,HF_TRANSFER",
        )

        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        simulated = [line for line in result.stdout.splitlines() if line.startswith("[SIMULATE]")]
        self.assertEqual(simulated, [
            "[SIMULATE] Download FAILING for protocol XET (rc=137)",
            "[SIMULATE] Download FAILING for protocol HF_TRANSFER (rc=137)",
            "[SIMULATE] Download SUCCEEDING for protocol HTTP",
        ])
        self.assertIn("SUCCESS: HTTP (attempt 3/3)", result.stdout)

    def test_passes_hf_only_the_xet_switch(self):
        fake_bin = self.root / "bin"
        fake_bin.mkdir()
        calls = self.root / "hf-calls.log"
        hf = fake_bin / "hf"
        hf.write_text(
            "#!/bin/sh\n"
            f'echo "HF_HUB_DISABLE_XET=${{HF_HUB_DISABLE_XET-unset}}'
            f' HF_HUB_ENABLE_HF_TRANSFER=${{HF_HUB_ENABLE_HF_TRANSFER-unset}}" >> "{calls}"\n'
            "exit 1\n"
        )
        hf.chmod(0o755)

        result = self.run_download(
            PATH=f"{fake_bin}{os.pathsep}{os.environ['PATH']}",
            AIM_DEBUG_SIMULATE_HF_DOWNLOAD="",
            AIM_DOWNLOADER_PROTOCOL="XET,HF_TRANSFER,HTTP",
            HF_HUB_ENABLE_HF_TRANSFER="1",
        )

        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertEqual(calls.read_text().splitlines(), [
            "HF_HUB_DISABLE_XET=0 HF_HUB_ENABLE_HF_TRANSFER=unset",
            "HF_HUB_DISABLE_XET=1 HF_HUB_ENABLE_HF_TRANSFER=unset",
            "HF_HUB_DISABLE_XET=1 HF_HUB_ENABLE_HF_TRANSFER=unset",
        ])


if __name__ == "__main__":
    unittest.main()
