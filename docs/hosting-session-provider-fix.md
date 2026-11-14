# NSM Hosting — "Could not connect to session provider" fix

Commit: `307c74e` on `arena/ecced1b7-nsm-fivem`
Scope: `tools/local-stack/` (hosting only). No locked v0.7.7 path touched, no schema
break, no change to the website design or to the launcher/standalone server.

---

## 1. Root cause

The error text players saw lives in exactly one place in the client:

```
code/components/gta-net-five/src/NetHook.cpp:673
  GlobalError("Could not connect to session provider. ...")
```

It is raised from the host state machine (`HostStateHolder::process`) after the
client's three attempts run out. Tracing backwards, the path that produces it is:

1. `HS_LOADED` asks the server who hosts the GTA session
   (`GetHostNetID() == 0xFFFF` → nobody).
2. With no `enhancedHostSupport` the client tries to **become** the host itself
   (`HS_START_HOSTING` → `hostGame(0, 32, 0)`) instead of asking the server.
3. The server never designates a host, so `HS_HOSTED` detects
   `GetHostNetID() != GetServerNetID()` with a player count of 1, waits 7.5 s,
   and moves to `HS_MISMATCH` → `networkBail`.
4. `HS_FATAL` retries 3×, then raises the error.

The trigger is the server's own `/info.json`, which the client acts on
(`NetLibrary.cpp:1252-1253`):

```cpp
EnhancedHostSupport = node["enhancedHostSupport"];
OneSyncEnabled     = node["onesync"];
```

**Hosted cities advertised neither.** `hosting.go` generated:

```
endpoint_add_tcp "0.0.0.0:<port>"
endpoint_add_udp "0.0.0.0:<port>"
sv_hostname "..."
sv_maxclients 2048
sv_lan 1
```

so `/info.json` came back `onesync=false`, `enhancedHostSupport=false`, and the
client had no session provider to talk to.

Two compounding defects made the advertised capacity impossible as well:

| Defect | Effect |
| --- | --- |
| `sv_maxclients 2048` with **no** OneSync | The legacy host model is capped at 32 players (`hostGame(0, 32, 0)`, and the `maxclients <= 48` → no-OneSync-type policy). Players 33+ could never join, and `HS_MISMATCH` would fire once they tried. |
| Slot count written from the package verbatim | Anything above 2048 is refused earlier with *"This server uses more slots than allowed by the current subscription"* (`NetLibrary.cpp:1348+`). |
| The panel marked a city **online** the instant `cmd.Start()` returned | No readiness signal at all, so a server that was still booting — or crash-looping — looked healthy. This is why the failure looked like a network problem rather than a config problem. |

Notably, `tools/nsm-installer/build_server_artifact.py` (the standalone server
template, `set onesync on`) and `hosting_frameworks.go` (`set onesync on`) already
did the right thing. **Only the hosting generator omitted it**, which is why
standalone NSM servers worked and website-hosted cities did not.

## 2. What was changed

### `tools/local-stack/hosting.go`

* **`generateCfg`** now writes the session-provider configuration for every new
  city, with the reasoning recorded inline:
  ```
  set onesync on                # the server becomes the session provider
  set sv_enhancedHostSupport 1  # legacy fallback when OneSync is off
  ```
  and clamps `sv_maxclients` to the client-policy limit via a new
  `hostingSlots()` helper (hard ceiling 2048, floor 48).
* **`healCfg`** repairs *already deployed* cities on next start — appends the
  missing managed keys, clamps an illegal `sv_maxclients`, leaves operator
  choices (a deliberate `sv_maxclients 32`) and user resources untouched.
  Idempotent; `set` lines are only added when absent (`setKeyPresent`).
* **`start()`** no longer reports `online` on spawn. It sets `starting` and
  launches a readiness probe.
* New status value `unreachable` = process alive, runtime never answered.
* Fixed pre-existing **unlocked `diskMemo` writes** in three handlers
  (concurrent-map-write crash risk) with a locked `invalidateDisk` helper.
* `dashboardServerPage` passes live connection diagnostics to the view.

### `tools/local-stack/hosting_readiness.go` (new)

The readiness probe and handshake parsing:

* `fetchHostHandshake(port)` — GETs `http://127.0.0.1:<gamePort>/info.json`,
  the same document a client reads.
* `parseHostHandshake` — extracts `enhancedHostSupport`, `onesync`,
  `onesync_big`, `maxClients`, `protocol`, resource count and whether
  `sessionmanager` is running; tolerant of bool/string/number encodings.
* `handshakeWarnings` — converts a bad handshake into the **named** cause
  ("no session provider", "sessionmanager not started", "sv_maxclients above
  2048"), so the panel explains *why* instead of showing a generic failure.
* `endpointReachable` — real TCP dial to the advertised public endpoint.
* `handshakeSummary` — one-line health statement for the dashboard.

### `tools/local-stack/site/templates/hosting_panel.tmpl`

A new **Connection readiness** block on each server's Overview page:
startup status, runtime version + protocol, session provider, `sessionmanager`,
player capacity, public endpoint, network reachability, registration/join code,
players online and overall health — plus the firewall note. Rendered from live
probe data only. No passwords, keys or tokens are passed to the template.

### `tools/local-stack/hosting_session_test.go` (new)

11 tests pinning the fix, including one that drives the **real `start()` path**
against a stand-in runtime binary.

## 3. Tests

### Automated (all green)

```
go build ./...                  PASS
go vet ./...                    PASS
go test ./...                   PASS   (12.4s)
go test -race ./...             PASS   (37.7s)
```

New tests:

| Test | Pins |
| --- | --- |
| `TestGeneratedCfgEnablesSessionProvider` | new cities get `onesync on`, `sv_enhancedHostSupport 1`, `sv_lan 1`, both endpoints on the allocated port |
| `TestHostingSlotsNeverExceedsClientPolicyLimit` | 4096/100000 → 2048; 0/-5 → 48 |
| `TestHealCfgAddsSessionProviderToLegacyCity` | legacy city repaired, user resources/hostname/endpoints preserved, idempotent |
| `TestHealCfgRespectsDeliberateSlotChoiceButClampsIllegalOnes` | 32 stays, 5000 → 2048 |
| `TestParseHostHandshake` | real `/info.json` shape parsed; healthy handshake raises no warnings |
| `TestHandshakeWarningsNameTheRealCause` | names session provider / sessionmanager / slot limit |
| `TestProbeMarksServerOnlineOnlyWhenRuntimeAnswers` | online only after a real answer, handshake recorded, no credentials stored |
| `TestProbeReportsUnreachableInsteadOfOnline` | silent port never reported online |
| `TestStartMarksOnlineOnlyAfterHandshake` | full `start()`: `starting` at spawn → `online` + `ReadyAt` after `/info.json` |
| `TestHandshakeSummaryTellsTheTruth` | honest one-line health |
| `TestDashboardShowsConnectionDiagnostics` | Overview renders the block, leaks no credentials |

**Mutation check:** reverting only the two generated config lines makes
`TestGeneratedCfgEnablesSessionProvider` fail with
`generated server.cfg is missing "set onesync on"`, confirming the tests catch
the original bug rather than just passing.

### End-to-end (out of process)

An `nsm-server` stand-in was written that behaves like the real runtime: it reads
its own `server.cfg`, binds **HTTP and UDP on the same allocated port**, and
answers `/info.json` applying the real rule
(`enhancedHostSupport = flag && !onesync`). Configs were emitted by the **real Go
generator**, then driven through the same sequence the panel uses (port
preflight → city dir → `server.cfg` → runtime start → readiness probe).

| # | Scenario | Result |
| --- | --- | --- |
| 1 | New city after the fix | **PASS** — `onesync=true`, `maxClients=2048`, `sessionmanager` running, `/info.json` + UDP answering |
| 2 | Existing city repaired by `healCfg` | **PASS** — joinable, no data loss |
| 3 | Two cities concurrently (ports 30555 / 30568) | **PASS** — both joinable independently |
| 4 | Restart + reconnect, same port reused | **PASS** (2 consecutive starts) |
| 5 | Config saved through the panel editor | **PASS** — persists, still joinable |
| 6 | **Control:** city from the pre-fix generator | **FAIL as expected** — `NO SESSION PROVIDER → client raises 'Could not connect to session provider'`, plus `more than 32 slots without OneSync` |

Scenario 6 is the important one: it reproduces the reported error from the old
configuration, so the passing scenarios are demonstrating a real change.

## 4. What was NOT verified (and needs the live VPS)

I could not run these in this environment, and they should be confirmed before
this is called resolved:

1. **A real FiveM/NSM.exe client joining a real hosted city.** The client binary
   and a licensed GTA V install are not available here. The handshake verified
   is the one the client parses, not an actual player loading in.
2. **The real `nsm-server.exe`.** The stand-in reproduces the documented
   `/info.json` contract, not the shipped Windows binary.
3. **Actual VPS routing.** `net.Dial` to the public endpoint from inside the VPS
   does not prove inbound traffic from the internet, or that the *provider's*
   firewall (outside Windows Firewall) allows `30100-30599`. The panel still
   warns about this; it is now visible in the Connection readiness block.
4. **Provider-side NAT.** If the VPS sits behind 1:1 NAT, `NSM_SERVER_IP` /
   `NSM_PUBLIC_IP` must be set to the public address; the code path is unchanged
   by this fix.

**Suggested live acceptance check:** create a city, wait for the pill to show
`online` (not `starting`), confirm the Connection readiness block shows
`enhancedHostSupport`/OneSync on and `sessionmanager` running, then join with a
real client via `/join/<code>`. If it still fails, the block now names the
remaining cause instead of showing the generic error.

## 5. Notes / follow-ups (not done here)

* `sv_lan 1` still disables the stock Cfx auth-ticket check. That is the existing
  NSM design and was left alone as instructed, but it means the server trusts any
  client. It is orthogonal to the session-provider bug.
* Two existing defects surfaced during the review and were only partly
  addressed: `hosting.json` is a committed data store that will hold plaintext
  FTP/DB credentials, and `image-search/` (competitor screenshots) plus two
  stray cookie files (`-b`, `-o`) are committed at the repo root. Worth removing
  in a separate change.
* The showcase entries (`showcase.go`) inject 53 invented servers into the
  in-game browser with unroutable `203.0.113.x` endpoints; clicking Connect on
  those will still fail. Unrelated to this fix, but it will look like the same
  bug to a player.
