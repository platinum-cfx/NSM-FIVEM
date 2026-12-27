# `nsm-bridge` — put a FiveM server on the NSM server list

A drop-in FiveM resource that registers **your normal FiveM server** on the
NSM (New State Multiplayer) server list, so it shows up in the NSM client
(`NSM.exe`) and on <https://nsmultiplayer.com/servers>.

Your server keeps running as a stock FiveM server: same licence key, same
`svadhesive`, same scripts, same players. It simply becomes visible to the
NSM network as well, and NSM clients can join it.

---

## Install

1. Copy the `nsm-bridge` folder into your FiveM server's `resources/`
   directory, so you end up with `resources/nsm-bridge/fxmanifest.lua`.
2. Add it to your `server.cfg`:

   ```cfg
   ensure nsm-bridge
   ```

3. (Recommended) Get a server key from <https://nsmultiplayer.com/keymaster>
   and put it in `server.cfg`:

   ```cfg
   set nsm_server_key "nsm_srv_................"
   ```

   The key is only needed when the NSM masterlist runs in `-require-keys`
   mode. It is sent in the `Authorization` header and is **never** published
   in the server list.

4. Restart the server. The console prints:

   ```
   [nsm-bridge] registered with the NSM server list (auto:30120)
   ```

Within a minute the server appears in the NSM client and on the website.

## Configuration

Everything is optional; the defaults work for a normal server.

| Convar (`server.cfg`) | `config.lua` key | Default | Meaning |
| --- | --- | --- | --- |
| `nsm_masterlist` | `masterlist` | `https://nsmultiplayer.com` | Which NSM masterlist to register with. |
| `nsm_server_key` | `serverKey` | *(empty)* | `nsm_srv_…` key from the Keymaster. |
| `nsm_interval` | `interval` | `180` | Seconds between heartbeats (clamped to 30–240). |
| `nsm_ip_override` | `ipOverride` | *(empty)* | Public IPv4. Leave empty to let the masterlist use the address your request came from. |
| `nsm_port` | `port` | `0` | Game port. `0` = detect from `endpoint_add_tcp` / `endpoint_add_udp`. |
| `nsm_extra_tags` | `extraTags` | *(empty)* | Extra tags appended to your `tags`. |
| `nsm_private` | `private` | `false` | Hide the server from the public browser. |

Convar values always win over `config.lua`.

Console command:

```
afx> nsmbridge
```

prints the masterlist, the result of the last heartbeat and when the next one
is due.

---

## What it sends

A single `POST` to `<masterlist>/api/serverlist/ingress`, every 180 seconds,
in the same shape the FXServer uses for its own masterlist:

```json
{
  "port": 30120,
  "listingToken": "",
  "ipOverride": "",
  "private": false,
  "fallbackData": {
    "players": [],
    "info":    { "version": "1.0.0", "resources": ["..."], "vars": { "...": "..." } },
    "dynamic": { "clients": 3, "svMaxclients": 48, "hostname": "My FiveM Server", "vars": { "...": "..." } }
  }
}
```

Deliberately **not** sent:

* player names and identifiers — only the player count is published, matching
  NSM's rule that the masterlist never publishes player identity;
* your licence key, your `sv_licenseKeyToken` and the NSM server key — the
  masterlist strips those from anything it publishes, and the script does not
  put them in the payload in the first place.

## Requirements

* The NSM masterlist must be up to date. Older builds answer the server-list
  endpoint without a `Location` header, which leaves the **in-game** browser
  empty even though your server is listed on the website. See
  [`docs/svadhesive-interop.md`](../../docs/svadhesive-interop.md#8-deployment-what-has-to-be-updated).

* The game port must be reachable from the internet (UDP + TCP 30120 by
  default) — that is true for any server that is already listed on the Cfx
  masterlist.
* `PerformHttpRequest` must be able to reach the NSM masterlist. If the
  server has no outbound internet access, the script logs the failure and
  retries; nothing else breaks.

## Troubleshooting

| Symptom | Cause |
| --- | --- |
| `the NSM masterlist rejected this server: HTTP 401` | The `nsm_server_key` is missing, malformed, expired or revoked. Issue a new one at <https://nsmultiplayer.com/keymaster>. |
| `HTTP 403 ... endpoint_owned_by_another_account` | Another NSM account already registered this endpoint. Use a key from the account that owns it. |
| `heartbeat failed: HTTP 400` | The payload was rejected — usually a wrong `ipOverride`. Leave it empty unless you really need it. |
| The server is listed but clients cannot connect | The game port is not reachable. The masterlist is fine; the network path is not. |
| The server is on the website but not in the NSM **browser** | The NSM masterlist is an old build: `/api/servers/streamRedir/` must answer with a redirect. See the deployment note above. |

## Development

The script is covered by a Lua harness that runs it against a stubbed FiveM
API and checks the heartbeat it produces, plus an end-to-end test that posts
that heartbeat to the masterlist and reads the server list back:

```bash
python3 -m unittest discover -s tools/nsm-bridge/tests -v
```

The harness needs a Lua interpreter — `pip install lupa` (a wheel that
embeds Lua) is enough, a `lua`/`luajit` binary on `PATH` also works.

`tests/fixtures/heartbeat.json` is the exact payload the script sends. Both
masterlist implementations are tested against it, so the script and the
masterlists cannot drift apart. Regenerate it after changing the payload:

```bash
python3 tools/nsm-bridge/tests/emit_heartbeat.py
```

## How this fits with `svadhesive`

A stock FiveM server runs the closed-source `svadhesive` component, and that
component — not this script — is what validates the players who connect.
`nsm-bridge` does not touch authentication, licensing or entitlement in any
way: an NSM client joining your server is validated by your server's own
`svadhesive` exactly like any other client.

See [`docs/svadhesive-interop.md`](../../docs/svadhesive-interop.md) for the
full picture.
