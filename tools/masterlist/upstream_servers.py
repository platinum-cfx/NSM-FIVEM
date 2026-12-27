#!/usr/bin/env python3
"""Upstream (Cfx) server-list federation for the NSM masterlist.

NSM runs its own server list, but an NSM client must also be able to find and
join *stock FiveM servers* - those are announced by Cfx's masterlist, not by
ours. This module fetches Cfx's public server list, decodes the protobuf
stream and hands the entries back so the NSM masterlist can merge them into
the responses it serves. The result is a single browser that shows both
networks at once.

Design rules:

* **Fail open.** If Cfx is unreachable or answers with something we do not
  understand, we return an empty list. The NSM-only list keeps working.
* **Never relay player identities.** Cfx's stream carries per-player names and
  identifiers; we decode the counters but drop the player list, so NSM keeps
  its "no player identity is published by the masterlist" stance.
* **Never relay secrets.** A small deny-list of key-bearing server variables is
  stripped from every upstream entry before it is served.

Standard library only (Python 3.8+), like the rest of masterlist.py.
"""

import json
import os
import struct
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

# Base URL of the upstream (Cfx) masterlist. Overridable so the NSM operator
# can point at a mirror, and so the tests can point at a local stub.
UPSTREAM_BASE = os.environ.get("NSM_CFX_SERVERLIST", "").rstrip("/")

# How long a fetched upstream list is reused before it is refreshed.
UPSTREAM_TTL = float(os.environ.get("NSM_CFX_SERVERLIST_TTL", "60"))

# Upstream requests must never stall a client-facing request.
UPSTREAM_TIMEOUT = float(os.environ.get("NSM_CFX_SERVERLIST_TIMEOUT", "10"))

# Server variables that must never be republished by NSM.
SENSITIVE_VARS = (
    "sv_licenseKey",
    "sv_licenseKeyToken",
    "sv_nsmServerKey",
    "sv_nucleusToken",
    "sv_listingToken",
)


# ---------------------------------------------------------------------------
# protobuf decoding
# ---------------------------------------------------------------------------
#
# master.Server { string EndPoint = 1; master.ServerData Data = 2; }
# master.ServerData {
#   int32 svMaxclients = 1; int32 clients = 2; int32 protocol = 3;
#   string hostname = 4; string gametype = 5; string mapname = 6;
#   repeated string resources = 8; string server = 9;
#   repeated master.Player players = 10; int32 iconVersion = 11;
#   map<string,string> vars = 12; bool enhancedHostSupport = 16;
#   int32 upvotePower = 17; repeated string connectEndPoints = 18;
#   int32 burstPower = 19; }


def _read_varint(buf, i):
    result = 0
    shift = 0
    while True:
        if i >= len(buf):
            raise ValueError("truncated varint")
        b = buf[i]
        i += 1
        result |= (b & 0x7F) << shift
        if not b & 0x80:
            return result, i
        shift += 7
        if shift > 63:
            raise ValueError("varint too long")


def _fields(buf):
    """Yield (field number, wire type, value) for every field in a message."""
    i = 0
    n = len(buf)
    while i < n:
        key, i = _read_varint(buf, i)
        field = key >> 3
        wire = key & 7
        if wire == 0:
            value, i = _read_varint(buf, i)
            yield field, wire, value
        elif wire == 1:
            if i + 8 > n:
                raise ValueError("truncated 64-bit field")
            yield field, wire, buf[i:i + 8]
            i += 8
        elif wire == 2:
            length, i = _read_varint(buf, i)
            if i + length > n:
                raise ValueError("truncated length-delimited field")
            yield field, wire, buf[i:i + length]
            i += length
        elif wire == 5:
            if i + 4 > n:
                raise ValueError("truncated 32-bit field")
            yield field, wire, buf[i:i + 4]
            i += 4
        else:
            raise ValueError("unsupported wire type %d" % wire)


def _as_text(raw):
    try:
        return raw.decode("utf-8")
    except UnicodeDecodeError:
        return raw.decode("utf-8", "replace")


def _decode_map_entry(raw):
    key = ""
    value = ""
    for field, wire, val in _fields(raw):
        if wire != 2:
            continue
        if field == 1:
            key = _as_text(val)
        elif field == 2:
            value = _as_text(val)
    return key, value


def decode_server_data(raw):
    """Decode one master.ServerData message into a plain dict."""
    out = {}
    resources = []
    connect_endpoints = []
    vars_ = {}
    for field, wire, val in _fields(raw):
        if wire == 2:
            if field == 4:
                out["hostname"] = _as_text(val)
            elif field == 5:
                out["gametype"] = _as_text(val)
            elif field == 6:
                out["mapname"] = _as_text(val)
            elif field == 8:
                resources.append(_as_text(val))
            elif field == 9:
                out["server"] = _as_text(val)
            elif field == 12:
                key, value = _decode_map_entry(val)
                vars_[key] = value
            elif field == 18:
                connect_endpoints.append(_as_text(val))
            # field 10 (players) is intentionally ignored: NSM does not
            # republish another network's player list.
        elif wire == 0:
            if field == 1:
                out["svMaxclients"] = val
            elif field == 2:
                out["clients"] = val
            elif field == 3:
                out["protocol"] = val
            elif field == 11:
                out["iconVersion"] = val
            elif field == 16:
                out["enhancedHostSupport"] = bool(val)
            elif field == 17:
                out["upvotePower"] = val
            elif field == 19:
                out["burstPower"] = val
    if resources:
        out["resources"] = resources
    if connect_endpoints:
        out["connectEndPoints"] = connect_endpoints
    out["vars"] = {k: v for k, v in vars_.items() if k not in SENSITIVE_VARS}
    return out


def decode_server_stream(raw):
    """Decode a [4-byte LE length][protobuf master.Server] frame stream."""
    entries = []
    i = 0
    n = len(raw)
    while i < n:
        if i + 4 > n:
            raise ValueError("truncated frame header")
        length = struct.unpack_from("<I", raw, i)[0]
        i += 4
        if i + length > n:
            raise ValueError("truncated frame payload")
        payload = raw[i:i + length]
        i += length
        end_point = ""
        data = {}
        for field, wire, val in _fields(payload):
            if wire != 2:
                continue
            if field == 1:
                end_point = _as_text(val)
            elif field == 2:
                data = decode_server_data(val)
        if end_point:
            entries.append((end_point, data))
    return entries


# ---------------------------------------------------------------------------
# fetching + cache
# ---------------------------------------------------------------------------

_cache_lock = threading.Lock()
_cache_entries = []
_cache_loaded_at = 0.0
_cache_error = ""


def _http_get(url, accept=None, timeout=None):
    request = urllib.request.Request(url, method="GET")
    request.add_header("User-Agent", "NSM-Masterlist/1.0")
    if accept:
        request.add_header("Accept", accept)
    with urllib.request.urlopen(request, timeout=timeout or UPSTREAM_TIMEOUT) as response:
        return response.read(), response.geturl(), response.headers


def fetch_upstream_entries(force=False):
    """Return the upstream server list as a list of (endpoint, data) tuples.

    The federation is opt-in: without NSM_CFX_SERVERLIST there is no upstream
    and the NSM-only list is served.
    """
    global _cache_entries, _cache_loaded_at, _cache_error
    if not UPSTREAM_BASE:
        return []
    now = time.time()
    with _cache_lock:
        fresh = (not force) and _cache_entries and (now - _cache_loaded_at) < UPSTREAM_TTL
        if fresh:
            return list(_cache_entries)

    entries = []
    try:
        body, final_url, _headers = _http_get(UPSTREAM_BASE + "/api/servers/streamRedir/")
        # streamRedir answers with a redirect to the real stream; follow it
        # manually so a proxy that rewrites the redirect cannot break us.
        if not body[:1] == b"\x00" and len(body) < 512:
            try:
                body2, final_url2, _h2 = _http_get(final_url)
                if body2:
                    body = body2
                    final_url = final_url2
            except Exception:
                pass
        entries = decode_server_stream(body)
    except (urllib.error.URLError, OSError, ValueError) as exc:
        with _cache_lock:
            _cache_error = str(exc)
        print("[upstream] fetch failed: %s" % exc, flush=True)
        with _cache_lock:
            if _cache_entries:
                # Serve the stale list rather than nothing.
                return list(_cache_entries)
        return []

    with _cache_lock:
        _cache_entries = entries
        _cache_loaded_at = time.time()
        _cache_error = ""
    print("[upstream] %d upstream servers" % len(entries), flush=True)
    return list(entries)


def upstream_get(end_point):
    """Fetch a single upstream server, or None when it is unknown."""
    if not UPSTREAM_BASE:
        return None
    try:
        body, _url, _headers = _http_get(
            UPSTREAM_BASE + "/api/servers/single/" + urllib.parse.quote(end_point, safe=":")
        )
        payload = json.loads(body.decode("utf-8"))
    except Exception:
        return None
    if not isinstance(payload, dict):
        return None
    data = payload.get("Data")
    if not isinstance(data, dict):
        return None
    vars_ = data.get("vars")
    if isinstance(vars_, dict):
        data = dict(data)
        data["vars"] = {k: v for k, v in vars_.items() if k not in SENSITIVE_VARS}
    data.pop("players", None)
    return payload.get("EndPoint") or end_point, data


def upstream_icon(end_point, version):
    """Fetch an upstream server icon, or None when it is unavailable."""
    if not UPSTREAM_BASE:
        return None
    try:
        body, _url, _headers = _http_get(
            UPSTREAM_BASE + "/api/servers/icon/"
            + urllib.parse.quote(end_point, safe=":")
            + "/"
            + urllib.parse.quote(str(version), safe="")
            + ".png"
        )
        return body or None
    except Exception:
        return None


def upstream_status():
    with _cache_lock:
        return {
            "entries": len(_cache_entries),
            "loadedAt": _cache_loaded_at,
            "error": _cache_error,
            "base": UPSTREAM_BASE,
        }
