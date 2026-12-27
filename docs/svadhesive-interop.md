# `svadhesive` and NSM — cross-network interop

**Status:** implemented on the NSM side (server-list federation + the
`nsm-bridge` FiveM script). The remaining item is the Windows acceptance run
described in [§7](#7-what-still-needs-a-windows-acceptance-run).

---

## 1. What `svadhesive` actually is

`svadhesive` is FiveM's **closed-source server component**. There is no
source for it in this tree, and there never was — upstream keeps `adhesive`
(client) and `svadhesive` (server) private. The open-source repo only ships
a surrogate for the *client* half: `code/components/sticky/`
("Surrogate for private `adhesive` component", `code/components/README.md`).

What the server half owns, as far as this tree shows:

| Responsibility | Where it surfaces in the open-source tree |
| --- | --- |
| Server licence-key validation | `code/components/citizen-server-impl/include/ServerLicensingComponent.h:36` — `LICENSING_EP "https://portal-api.cfx.re/"`, holding the licence key, the *nucleus token* and the *listing token*. |
| Server registration ("nucleus") | `code/components/citizen-server-impl/src/ServerNucleusMock.cpp` — `POST https://cfx.re/api/register/?v=2` with `{token, port, ipOverride}`. |
| Listing the server on the Cfx masterlist | The `listingToken` from the licensing component goes into the heartbeat (`GameServer.cpp:982`); the Cfx masterlist refuses a heartbeat without a valid one. |
| Player-facing identifiers | `code/components/citizen-server-impl/src/LicenseIdentityProvider.cpp` — turns the connect ticket's entitlement hash into the `license:` identifier. |

Two things are **not** `svadhesive`, and it is worth being precise about it:

* the **connect-ticket verification** is open source —
  `code/components/citizen-server-impl/src/InitConnectMethod.cpp:119` fetches
  the ticket public key and `:641` verifies the client's `cfxTicket2` against
  it;
* the **`license:` identifier** is open source too
  (`LicenseIdentityProvider.cpp`); it just needs a ticket to read the
  entitlement hash from.

So the part of `svadhesive` that matters for *players* is the licence /
nucleus / entitlement plumbing that produces a ticket the server will accept.

## 2. What NSM does today instead

The NSM dedicated server deliberately runs **without** `svadhesive`:

* `tools/nsm-installer/build_server_artifact.py:618` removes `svadhesive`
  from `components.json` when the closed-source DLL is not shipped, and
  `:679` asserts it is gone;
* the open-source build scripts do the same when the DLL is absent
  (`code/tools/build/run_postbuild.ps1:173`,
  `code/tools/ci/wsl-build.sh:30`);
* the shipped `server.cfg` sets `sv_lan 1`, which makes
  `InitConnectMethod.cpp` skip ticket verification entirely;
* `AxiomFX-server-impl.dll` is additionally patched so the `cfxTicket2` and
  `sv_lan` gates cannot reject a client (`tools/nsm-installer/build_server_artifact.py`,
  README line 116).

The consequence is deliberate and worth stating plainly: **an NSM-hosted
server authenticates nobody.** There is no ticket check, no `license:`
identifier, no entitlement hash. NSM compensates with its own Keymaster
(`tools/local-stack/keymaster.go`), which proves that a server is *registered
with NSM* — it says nothing about who is playing on it.

## 3. The other direction: an NSM client joining a stock FiveM server

This is the case that made `svadhesive` matter, and it works because of how
the ticket is signed.

A stock FiveM server verifies the client's `cfxTicket2` against the **Cfx
masterlist's** public key:

```cpp
// code/components/citizen-server-impl/src/InitConnectMethod.cpp:119
Instance<HttpClient>::Get()->DoGetRequest(CNL_ENDPOINT "api/ticket/pubkey", ...)
```

`CNL_ENDPOINT` is `https://lambda.fivem.net/` on a stock server. The ticket
itself is RSA-signed by the same authority, so **a ticket can only be issued
by Cfx** — NSM cannot mint one that a stock server accepts.

The NSM client does not need to. The NSM client's route table keeps the
`l` (lambda) route pointed at the real service, through NSM's own proxy:

```go
// tools/local-stack/proxy.go:25
"l": "https://lambda.fivem.net",
```

and the client's binary patch points that route at the NSM host
(`.github/workflows/build-v078-release.yml`, "Point all NSM control/policy/
auth/web routes … to NSM VPS IP"):

```python
b"l": b"http://147.189.174.173/l",
```

So an NSM client asking for a connect ticket reaches
`https://lambda.fivem.net` through NSM, gets a genuine Cfx-signed ticket,
and the stock server's `svadhesive` accepts it exactly as it accepts a
stock FiveM client. The `/l` route is explicitly excluded from the proxy's
response cache (`tools/local-stack/local_api.go:144`,
`isCredentialRoute`), so a ticket is never served stale.

Rockstar ownership validation stays on the real service as well:
`tools/local-stack/restore_auth.py` restores
`https://lambda.fivem.net/api/validate/entitlement` in `legitimacy.dll`
after the URL experiments, and the CI asserts it is present
(`build-v078-release.yml`, "assert b\"https://lambda.fivem.net/api/validate/entitlement\\x00\"").

**Net effect:** an NSM client and a stock FiveM client can be in the same
server at the same time and see each other.

## 4. Making a stock FiveM server show up on the NSM server list

That is the `nsm-bridge` script — [`tools/nsm-bridge/`](../tools/nsm-bridge/).

It is a plain FiveM resource. When it is placed in a stock FiveM server it
posts the same heartbeat shape FXServer posts to its own masterlist, to the
NSM masterlist:

```
POST https://nsmultiplayer.com/api/serverlist/ingress
```

Every 180 seconds. The NSM masterlist registers the server under
`<public ip>:<port>` and it becomes visible in the NSM client and on
`nsmultiplayer.com/servers`.

The script sends no player names, no identifiers, no licence key and no
server key in the payload, and the masterlist strips key-bearing variables
from anything it publishes (`serverDataFromHeartbeat` in
`tools/local-stack/masterlist.go` and `extractHeartbeatServerKey` in
`tools/local-stack/keymaster.go`).

A FiveM server therefore appears on **both** lists at the same time:

* the Cfx masterlist, through the stock FXServer heartbeat (unmodified);
* the NSM masterlist, through `nsm-bridge`.

## 5. Federating the *whole* FiveM server list into the NSM client

`nsm-bridge` covers servers that opt in. To make **every** stock FiveM
server findable from the NSM client, the NSM masterlist now federates Cfx's
public server list into its own:

* `tools/local-stack/upstream_servers.go` (Go, ships in `NSM-Masterlist.exe`)
* `tools/masterlist/upstream_servers.py` (Python, standalone service)

The upstream list is fetched, decoded (protobuf
`[4-byte LE length][master.Server]` frames) and merged into the responses we
serve:

| Endpoint | Behaviour |
| --- | --- |
| `GET /api/servers/streamRedir/` | NSM servers **and** upstream servers, NSM wins on a conflict. |
| `GET /api/servers/stream/` | The same stream, and the target of the `Location` header below. |
| `GET /api/servers/single/<ep>` | NSM entry, else the upstream entry. |
| `GET /api/servers/icon/<ep>/<v>.png` | Proxied from upstream. |
| `GET /runtime/counts.json` | Counts over the merged list. |

Rules, identical in both implementations:

* **Fail open.** If Cfx is unreachable, the NSM-only list is served
  unchanged.
* **No player identities.** The upstream player list is decoded away; only
  the counters are kept.
* **No secrets.** `sv_licenseKey`, `sv_licenseKeyToken`, `sv_nsmServerKey`,
  `sv_nucleusToken` and `sv_listingToken` are stripped from upstream entries.

The upstream base URL is configurable:

```
NSM_CFX_SERVERLIST=https://servers.fivem.net   # Go: -cfx-serverlist
```

**The federation is opt-in and off by default.** Without that setting the
list contains NSM servers only, which is the behaviour NSM shipped with; the
federation is an extra that an operator turns on deliberately.

The website (`/servers`, `/api/servers/live`) keeps showing NSM servers only,
because those pages carry NSM-specific data (upvotes, feature unlocks,
modifications) that an upstream entry does not have.

### 4.1 The `Location` header

The in-game browser does not fetch the server list itself. It calls the
`gsclient:url` NUI RPC, which performs the request in the game process with
`followLocation = false` and returns the response's `Location` header to the
UI:

```cpp
// code/components/nui-gsclient/src/ServerList.cpp
options.followLocation = false;
...
if (auto it = rhl->find("location"); it != rhl->end()) { cb(it->second); return; }
cb("");   // <-- what the masterlist used to produce
```

Answering `200` with the stream in the body and no `Location` header
therefore yields an empty URL and an empty browser. The masterlist now
answers with a real redirect, exactly like Cfx's own masterlist does, and
serves the list from the path it points at:

```
GET /api/servers/streamRedir/  ->  302, Location: https://nsmultiplayer.com/api/servers/stream/
GET /api/servers/stream/        ->  200, application/octet-stream
```

This is the same contract PR #6 documents in `docs/nsm-endpoints.md`
("`GET /api/servers/streamRedir/` … expected response `302` + `Location:
<base>/api/servers/stream/`"). The deployed masterlist had the `200`-without-
`Location` defect, so it has to be redeployed — see §9.

## 6. Mutual visibility — what is and is not covered

| Direction | Status |
| --- | --- |
| NSM client → stock FiveM server | **Works.** Genuine Cfx-signed ticket via the `/l` proxy (§3). |
| NSM client → NSM-hosted server | **Works.** NSM servers accept direct connections (`sv_lan 1`, patched ticket gate). |
| Stock FiveM client → stock FiveM server | **Unchanged.** The stock server keeps its own `svadhesive` and its own masterlist entry. |
| Stock FiveM client → NSM-hosted server | **Not covered.** An NSM-hosted server is not registered with the Cfx masterlist, so it is not in the stock FiveM browser. Listing it there requires a Cfx licence key and the Cfx listing token — i.e. running the real `svadhesive` against `portal-api.cfx.re`, which is exactly what NSM chose not to depend on. |
| Stock FiveM client → a FiveM server that runs `nsm-bridge` | **Works.** The server stays registered with Cfx through its own heartbeat. |

The last row is the practical shape of "both networks can see each other":
a server that opts in with `nsm-bridge` is visible to both networks, and
players from both clients can share it.

## 7. What still needs a Windows acceptance run

Everything above that touches the game itself has to be confirmed on a
Windows machine with GTA V installed, because it cannot be exercised in CI:

1. **NSM client → stock FiveM server.** Open `NSM.exe`, connect to a stock
   server (F8 `connect <ip:port>`, or pick it in the browser), and confirm
   the server accepts the connection and the player appears. The server log
   should show a normal connection, not
   *"No authentication ticket was specified."* or
   *"Ticket authorization failed."*
2. **The NSM browser shows the list.** Confirm the browser renders both NSM
   and FiveM servers, and that the `Location` redirect is followed.
3. **`nsm-bridge` on a live server.** Confirm the heartbeat reaches the
   masterlist, the server appears in the NSM client, and `nsmbridge` prints a
   `200`.

Steps 1 and 2 are the acceptance criteria for "`svadhesive` works with
NSM"; step 3 is the acceptance criterion for the drop-in script.

## 8. Deployment: what has to be updated

Three separate pieces, and they are updated independently:

| Piece | Where it runs | What it needs |
| --- | --- | --- |
| `nsm-bridge` (the script) | on the **owner's** FiveM server | copy `tools/nsm-bridge/` into `resources/`, `ensure nsm-bridge` |
| `NSM-Masterlist.exe` | the NSM VPS (`147.189.174.173` / `nsmultiplayer.com`) | **must be redeployed** — the deployed binary answers `/api/servers/streamRedir/` with `200` and no `Location`, which leaves the in-game browser without a server list. PR #6 lists this as remaining blocker #2. |
| `NSM.exe` (the client) | the player's PC | only if the client-side fixes of PR #6 are wanted; the masterlist change above works with the current client, because the client only reads the `Location` header. |

The owner needs nothing from the NSM side except the masterlist being
up to date: the script posts a heartbeat to
`https://nsmultiplayer.com/api/serverlist/ingress`, which the deployed
masterlist already accepts — the server shows up on the website and in
`/api/servers/live` immediately, and in the **in-game browser** as soon as
the masterlist is redeployed.

To redeploy the masterlist: merge the change, take the new
`NSM-Masterlist.exe` from the release assets, replace the running binary on
the VPS and restart it.

```
https://github.com/platinum-cfx/NSM-FIVEM/releases/download/nsm-v0.8.0-candidate/NSM-Masterlist.exe
```

## 9. Files

| Path | Purpose |
| --- | --- |
| `tools/nsm-bridge/` | The drop-in FiveM script (`fxmanifest.lua`, `bridge.lua`, `config.lua`). |
| `tools/nsm-bridge/README.md` | Owner-facing install and configuration guide. |
| `tools/nsm-bridge/tests/harness.lua` | Runs `bridge.lua` against a stubbed FiveM API. |
| `tools/nsm-bridge/tests/fixtures/heartbeat.json` | The exact payload the script posts. |
| `tools/nsm-bridge/tests/emit_heartbeat.py` | Regenerates the fixture from the script. |
| `tools/nsm-bridge/tests/test_end_to_end.py` | Script → masterlist → server list, end to end. |
| `tools/local-stack/upstream_servers.go` | Upstream (Cfx) server-list federation for `NSM-Masterlist.exe`. |
| `tools/masterlist/upstream_servers.py` | The same for the standalone Python masterlist. |
| `tools/local-stack/masterlist.go` | Merged list, `Location` header, upstream fallback for `single`/`icon`. |
| `tools/local-stack/website.go` | Registers `/api/servers/stream/`. |
| `tools/masterlist/test_nsm_bridge.py` | Python tests for the script payload and the merge. |
| `tools/local-stack/local_api_test.go` | Go tests for the script payload and the merge. |
