"""Runs the nsm-bridge Lua harness.

    python3 -m unittest discover -s tools/nsm-bridge/tests -v

The harness needs a Lua 5.3+ interpreter. It is run with `lupa` (a PyPI
wheel that embeds Lua) when that is installed, otherwise with a `lua` or
`luajit` binary on PATH. The test is skipped when neither is available.
"""

import os
import shutil
import subprocess
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
BRIDGE = os.path.join(os.path.dirname(HERE), "bridge.lua")
HARNESS = os.path.join(HERE, "harness.lua")


def _run_with_lupa():
    """Returns the harness report, or None when lupa is not installed."""
    try:
        from lupa import LuaRuntime
    except ImportError:
        return None

    runtime = LuaRuntime(unpack_returned_tuples=True)
    runtime.globals().BRIDGE_SCRIPT = BRIDGE
    try:
        runtime.execute(open(HARNESS, encoding="utf-8").read())
    except Exception as exc:
        return str(exc)
    return str(runtime.globals().HARNESS_REPORT or "")


def _run_with_binary():
    """Returns the harness report, or None when no Lua binary is installed."""
    for name in ("lua", "lua5.4", "lua5.3", "luajit"):
        binary = shutil.which(name)
        if not binary:
            continue
        env = dict(os.environ, BRIDGE_SCRIPT=BRIDGE)
        result = subprocess.run(
            [binary, HARNESS], capture_output=True, text=True, env=env, timeout=60
        )
        return result.stdout + result.stderr
    return None


class BridgeHarnessTests(unittest.TestCase):
    def test_harness_passes(self):
        report = _run_with_lupa()
        if report is None:
            report = _run_with_binary()
        if report is None:
            self.skipTest("no Lua interpreter available (install lupa or lua)")
        self.assertNotIn("FAIL", report, report)
        self.assertIn("all checks passed", report, report)


if __name__ == "__main__":
    unittest.main()
