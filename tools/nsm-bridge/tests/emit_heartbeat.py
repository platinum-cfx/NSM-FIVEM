"""Regenerates the heartbeat fixture from the real FiveM script.

    python3 tools/nsm-bridge/tests/emit_heartbeat.py

The fixture is the exact payload `bridge.lua` posts to the NSM masterlist.
Both masterlist implementations (Go and Python) are tested against it, so the
script and the masterlists cannot drift apart.

Requires `lupa` (a PyPI wheel that embeds Lua).
"""

import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
BRIDGE = os.path.join(os.path.dirname(HERE), "bridge.lua")
HARNESS = os.path.join(HERE, "harness.lua")
FIXTURE = os.path.join(HERE, "fixtures", "heartbeat.json")


def _lua_table_to_python(value):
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


def script_heartbeat():
    from lupa import LuaRuntime

    runtime = LuaRuntime(unpack_returned_tuples=True)
    runtime.globals().BRIDGE_SCRIPT = BRIDGE
    runtime.execute(open(HARNESS, encoding="utf-8").read())
    return _lua_table_to_python(runtime.globals().HARNESS_HEARTBEAT)


def main():
    heartbeat = script_heartbeat()
    os.makedirs(os.path.dirname(FIXTURE), exist_ok=True)
    with open(FIXTURE, "w", encoding="utf-8") as handle:
        json.dump(heartbeat, handle, indent=2, sort_keys=True)
        handle.write("\n")
    print("wrote", FIXTURE)


if __name__ == "__main__":
    sys.exit(main())
