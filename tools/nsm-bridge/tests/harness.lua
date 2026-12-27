-- nsm-bridge test harness
-- =======================
--
-- Runs bridge.lua against a stubbed FiveM server API and checks the heartbeat
-- it produces. Run it with any Lua 5.3+ interpreter:
--
--     lua tools/nsm-bridge/tests/harness.lua
--
-- The stubs cover exactly the API surface bridge.lua uses, so a change that
-- breaks the payload fails here instead of on a live server.

-- Path to bridge.lua. Override with BRIDGE_SCRIPT when the harness is not
-- started from its own directory.
local function resolveScript()
    if BRIDGE_SCRIPT and BRIDGE_SCRIPT ~= '' then
        return BRIDGE_SCRIPT
    end
    local fromArg = (arg and arg[0]) or 'tests/harness.lua'
    return (fromArg:gsub('tests[/\\]harness%.lua$', 'bridge.lua'))
end

local SCRIPT = resolveScript()
local RESOURCE = 'nsm-bridge'

-- ---------------------------------------------------------------------------
-- stubs
-- ---------------------------------------------------------------------------

local convars = {
    sv_hostname = 'My FiveM Server',
    sv_projectName = 'My FiveM Server',
    sv_projectDesc = 'A stock FiveM server',
    sv_maxclients = '48',
    sv_pureLevel = '0',
    locale = 'en-US',
    gametype = 'Freeroam',
    mapname = 'Los Santos',
    onesync = 'on',
    sv_enhancedHostSupport = 'true',
    tags = 'roleplay,freeroam',
    endpoint_add_tcp = '0.0.0.0:30120',
    endpoint_add_udp = '0.0.0.0:30120',
    version = '1.0.0',
}

local captured = {}

function GetCurrentResourceName() return RESOURCE end

function GetConvar(name) return convars[name] end

function GetConvarInt(name, default)
    local value = tonumber(convars[name])
    if value == nil then return default end
    return value
end

function GetNumResources() return 4 end

function GetResourceName(index)
    local names = { 'chat', 'mapmanager', 'nsm-bridge', 'spawnmanager' }
    return names[index + 1]
end

function GetNumPlayers() return 3 end

function GetGameTimer() return 123456 end

-- The harness collects its report in HARNESS_OUTPUT so a test runner can
-- read it, and also prints it for a human running the file directly.
HARNESS_OUTPUT = {}

local realPrint = print

local function emit(line)
    HARNESS_OUTPUT[#HARNESS_OUTPUT + 1] = line
    realPrint(line)
end

function print(...) end

function AddEventHandler() end

function RegisterCommand() end

-- json.encode is stubbed with identity so the harness can inspect the table
-- that would have been serialised.
json = { encode = function(value) return value end }

-- The config the harness hands to the script. Both ways of reading it are
-- exercised: 'resource' uses FiveM's LoadResourceFile (what a real server
-- does), 'loadfile' uses the plain Lua fallback.
local CONFIG_SOURCE = [[
return {
    masterlist = 'https://nsmultiplayer.com',
    serverKey = 'nsm_srv_0123456789abcdef.0123456789abcdef0123456789abcdef0123456789abcdef',
    interval = 180,
    ipOverride = '',
    port = 0,
    extraTags = 'fivem',
    private = false,
}
]]

local CONFIG_MODE = BRIDGE_CONFIG_MODE or 'resource'

local realLoadfile = loadfile
function loadfile(path)
    if path:match('config%.lua$') then
        return function()
            return assert(load(CONFIG_SOURCE, '@config.lua'))()
        end
    end
    return realLoadfile(path)
end

if CONFIG_MODE == 'resource' then
    function LoadResourceFile(resource, file)
        if resource == RESOURCE and file == 'config.lua' then
            return CONFIG_SOURCE
        end
        return nil
    end
end

function PerformHttpRequest(url, callback, method, body, headers)
    captured.url = url
    captured.method = method
    captured.body = body
    captured.headers = headers
    -- The real callback is asynchronous; the harness never invokes it.
end

-- Run the resource's main loop exactly once: the heartbeat is sent before the
-- first wait, and the wait raises a sentinel that stops the loop.
Citizen = { Wait = function() error('__stop__', 0) end }
function CreateThread(fn)
    local ok, err = pcall(fn)
    if not ok and tostring(err) ~= '__stop__' then
        error(err, 0)
    end
end

-- ---------------------------------------------------------------------------
-- run
-- ---------------------------------------------------------------------------

local chunk = assert(realLoadfile(SCRIPT))
chunk()

-- ---------------------------------------------------------------------------
-- checks
-- ---------------------------------------------------------------------------

local failures = 0

local function check(what, condition, detail)
    if condition then
        emit(string.format('  ok   %s', what))
    else
        failures = failures + 1
        emit(string.format('  FAIL %s%s', what, detail and (': ' .. tostring(detail)) or ''))
    end
end

emit('nsm-bridge harness')

check('a heartbeat was sent', captured.body ~= nil)
if not captured.body then
    emit('  FAIL no request captured')
    HARNESS_REPORT = table.concat(HARNESS_OUTPUT, '\n')
    os.exit(1)
end

local hb = captured.body
-- Exposed so a test runner can post the exact payload the script produces.
HARNESS_HEARTBEAT = hb

check('method is POST', captured.method == 'POST', captured.method)
check('url targets the masterlist ingress',
    captured.url == 'https://nsmultiplayer.com/api/serverlist/ingress', captured.url)
check('the server key travels in the Authorization header',
    captured.headers['Authorization'] == 'Bearer ' ..
    'nsm_srv_0123456789abcdef.0123456789abcdef0123456789abcdef0123456789abcdef',
    captured.headers['Authorization'])
check('the server key is not sent in the payload',
    hb.fallbackData.info.vars['sv_nsmServerKey'] == nil and
    hb.listingToken == '')

check('the game port was detected', hb.port == 30120, hb.port)
check('the hostname is published', hb.fallbackData.dynamic.hostname == 'My FiveM Server',
    hb.fallbackData.dynamic.hostname)
check('the player count is published', hb.fallbackData.dynamic.clients == 3,
    hb.fallbackData.dynamic.clients)
check('the slot count is published', hb.fallbackData.dynamic.svMaxclients == 48,
    hb.fallbackData.dynamic.svMaxclients)
check('the gamename filter var is set', hb.fallbackData.dynamic.vars['gamename'] == 'gta5')
check('extra tags are appended', hb.fallbackData.info.vars['tags'] == 'roleplay,freeroam,fivem',
    hb.fallbackData.info.vars['tags'])
check('the resource list is published', #hb.fallbackData.info.resources == 4,
    #hb.fallbackData.info.resources)
check('enhancedHostSupport is published', hb.fallbackData.info.enhancedHostSupport == true)

-- No player identities leave the server.
check('no player names are published', #hb.fallbackData.players == 0)
check('no identifiers are published',
    hb.fallbackData.info.vars['license'] == nil and
    hb.fallbackData.info.vars['steam'] == nil)

if failures > 0 then
    emit(string.format('%d check(s) failed', failures))
    HARNESS_REPORT = table.concat(HARNESS_OUTPUT, '\n')
    os.exit(1)
end

emit('all checks passed')
HARNESS_REPORT = table.concat(HARNESS_OUTPUT, '\n')
