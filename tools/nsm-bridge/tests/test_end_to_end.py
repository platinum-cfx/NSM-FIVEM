"""End-to-end test: the real FiveM script -> the NSM masterlist -> the list.

    python3 -m unittest discover -s tools/nsm-bridge/tests -v

This runs `bridge.lua` against a stubbed FiveM API (see `harness.lua`), takes
the heartbeat it produces, posts it to the standalone NSM masterlist and
checks that the server shows up in the server list the NSM client reads.

Needs `lupa` (a PyPI wheel that embeds Lua); the test is skipped without it.
"""

import http.client
import json
import os
import sys
import threading
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
BRIDGE = os.path.join(os.path.dirname(HERE), "bridge.lua")
HARNESS = os.path.join(HERE, "harness.lua")
MASTERLIST_DIR = os.path.join(
    os.path.dirname(os.path.dirname(HERE)), "masterlist"
)


def _lua_table_to_python(value):
    """Converts a lupa table into plain Python containers.

    A Lua table is ambiguous - it can be a list or a map. Tables with a
    positive length are treated as lists, empty tables as empty lists.
    """
    if hasattr(value, "items"):
        try:
            length = len(value)
        except TypeError:
            length = 0
        if length > 0:
            return [_lua_table_to_python(value[index]) for index in range(1, length + 1)]
        if not list(value.items()):
            return []
        return {key: _lua_table_to_python(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [_lua_table_to_python(item) for item in value]
    return value


def _script_heartbeat():
    """Runs bridge.lua and returns the heartbeat it would send."""
    try:
        from lupa import LuaRuntime
    except ImportError:
        return None

    runtime = LuaRuntime(unpack_returned_tuples=True)
    runtime.globals().BRIDGE_SCRIPT = BRIDGE
    runtime.execute(open(HARNESS, encoding="utf-8").read())
    return _lua_table_to_python(runtime.globals().HARNESS_HEARTBEAT)


class EndToEndRegistrationTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        sys.path.insert(0, MASTERLIST_DIR)
        try:
            import masterlist as m
            import upstream_servers as u
        except ImportError:  # pragma: no cover - the module is in-tree
            raise unittest.SkipTest("masterlist module not importable")

        cls.m = m
        cls.u = u
        cls.server = m.ThreadingHTTPServer(("127.0.0.1", 0), m.Handler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()
        if MASTERLIST_DIR in sys.path:
            sys.path.remove(MASTERLIST_DIR)

    def setUp(self):
        self.m.REGISTRY._servers.clear()

    def request(self, method, path, body=None, headers=None):
        conn = http.client.HTTPConnection(*self.server.server_address, timeout=5)
        try:
            conn.request(method, path, body, headers or {})
            response = conn.getresponse()
            return response.status, response.read(), dict(response.getheaders())
        finally:
            conn.close()

    def test_the_scripts_own_payload_registers_the_server(self):
        heartbeat = _script_heartbeat()
        if heartbeat is None:
            self.skipTest("lupa is not installed, cannot run the Lua script")

        status, body, _ = self.request(
            "POST",
            "/api/serverlist/ingress",
            json.dumps(heartbeat),
            {"Content-Type": "application/json"},
        )
        self.assertEqual(status, 200, body)

        status, body, headers = self.request("GET", "/api/servers/streamRedir/")
        self.assertEqual(status, 302, body)
        self.assertTrue(
            headers.get("Location", "").endswith("/api/servers/stream/"),
            headers,
        )

        status, body, _ = self.request("GET", "/api/servers/stream/")
        self.assertEqual(status, 200)

        entries = dict(self.u.decode_server_stream(body))
        self.assertIn("127.0.0.1:30120", entries)

        data = entries["127.0.0.1:30120"]
        self.assertEqual(data["hostname"], "My FiveM Server")
        self.assertEqual(data["clients"], 3)
        self.assertEqual(data["svMaxclients"], 48)
        self.assertEqual(data["vars"]["gamename"], "gta5")
        self.assertIn("nsm-bridge", data["resources"])
        # Nothing that identifies a player is published.
        self.assertIn(data.get("players"), (None, []))
        for key in ("license", "steam", "discord", "fivem"):
            self.assertNotIn(key, data.get("vars", {}))


if __name__ == "__main__":
    unittest.main()


class FixtureTests(unittest.TestCase):
    """The committed fixture must match what the script really sends."""

    def test_fixture_matches_the_script(self):
        fixture_path = os.path.join(HERE, "fixtures", "heartbeat.json")
        heartbeat = _script_heartbeat()
        if heartbeat is None:
            self.skipTest("lupa is not installed, cannot run the Lua script")
        with open(fixture_path, encoding="utf-8") as handle:
            fixture = json.load(handle)
        self.assertEqual(fixture, heartbeat)
