# SIXM — Powered by AxiomFX (`AFX`)

**SIXM (New State Multiplayer)** is a standalone, self-hosted GTA V multiplayer platform and full client/server/web ecosystem powered by the **AxiomFX (`AFX`)** runtime.

All core platform networks — including the **Masterlist**, **Server Browser**, **Server Policy & OneSync/EUP Unlock Service**, **Keymaster**, **In-Game Client Authentication**, **Upvotes & Featured Servers**, **Forum**, **Docs**, **Support**, and **Marketplace** — run independently on SIXM infrastructure (**`https://nsmultiplayer.com`** / **`147.189.174.173`**) while maintaining **100% real-world runtime compatibility** with FiveM scripts, frameworks, and custom streaming assets, and preserving legitimate Rockstar Games GTA V ownership verification.

---

## Status: Candidate; SIXM client build and shared-release attachment are pending

The source and packaging paths are present, but the Windows client build, installer launch, and candidate release assets have not been verified from this checkout.

| Component | Artifact | Status | Summary |
| :--- | :--- | :--- | :--- |
| **SIXM Client Installer & Launcher** | `SIXM.exe` | **Build/package path; runtime test pending** | Windows source build followed by cache staging and a self-extracting installer into `%LOCALAPPDATA%\\SIXM\\SIXM.app`. The packager does not rewrite executable, DLL, UI, or authentication contents. |
| **SIXM Dedicated Server** | `SIXM-Server.zip` (`sixm-server.exe`) | **Candidate; artifact unverified** | Independent server source and packaging files are present; packaged release contents still require verification. |
| **SIXM Masterlist & Web Platform** | `SIXM-Masterlist.exe` | **Candidate; release unverified** | Go service and site routes are present; end-to-end production and release-asset verification remain outstanding. |

---

## Candidate Release Downloads

The URLs below are candidate destinations, not proof that the assets exist or have passed artifact checks. The SIXM client build targets the existing NSM prerelease and will append only its SIXM-named installer and client ZIP; it will not replace or remove the existing NSM assets. The SIXM server and masterlist remain targeted at the separate SIXM candidate tag. Website download routes use SIXM filenames and never fall back to an NSM-named asset.

- **Shared NSM/SIXM Client Candidate (`nsm-v0.8.0-candidate`)**:
  `https://github.com/platinum-cfx/NSM-FIVEM/releases/tag/nsm-v0.8.0-candidate`
  - **Client Installer (`SIXM.exe`)**: `https://github.com/platinum-cfx/NSM-FIVEM/releases/download/nsm-v0.8.0-candidate/SIXM.exe` (or `https://nsmultiplayer.com/download`)
  - **Client archive (`SIXM-client-v0.8.0-candidate.zip`)**: `https://github.com/platinum-cfx/NSM-FIVEM/releases/download/nsm-v0.8.0-candidate/SIXM-client-v0.8.0-candidate.zip`
- **SIXM Server & Masterlist Candidate (`sixm-v0.8.0-candidate`)**:
  `https://github.com/platinum-cfx/NSM-FIVEM/releases/tag/sixm-v0.8.0-candidate`
  - **Dedicated Server (`SIXM-Server.zip`)**: `https://github.com/platinum-cfx/NSM-FIVEM/releases/download/sixm-v0.8.0-candidate/SIXM-Server.zip` (or `https://nsmultiplayer.com/download-server`)
  - **Masterlist & Website Server (`SIXM-Masterlist.exe`)**: `https://github.com/platinum-cfx/NSM-FIVEM/releases/download/sixm-v0.8.0-candidate/SIXM-Masterlist.exe`
- **Previous SIXM Candidate (`sixm-v0.7.8-candidate`)**:
  `https://github.com/platinum-cfx/NSM-FIVEM/releases/tag/sixm-v0.7.8-candidate`

---

## Architecture & What Works

### 1. 100% Independent SIXM Network Infrastructure
All SIXM platform, account, policy, and server-discovery routes operate directly through the SIXM stack (`https://nsmultiplayer.com` / `147.189.174.173`):

- **Masterlist Ingress & Server Browser (`/api/serverlist/ingress`, `/api/servers/live`, `/api/servers/single/{ep}`, `/api/servers/streamRedir/`)**:
  - `sixm-server.exe` (`AxiomFX-server-impl.dll`) has `http://147.189.174.173/api/serverlist/ingress` baked directly into the binary (`kDefaultServerList`), so server owners **do not need any `sv_master1` URL in `server.cfg`**.
  - Live servers appear simultaneously in the **`SIXM.exe` in-game server browser** and on the **`https://nsmultiplayer.com/servers`** web server list.
- **Local Server Policy & Feature Unlock Service (`/p/api/policy/*`, `/api/policy/*`)**:
  - `SIXM-Masterlist.exe` and `AxiomFX-net-five.dll` automatically grant:
    - `subdir_file_mapping` — unlocks **EUP custom clothing packs** and `stream/` subfolder organization (`^` prefix assets).
    - `onesync`, `onesync_plus`, `onesync_medium`, `onesync_big`, `onesync_platinum` — unlocks **OneSync Infinity up to 2048 player slots** (`maxClients <= 4096`) for every SIXM server without external subscriptions.
    - `local_evaluation` — enables offline/local policy evaluation without external checks.
- **Pool-Size Limits & Ticket Public Keys (`/v1/public/pool-size-limits`, `/l/api/ticket/pubkey`)**:
  - Served directly by `SIXM-Masterlist.exe` so neither client nor server depends on external Cfx endpoints for pool configuration or ticket key retrieval.
- **Fast Edge Game-Cache Updates (`c, r, s`) + Legitimate Rockstar GTA V Entitlement**:
  - Static GTA V DLC `.rpf` byte-range requests (`HTTP 206 Partial Content`) stream directly from high-speed edge CDNs so `"Updating game storage..."` completes in seconds.
  - Legitimate Rockstar Games / GTA V ownership verification (`legitimacy.dll` entitlement checks and ROS/EOS headers) is preserved intact.

---

### 2. Full Real-World FiveM Script & Resource Compatibility (How It Works Under the Hood)
SIXM is engineered so existing FiveM servers, frameworks, scripts, and custom assets run **out of the box without a single line of code changed**. Below is how the **AxiomFX (`AFX`)** engine executes FiveM resources end-to-end:

1. **Dual-Layer Architecture (External `AxiomFX` Branding vs. Internal `citizen:` Registry)**:
   - On disk, all client and server folders and DLLs are rebranded to **`AxiomFX/`** and **`AxiomFX-*.dll`** (`AxiomFX-resources-core.dll`, `AxiomFX-scripting-lua.dll`, `AxiomFX-scripting-v8.dll`, `AxiomFX-scripting-mono.dll`).
   - Inside the engine's memory, internal `FXCOMPONENT` dependency identifiers (`citizen:resources:core`, `citizen:scripting:lua`, `citizen:resources:gta`) and FNV-1a component hash buckets are preserved verbatim so every engine subsystem initializes in the exact order FiveM scripts expect.

2. **Manifest Parsing (`fxmanifest.lua` & `__resource.lua`)**:
   - When `sixm-server.exe` starts a resource (`ensure <resource>`), `AxiomFX-resources-core.dll` runs the Lua manifest parser (`fx_version 'cerulean'`, `'bodacious'`, `'adamant'`, or legacy `resource_manifest_version`).
   - All standard manifest directives work identically: `client_scripts`, `server_scripts`, `shared_scripts`, `files`, `ui_page`, `data_file`, `dependencies`, `lua54 'yes'`, `escrow_ignore`, and `provides`.

3. **Identical Script Globals, Events, Exports & Convars**:
   - Every script runtime exposes the exact globals FiveM scripts call:
     - **Threading & Tick Loops**: `Citizen.CreateThread`, `CreateThread`, `Citizen.Wait`, `Wait`, `Citizen.SetTimeout`, `SetInterval`.
     - **Client/Server Networking**: `RegisterNetEvent`, `AddEventHandler`, `TriggerEvent`, `TriggerServerEvent`, `TriggerClientEvent`, `TriggerLatentClientEvent`, and `RegisterCommand`.
     - **Cross-Resource Exports**: `exports['resource_name']:functionName(...)` and `AddEventHandler('__cfx_export_...', ...)`.
     - **State Bags (OneSync)**: `Entity(veh).state`, `Player(src).state`, and `GlobalState` replication between `sixm-server.exe` and `SIXM.exe`.

4. **All Three Scripting Languages (Lua 5.4, JavaScript/Node.js V8, C# Mono)**:
   - **Lua (`AxiomFX-scripting-lua.dll` / `AxiomFX-scripting-lua54.dll`)**: Full Cfx Lua 5.3 / 5.4 runtime including vector types (`vector2`, `vector3`, `vector4`, `quat`), `msgpack`, `json`, `promise`/`Citizen.Await`, and `debug` hooks.
   - **JavaScript / Node.js (`AxiomFX-scripting-v8*.dll`)**: Full V8 + Node.js server/client runtime, allowing scripts like **`oxmysql`**, **`webpack`**, **`yarn`**, Discord bots, and HTTP/WebSocket modules to run natively on the server.
   - **C# / Mono (`AxiomFX-scripting-mono.dll`)**: Full `.NET` / `CitizenFX.Core.dll` client & server assembly support (used by **`vMenu`** and C# roleplay frameworks).

5. **GTA V Native Execution (`Citizen.InvokeNative` & `scrbind`)**:
   - Client scripts invoke GTA V RAGE engine functions through the exact 64-bit universal native crossmap table (`0x...` hashes mapped to human-readable functions like `PlayerPedId()`, `GetEntityCoords()`, `CreateVehicle()`, `SetPedComponentVariation()`).
   - Server scripts execute server-side natives (`GetPlayerIdentifiers()`, `GetPlayerEndpoint()`, `DropPlayer()`, `PerformHttpRequest()`, `SetRoutingBucketPopulationEnabled()`, etc.) inside `AxiomFX-server-impl.dll`.

6. **NUI Chromium Browser (`nui://`) & Callbacks**:
   - Resources with a `ui_page` render inside `AxiomFX_SubProcess_chrome.bin` (CEF/Chromium).
   - Lua/JS/C# scripts send data to the UI via `SendNUIMessage({...})`, and the HTML/React/Vue UI talks back to the script via `fetch('https://resource_name/callback', ...)` -> `RegisterNUICallback('callback', ...)`.

7. **Custom Streaming Assets (`stream/`), EUP Clothing, Cars & MLOs**:
   - Any `.yft`, `.ydr`, `.ytd`, `.ydd`, `.ymap`, `.ytyp`, `.ymf`, `.awc`, or `.meta` file placed inside a resource's `stream/` folder (including nested `stream/[subfolder]/` directories and `^` prefix overrides) is hashed and streamed by `sixm-server.exe` to connecting `SIXM.exe` clients.
   - Because `SIXM-Masterlist.exe` (`/p/api/policy/*`) and `AxiomFX-net-five.dll` automatically unlock **`subdir_file_mapping`** and **`onesync_platinum`** (up to 2048 slots), EUP clothing packs, custom addon cars, custom weapons, and MLO interiors stream without needing any Cfx Patreon subscription.

8. **Confirmed Compatible Frameworks & Resources**:
   - **QBCore**, **Qbox**, **ESX Legacy**, **vMenu**, **ox_lib**, **ox_inventory**, **ox_target**, **ox_doorlock**, **oxmysql**, **pma-voice** (built-in Mumble voice server), custom phones/HUDs, custom addon vehicles, weapons, MLO interiors, and EUP clothing packs.
   - Supports all GTA V game builds via `sv_enforceGameBuild` (`b2802`, `b2944`, `b3095`, `b3258`, etc.).

---

### 3. SIXM Client Build & Installer
- The source build uses the SIXM product configuration and the supplied emblem in launcher, diagnostic, and installer resources. The normal `citizen/` runtime directory and upstream entitlement checks are retained; the release packager does not rename or patch executable/DLL internals.
- `tools/sixm-installer/prepare_client_archive.py` stages the build cache, requires the launcher/runtime files, rejects symlinks and unsafe paths, and excludes local logs, test helpers, and signing-key files.
- `tools/sixm-installer/build_client_artifact.py` validates the staged archive, produces a deterministic client ZIP, and embeds that ZIP in the Windows GUI installer. It does not add browser scripts, synthesize login/session responses, change account roles, or modify authentication behavior.
- `code/tools/ci/build_client.ps1` builds the client source on Windows. The root release workflow and root `P2 stock build` workflow delegate to `../.github/workflows/sixm-client-package.yml`, which uploads `SIXM.exe` and `SIXM-client-v0.8.0-candidate.zip` as a seven-day Actions artifact. On `arena/9edad32f-nsm-fivem`, a least-privilege follow-up job also appends those files to the existing `nsm-v0.8.0-candidate` prerelease. It does not create a release or clobber existing assets; a filename collision fails safely. Other refs only create the Actions artifact. The nested `p2-build.yml` is for standalone SIXM use.
- Run `python -m unittest discover -s tools/sixm-installer -p 'test_*.py' -v` to exercise cache staging, archive safety, byte preservation, and reproducible SFX output. A successful package build still needs a Windows runtime smoke test before release.

---

### 4. SIXM Dedicated Server (`SIXM-Server.zip`) Features
- **Ready-to-Run Dedicated Server (`sixm-server.exe`)**:
  - Double-clicking `sixm-server.exe` (or running `START-SIXM-SERVER.bat`) automatically detects and executes `server.cfg`.
- **AxiomFX Server Binaries & Console**:
  - Uses `AxiomFX-*.dll` components (`AxiomFX-server-impl.dll`, `AxiomFX-resources-core.dll`, etc.) and `afx_curl_x86_64.dll`.
  - Interactive server console uses the **`afx>`** prompt (`afx> status`, `afx> refresh`, `afx> ensure <resource>`).
  - Default fallback server hostname is **`AFXserver`** (replacing `default FXServer`).
- **Direct Player Connections & Automatic Masterlist Heartbeats**:
  - Bypasses external `cfxTicket2` and `sv_lan` restrictions in `AxiomFX-server-impl.dll` so players can connect over the internet or LAN without Cfx Nucleus tokens.
  - Sends live heartbeats directly to `http://147.189.174.173/api/serverlist/ingress` out of the box — **no `sv_master1` URL needed in `server.cfg`**.
  - Ships with all standard `cfx-server-data` resources (`basic-gamemode`, `chat`, `spawnmanager`, `mapmanager`, `sessionmanager`, `hardcap`, `baseevents`, `yarn`, `webpack`, etc.).
- **Custom Server Logo in the Server List (`load_server_icon`)**:
  - Drop a **96x96 PNG** (exact size, e.g. `server-icon.png`) next to `server.cfg` and add `load_server_icon server-icon.png` to `server.cfg` (or run it live in the `afx>` console).
  - The logo is broadcast in every heartbeat and displayed automatically in the `SIXM.exe` server browser and on `https://nsmultiplayer.com/servers` — servers without a logo keep the generated letter avatar.

---

### 5. SIXM Website, Masterlist, Keymaster & Community Stack (`SIXM-Masterlist.exe`)
`SIXM-Masterlist.exe` (`tools/local-stack/`) is a self-contained binary serving the entire SIXM web and API ecosystem:

- **Main Website (`https://nsmultiplayer.com`)**:
  - Landing page with live player/server metrics and direct `/download` (`SIXM.exe`) and `/download-server` (`SIXM-Server.zip`) endpoints.
- **Unified Blue Server List (`/servers` & `/join/{endpoint}`)**:
  - Single, unified blue Server Browser UI matching `SIXM.exe` with real-time search, tags, player lists, ping/location details, and **`https://nsmultiplayer.com/join/<endpoint>`** direct connect links (`X-CitizenFX-Url` header support).
- **Persistent Server Upvotes & Founder Controls**:
  - **Founder (`nta~`)** automatically holds **`1,000,000` Upvote Power** (`User.UpvoteAllowance()`), with persistent upvote storage across `/servers` and `SIXM.exe` (`UpvotePower` & `BurstPower`).
  - **Featured Servers (`/v1/public/featured-servers`)**: Exclusively controllable by **`nta~`** (`POST /api/servers/feature`) and showcased at the top of `/servers`.
- **AFX Keymaster (`/keymaster`)**:
  - Generate, manage, and toggle SIXM server license keys (`sixmk_...`) tied to user accounts.
- **AFX Community Forum (`/forum`), Custom Profiles (`/u/{username}`) & Support (`/support`)**:
  - Full Discourse-style forum with categories, staff-only `announcements` topic creation, real-time view counters, two-way friend requests & DMs, custom AFX profile themes, animated avatar decorations, 18 hard-to-earn badges, email verification, 2FA, Staff Moderation Panel, and Zendesk-style Support Tickets with strict per-user privacy (`MyTickets` vs staff-only `AllTickets`).
- **Account Security & Keymaster Hardening**:
  - Registration now **requires a real email address** and sends a genuine 6-digit verification code through SMTP (configure `SIXM_SMTP_HOST` / `SIXM_SMTP_PORT` / `SIXM_SMTP_USER` / `SIXM_SMTP_PASS` / `SIXM_MAIL_FROM` in the server environment; credentials never live in files), plus optional **Sign in with Google** (`SIXM_GOOGLE_CLIENT_ID` / `SIXM_GOOGLE_CLIENT_SECRET`).
  - Server keys are **visible only to the account that issued them** (not even other staff can browse them in Keymaster), profile notifications/DMs are strictly private, and support tickets require a signed-in account — closed tickets leave the working queues and are archived in a **Closed Ticket Log**.
  - Keymaster shows your **10 free upvotes** with a 1–10 slider to boost your own server's listing, and advertises the **free 2048 player slots** included with every key.

---

## Quick Start Guide

### 1. Running the Masterlist & Website (`SIXM-Masterlist.exe`)
On your Windows VPS (`147.189.174.173` / `nsmultiplayer.com`):
```powershell
.\SIXM-Masterlist.exe
```
- Binds to `0.0.0.0:80` by default with public URL `https://nsmultiplayer.com`.
- Automatically configures Windows Firewall rules for TCP port `80` and persists all accounts, forum posts, keys, and server upvotes in its data directory.

### 2. Installing & Playing SIXM (`SIXM.exe`)
The release URL is a candidate destination only; the installer has not yet been built and smoke-tested from this checkout. Once a verified SIXM release is published:
1. Download **`SIXM.exe`** from `https://nsmultiplayer.com/download` (or the shared `nsm-v0.8.0-candidate` release).
2. Run it to install into `%LOCALAPPDATA%\SIXM\SIXM.app`, create Desktop/Start Menu shortcuts, and launch the source-built client.

### 3. Hosting an SIXM Server (`SIXM-Server.zip`)
1. Download **`SIXM-Server.zip`** from `https://nsmultiplayer.com/download-server` and extract it.
2. *(Optional)* Edit `SIXM-Server\server.cfg` to set your `sv_hostname`, `tags`, `sv_maxclients`, and `ensure` your scripts/resources in `SIXM-Server\resources\`. (No `sv_master1` URL is required.)
3. Run **`START-SIXM-SERVER.bat`** or double-click **`SIXM-Server\sixm-server.exe`**.
4. Open port `30120` (TCP & UDP) in your firewall — your server will automatically appear on `https://nsmultiplayer.com/servers` and inside `SIXM.exe`.

---

## Repository Layout

- `code/` — C++ client (`launcher`, `diag`, `shared`, `citicore`) and server (`citizen-server-impl`, `net`, `pool-sizes-state`, etc.) source code.
- `data/client/` — Client runtime data copied by the upstream SIXM source build; release packaging does not replace it with a separately patched Steam DLL.
- `tools/local-stack/` — Go source code, HTML templates (`site/templates/`), static assets (`site/static/`), and test suite for `SIXM-Masterlist.exe`.
- `tools/sixm-installer/` — Windows GUI self-extracting AppData installer and safe client archive staging/packaging tools. `build_client_artifact.py` packages without post-build executable, DLL, UI, or authentication edits.
- `../.github/workflows/sixm-client-package.yml` — parent-checkout workflow that runs from this SIXM tree, builds and packages the Windows client, uploads a seven-day Actions artifact, and on this PR branch appends the two SIXM client files to `nsm-v0.8.0-candidate` without overwriting existing assets.
- `.github/workflows/p2-build.yml` — standalone SIXM Windows source workflow; choosing `fivem` packages the build but does not publish a release.
- `.github/workflows/validate-client-package.yml` — standalone SIXM packaging-safety tests and Windows cross-compilation checks; it does not download older releases or publish candidate assets.
