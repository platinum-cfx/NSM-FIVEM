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

---

# Round 2 — "second person cannot connect" / "FileZilla cannot connect to my own files"

Reported after the round-1 fix shipped. Both reports trace to **one defect**, and
that defect was reproduced before any code was changed.

## 6. Root cause: duplicate hosted-server IDs

`hosting.go` generated every city id as:

```go
ID: fmt.Sprintf("h%d", time.Now().UnixNano()%1e9)
```

with **no uniqueness check anywhere**. Everything about a city is keyed off that
id, in particular:

* `dirOf(s)` = `root/<id>` — the city's directory, `server.cfg` and `resources/`;
* the record looked up by every panel/FTP path (`m.find(id)`);
* the port allocation sequence, so the second city was allocated the *same*
  FTP port and it could not bind (the panel logged a warning and moved on).

The Windows system clock only advances once per **~15.6 ms** tick (the default
`timeBeginPeriod` resolution). Two deploys that land inside the same tick get
the identical `UnixNano()%1e9`. That is not a rare race on a busy panel: two
customers creating a city at roughly the same moment — or one customer
double-submitting — hit it.

Consequences, matching the two reports exactly:

* **Second person cannot connect.** Their city record *is* the first city's
  record at the same directory: the same `server.cfg`, the same game port, the
  same runtime. Starting the second one fails to bind (or starts from the first
  one's config), so the heartbeat/`/info.json` never describes their city and
  the client ends up on the generic session-provider error.
* **"I cannot connect to my own FTP / my files."** The FTP server for that id
  was already running for the first city, so `startFTP` returned early for the
  second — it had no FTP listener of its own at all; and whichever credentials
  were tried were validated against the directory of the *first* city, giving
  `530 login incorrect` or, worse, somebody else's files.

Reproduced (before the fix): five deploys simulated inside one Windows clock
tick produced `COLLISION REPRODUCED: only 1 unique ids for 5 servers`.

A second, independent identity bug in the same file: the FTP login was
`sanitizeFTPUser(u.Username)`, which strips punctuation and falls back to
`nsmuser`. `john.doe` and `johndoe` therefore mapped onto the **same FTP
username**, and any account whose name sanitized to nothing shared `nsmuser`.

## 7. What was changed

`tools/local-stack/hosting.go`

| change | why |
| --- | --- |
| `newServerIDLocked()` — random 10-char id (`h` + the existing `hostRandToken`) checked against every live record **and** against directories that already exist on disk | structurally cannot collide, even for deploys in the same clock tick; never inherits an orphaned directory |
| `uniqueFTPUserLocked()` | two accounts can no longer share an FTP login; a short suffix is added only on a real clash, so existing names are unchanged |
| `reconcileLocked()`, called at the end of `normalizeLocked()` | repairs stores written by the broken version: duplicate ids get a fresh id **and their own directory** (the old directory is copied so the customer keeps their files), duplicate FTP users and duplicate FTP/passive ports are re-allocated, and the FTP listener is restarted on the new port |
| game-port repair now also rewrites `Endpoint` / `JoinCode` | a city whose port changed previously kept advertising the old endpoint, so joins failed |
| `healCfgErr()` (wrapping `healCfg`) | a `server.cfg` that is missing or not writable is now **reported** (console + dashboard note) instead of silently skipped — that city would run but reject every player |
| the readiness probe sets `status = unreachable` when `handshakeWarnings` is non-empty | a process that answers `/info.json` but advertises no session provider is not "online"; the existing pill and readiness panel now say *running but not accepting players* |
| `copyTreeBestEffort()` | supports the one-time directory copy during the id repair |

`tools/local-stack/hosting_ftp.go` (+ `hosting_ftp_oob{,_unix,_windows}.go`)

| change | why |
| --- | --- |
| `SO_OOBINLINE` on the control socket | **FileZilla sends `ABOR` as TCP urgent data.** Go never enables `SO_OOBINLINE`, so the bytes never reached the control loop: cancelling a transfer or a listing hung until the socket died. Verified fixed with a real `ftplib` client (`abort()` → `226 abort successful`). |
| `ABOR` handled (cancels the pending passive listener), plus `ALLO`/`ACCT`/`SMNT` → `200` | clients that probe these no longer get a 502 mid-session |
| passive listener stays open across transfers, and a stale one is dropped on accept failure | one `PASV` reply can serve a batch of transfers; simultaneous sessions in one city no longer crash on the shared data port |
| a failed passive bind now logs the port and the OS error | "connection timed out after login" is diagnosable from the console |
| idle timeout 10 → 30 minutes (`ftpIdleTimeout`) | a user pausing in the FileZilla Site Manager was disconnected mid-session |

`tools/local-stack/site/templates/hosting_panel.tmpl`

* Files tab: states the server, the FTP port, the **passive data port**, the
  correct FileZilla transfer mode (Passive) and encryption setting (explicit FTP
  over TLS if available), and explains that a blocked data port shows up as a
  timeout *after* a successful login.
* Server access tab: shows the game port **and** the FTP host/port/passive port
  as concrete values, so nobody has to guess.

`tools/local-stack/hosting_identity_test.go` (new, 10 tests)

`TestNewServerIDIsUniqueWithinOneWindowsTick`,
`TestNewServerIDAvoidsExistingDirectories`,
`TestFTPUserIsUniqueAcrossAccounts`,
`TestReconcileRepairsDuplicateLegacyIDs`,
`TestReconcileIsIdempotent`,
`TestHealCfgReportsUnwritableConfig`,
`TestHealCfgReportsMissingConfig`,
`TestAllocPortSkipsOccupiedPorts`,
`TestDeployAllocatesDistinctFTPPorts`,
`TestFiveSimultaneousDeploysStaySeparate`,
`TestFilesTabShowsExactFTPTarget`.

## 8. Tests actually run

| test | result |
| --- | --- |
| `go vet ./...` | clean |
| `go test ./...` | **ok** (12 s) |
| `go test -race ./...` | **ok** (37 s) |
| `GOOS=windows go build ./...` | **ok** (new per-OS `SO_OOBINLINE` file compiles on Windows) |
| 5 deploys inside one clock tick | 5 distinct ids, directories, FTP accounts and port sets |
| legacy store with 3 cities sharing one id | repaired: distinct ids/users/ports, oldest record untouched, reconcile idempotent |
| plain FTP, real `ftplib`, two users/two ports | login, `nlst`, `STOR`, `RETR` (identical), `SIZE`, `DELE`, `LIST` — all pass |
| cross-user login (alice's creds on bob's port) | `530 login incorrect` — isolation correct |
| explicit FTPS, real `ftplib` (`AUTH TLS` → `PROT P`) | TLSv1.3, login, `STOR`/`RETR`/`LIST` over TLS — pass |
| `ABOR` as TCP urgent data (real `ftplib.abort()`) | **was: hang/timeout → now: `226 abort successful`** |
| `MODE S` / `STRU F` / `NOOP` | `200` |

## 9. Still not verified (needs the live VPS)

1. A **real FiveM client** joining a real city, and a **second** client joining
   the same city. No client, no GTA V install here. Round 1's handshake evidence
   is unchanged and still applies.
2. The real `nsm-server.exe` on Windows.
3. **Inbound reachability of the FTP passive port** from the internet. The
   panel now names the exact port to open (`TCP <passivePort>`); whether the
   provider firewall allows it can only be confirmed on the box.
4. Whether any **already-broken** store on the live VPS contains duplicate ids.
   If it does, the repair runs automatically on the next panel start and is
   logged as `had a duplicate server id ... reassigned ...` in the panel log —
   that line is the acceptance signal. Take a backup of `hosting.json` and the
   city directories before restarting, because the repair copies the shared
   directory to give the second city its own.

Nothing in this change renames an existing city: the oldest record for each id
keeps its id, directory, credentials and ports.
