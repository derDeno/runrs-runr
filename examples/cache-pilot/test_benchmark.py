import io
import json
import os
import unittest
from contextlib import redirect_stdout
from subprocess import CompletedProcess
from types import SimpleNamespace
from unittest.mock import patch

import benchmark


class GuestProbeTest(unittest.TestCase):
    @patch.dict(os.environ, {"RUNNER_NAME": "guest-1", "RUNRS_CACHE_TOKEN": "private",
                             "PLAYWRIGHT_DOWNLOAD_HOST": "https://mirror.test/playwright"}, clear=True)
    @patch("benchmark.subprocess.run", return_value=CompletedProcess([], 0))
    def test_native(self, run):
        options = SimpleNamespace(arch="amd64", native_mode="cold", guest_revision="linux-v2", pool_revision=8)
        out = io.StringIO()
        with redirect_stdout(out):
            benchmark.native_probe(options)
        record = json.loads(out.getvalue())
        self.assertEqual((record["guest_id"], record["guest_revision"], record["pool_revision"]),
                         ("guest-1", "linux-v2", 8))
        self.assertEqual(run.call_args.kwargs["env"], {"RUNRS_CACHE_ORIGIN": "https://mirror.test"})
        options.native_mode = "direct"
        with self.assertRaises(ValueError):
            benchmark.native_probe(options)
        options.native_mode = "warm"
        os.environ["PLAYWRIGHT_DOWNLOAD_HOST"] = "https://user:token@private/playwright"
        with self.assertRaises(ValueError):
            benchmark.native_probe(options)
        run.assert_called_once()
