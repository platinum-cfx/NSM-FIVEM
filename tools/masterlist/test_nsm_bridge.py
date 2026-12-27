"""Tests for the NSM <-> stock FiveM interop layer.

Run with: python -m unittest discover -s tools/masterlist -v

Covers:
  * the heartbeat that tools/nsm-bridge (the drop-in FiveM script) sends is
    accepted by the NSM masterlist and shows the server in the list;
  * the masterlist merges the upstream (stock FiveM) server list into its own
    list, so an NSM client can find a FiveM server it does not host;
  * the server-list endpoint answers with the Location header the in-game
    browser needs.
"""

import http.client
import http.server
import json
import threading
import unittest

import masterlist as m
import upstream_servers as u


def bridge_heartbeat(port=30120, hostname="My FiveM Server", clients=3, maxclients=48):
    """The exact payload tools/nsm-bridge/bridge.lua posts to the masterlist."""
    vars_ = {
        "sv_hostname": hostname,
        "sv_projectName": "My FiveM Server",
        "sv_maxclients": str(maxclients),
        "tags": "roleplay,freeroam",
        "gametype": "Freeroam",
        "mapname": "Los Santos",
        "locale": "en-US",
    }
    dynamic_vars = dict(vars_)
    dynamic_vars["gamename"] = "gta5"
    return {
        "port": port,
        "listingToken": "",
        "ipOverride": "",
        "private": False,
        "fallbackData": {
            "players": [],
            "info": {
                "version": "1.0.0",
                "server": hostname,
                "resources": ["chat", "mapmanager", "nsm-bridge", "spawnmanager"],
                "vars": vars_,
                "enhancedHostSupport": False,
            },
            "dynamic": {
                "clients": clients,
                "svMaxclients": maxclients,
                "hostname": hostname,
                "gametype": "Freeroam",
                "mapname": "Los Santos",
                "vars": dynamic_vars,
            },
        },
    }


class UpstreamStub(http.server.BaseHTTPRequestHandler):
    """Minimal stand-in for the Cfx masterlist."""

    servers = {}

    def log_message(self, fmt, *args):
        pass

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path.endswith("/api/servers/streamRedir/"):
            entries = [
                (ep, data)
                for ep, data in sorted(self.servers.items())
            ]
            body = m.stream_bytes(entries)
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if "/api/servers/single/" in path:
            ep = path.rsplit("/", 1)[-1]
            data = self.servers.get(ep)
            if data is None:
                self.send_response(404)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            body = json.dumps({"EndPoint": ep, "Data": data}).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self.send_response(404)
        self.send_header("Content-Length", "0")
        self.end_headers()


class BridgeAndMergeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.upstream = http.server.ThreadingHTTPServer(("127.0.0.1", 0), UpstreamStub)
        cls.upstream_thread = threading.Thread(target=cls.upstream.serve_forever, daemon=True)
        cls.upstream_thread.start()

        cls._old_base = u.UPSTREAM_BASE
        u.UPSTREAM_BASE = "http://127.0.0.1:%d" % cls.upstream.server_address[1]
        u._cache_entries = []
        u._cache_loaded_at = 0.0

        cls.server = m.ThreadingHTTPServer(("127.0.0.1", 0), m.Handler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()
        cls.upstream.shutdown()
        cls.upstream.server_close()
        u.UPSTREAM_BASE = cls._old_base

    def setUp(self):
        m.REGISTRY._servers.clear()
        UpstreamStub.servers = {}
        u._cache_entries = []
        u._cache_loaded_at = 0.0

    def request(self, method, path, body=None, headers=None):
        conn = http.client.HTTPConnection(*self.server.server_address, timeout=5)
        try:
            conn.request(method, path, body, headers or {})
            response = conn.getresponse()
            return response.status, response.read(), dict(response.getheaders())
        finally:
            conn.close()

    # -- the drop-in FiveM script -----------------------------------------

    def test_bridge_heartbeat_is_accepted_and_listed(self):
        status, body, _ = self.request(
            "POST",
            "/api/serverlist/ingress",
            json.dumps(bridge_heartbeat()),
            {"Content-Type": "application/json"},
        )
        self.assertEqual(status, 200, body)

        status, body, _ = self.request("GET", "/api/servers/stream/")
        self.assertEqual(status, 200)
        entries = u.decode_server_stream(body)
        endpoints = [ep for ep, _ in entries]
        self.assertIn("127.0.0.1:30120", endpoints)

        data = dict(entries)["127.0.0.1:30120"]
        self.assertEqual(data["hostname"], "My FiveM Server")
        self.assertEqual(data["clients"], 3)
        self.assertEqual(data["svMaxclients"], 48)
        self.assertEqual(data["vars"]["gamename"], "gta5")
        self.assertIn("nsm-bridge", data["resources"])

    def test_bridge_heartbeat_without_optional_fields(self):
        """A minimal heartbeat must not be rejected."""
        minimal = {
            "port": 30120,
            "fallbackData": {
                "players": [],
                "info": {"vars": {}},
                "dynamic": {"clients": 0, "hostname": "Bare", "vars": {}},
            },
        }
        status, body, _ = self.request(
            "POST", "/api/serverlist/ingress", json.dumps(minimal),
            {"Content-Type": "application/json"},
        )
        self.assertEqual(status, 200, body)

    # -- upstream (stock FiveM) federation --------------------------------

    def test_upstream_servers_are_merged_into_the_list(self):
        UpstreamStub.servers = {
            "1.2.3.4:30120": {
                "svMaxclients": 32,
                "clients": 7,
                "hostname": "Stock FiveM Server",
                "gametype": "Freeroam",
                "mapname": "Los Santos",
                "resources": ["chat"],
                "server": "1.0.0",
                "vars": {"gamename": "gta5", "sv_licenseKey": "should-not-be-published"},
            }
        }
        status, body, _ = self.request("GET", "/api/servers/stream/")
        self.assertEqual(status, 200)
        entries = dict(u.decode_server_stream(body))
        self.assertIn("1.2.3.4:30120", entries)
        data = entries["1.2.3.4:30120"]
        self.assertEqual(data["hostname"], "Stock FiveM Server")
        self.assertEqual(data["clients"], 7)
        # Sensitive upstream variables are never republished.
        self.assertNotIn("sv_licenseKey", data["vars"])

    def test_nsm_entry_wins_over_upstream_entry(self):
        UpstreamStub.servers = {
            "127.0.0.1:30120": {
                "svMaxclients": 32,
                "clients": 7,
                "hostname": "Upstream copy",
                "vars": {"gamename": "gta5"},
            }
        }
        self.request(
            "POST", "/api/serverlist/ingress",
            json.dumps(bridge_heartbeat(hostname="NSM copy")),
            {"Content-Type": "application/json"},
        )
        status, body, _ = self.request("GET", "/api/servers/stream/")
        self.assertEqual(status, 200)
        entries = dict(u.decode_server_stream(body))
        self.assertEqual(entries["127.0.0.1:30120"]["hostname"], "NSM copy")

    def test_single_lookup_falls_back_to_upstream(self):
        UpstreamStub.servers = {
            "1.2.3.4:30120": {
                "svMaxclients": 32,
                "clients": 7,
                "hostname": "Stock FiveM Server",
                "vars": {"gamename": "gta5"},
            }
        }
        status, body, _ = self.request("GET", "/api/servers/single/1.2.3.4:30120")
        self.assertEqual(status, 200, body)
        payload = json.loads(body)
        self.assertEqual(payload["EndPoint"], "1.2.3.4:30120")
        self.assertEqual(payload["Data"]["hostname"], "Stock FiveM Server")

    def test_unknown_single_lookup_is_404(self):
        status, _body, _ = self.request("GET", "/api/servers/single/9.9.9.9:30120")
        self.assertEqual(status, 404)

    def test_listing_still_works_when_upstream_is_down(self):
        u.UPSTREAM_BASE = "http://127.0.0.1:1"  # nothing listens here
        u._cache_entries = []
        u._cache_loaded_at = 0.0
        try:
            self.request(
                "POST", "/api/serverlist/ingress",
                json.dumps(bridge_heartbeat()),
                {"Content-Type": "application/json"},
            )
            status, body, _ = self.request("GET", "/api/servers/stream/")
            self.assertEqual(status, 200)
            entries = dict(u.decode_server_stream(body))
            self.assertIn("127.0.0.1:30120", entries)
        finally:
            u.UPSTREAM_BASE = "http://127.0.0.1:%d" % self.upstream.server_address[1]

    # -- browser contract --------------------------------------------------

    def test_stream_redir_is_a_redirect(self):
        """The browser resolves the list through the Location header.

        gsclient:url performs the request with followLocation = false and
        hands the Location header to the UI, so this endpoint has to answer
        with a real redirect.
        """
        status, body, headers = self.request("GET", "/api/servers/streamRedir/")
        self.assertEqual(status, 302, body)
        location = headers.get("Location", "")
        self.assertTrue(location.endswith("/api/servers/stream/"), location)

    def test_stream_path_serves_the_list(self):
        status, body, _ = self.request("GET", "/api/servers/stream")
        self.assertEqual(status, 200)
        self.assertIsInstance(u.decode_server_stream(body), list)


if __name__ == "__main__":
    unittest.main()


class StreamPathTests(unittest.TestCase):
    """The Location header must point at a path that actually resolves."""

    def setUp(self):
        import masterlist as m
        m.REGISTRY._servers.clear()
        self.server = m.ThreadingHTTPServer(("127.0.0.1", 0), m.Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()

    def request(self, method, path, body=None, headers=None):
        conn = http.client.HTTPConnection(*self.server.server_address, timeout=5)
        try:
            conn.request(method, path, body, headers or {})
            response = conn.getresponse()
            return response.status, response.read(), dict(response.getheaders())
        finally:
            conn.close()

    def test_location_target_resolves(self):
        status, body, headers = self.request("GET", "/api/servers/streamRedir/")
        self.assertEqual(status, 302, body)
        location = headers.get("Location")
        self.assertTrue(location, "the browser needs a Location header")

        path = location[location.index("/api/"):]
        status, body, _ = self.request("GET", path)
        self.assertEqual(status, 200, "the Location target must resolve")
        self.assertEqual(body, self.request("GET", "/api/servers/stream/")[1])


class UpstreamOptInTests(unittest.TestCase):
    """The upstream federation must be opt-in."""

    def test_federation_is_off_without_configuration(self):
        import os

        os.environ.pop("NSM_CFX_SERVERLIST", None)
        import importlib

        import upstream_servers

        importlib.reload(upstream_servers)
        self.assertEqual(upstream_servers.UPSTREAM_BASE, "")
        self.assertEqual(upstream_servers.fetch_upstream_entries(), [])
        self.assertIsNone(upstream_servers.upstream_get("1.2.3.4:30120"))
        self.assertIsNone(upstream_servers.upstream_icon("1.2.3.4:30120", "0"))
