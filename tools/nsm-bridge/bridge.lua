-- nsm-bridge
-- =========
--
-- Registers this FiveM server on the NSM (New State Multiplayer) server list.
--
-- Drop this resource into your FiveM server's `resources/` folder, `ensure
-- nsm-bridge` it, and the server shows up in the NSM client (NSM.exe) and on
-- https://nsmultiplayer.com/servers. NSM clients can then find the server in
-- the NSM server browser and connect to it exactly like they connect to an
-- NSM-hosted server - a stock FiveM client can be in the same server at the
-- same time.
--
-- The server keeps its normal Cfx masterlist registration as well, so the
-- same server is visible to both networks without any configuration change
-- on the client side.
--
-- What this script does NOT do:
--   * it does not change how the server authenticates players - a stock FiveM
--     server keeps using its own licence key and its own `svadhesive`
--     component, and NSM clients joining it are validated by that component
--     exactly like any other client;
--   * it does not forward player names or identifiers to the masterlist -
--     only the player count is published;
--   * it never logs or publishes the NSM server key.
--
-- Configuration (server.cfg convars override config.lua):
--
--   set nsm_masterlist "https://nsmultiplayer.com"
--   set nsm_server_key "nsm_srv_................"
--   set nsm_ip_override ""      -- optional, public IPv4
--   set nsm_port "0"            -- optional, 0 = detect
--   set nsm_interval "180"      -- optional, seconds between heartbeats
--   set nsm_private "false"
--   set nsm_extra_tags "fivem"  -- optional, appended to the server tags

local RESOURCE = GetCurrentResourceName()

local DEFAULT_MASTERLIST = 'https://nsmultiplayer.com'
local MIN_INTERVAL = 30
local MAX_INTERVAL = 240

local state = {
    running = true,
    announced = false,
    lastStatus = 0,
    lastError = '',
    lastSent = 0,
    failures = 0,
}

-- ---------------------------------------------------------------------------
-- configuration
-- ---------------------------------------------------------------------------

local function loadConfigFile()
    local chunk

    -- LoadResourceFile is the documented way to read a file that sits next
    -- to this script; loadfile is the fallback for plain Lua runtimes.
    if type(LoadResourceFile) == 'function' then
        local source = LoadResourceFile(RESOURCE, 'config.lua')
        if type(source) == 'string' and source ~= '' then
            chunk = load(source, '@' .. RESOURCE .. '/config.lua')
        end
    end
    if not chunk then
        chunk = loadfile(RESOURCE .. '/config.lua')
    end
    if not chunk then
        return {}
    end

    local ok, result = pcall(chunk)
    if ok and type(result) == 'table' then
        return result
    end
    return {}
end

local function trim(value)
    if type(value) ~= 'string' then
        return ''
    end
    return value:match('^%s*(.-)%s*$')
end

local config = loadConfigFile()

-- A convar always wins over the matching key in config.lua.
local function configString(convarName, configKey, fallback)
    local convar = trim(GetConvar(convarName) or '')
    if convar ~= '' then
        return convar
    end
    local value = config[configKey]
    if type(value) == 'string' and trim(value) ~= '' then
        return trim(value)
    end
    return fallback
end

local function configNumber(convarName, configKey, fallback)
    local convar = trim(GetConvar(convarName) or '')
    if convar ~= '' then
        local parsed = tonumber(convar)
        if parsed then
            return parsed
        end
    end
    local value = config[configKey]
    if type(value) == 'number' then
        return value
    end
    return fallback
end

local function configBool(convarName, configKey, fallback)
    local convar = trim(GetConvar(convarName) or ''):lower()
    if convar == 'true' then
        return true
    elseif convar == 'false' then
        return false
    end
    local value = config[configKey]
    if type(value) == 'boolean' then
        return value
    end
    return fallback
end

local masterlist = configString('nsm_masterlist', 'masterlist', DEFAULT_MASTERLIST):gsub('/+$', '')
local serverKey = configString('nsm_server_key', 'serverKey', '')
local ipOverride = configString('nsm_ip_override', 'ipOverride', '')
local extraTags = configString('nsm_extra_tags', 'extraTags', '')
local isPrivate = configBool('nsm_private', 'private', false)
local interval = math.min(math.max(configNumber('nsm_interval', 'interval', 180), MIN_INTERVAL), MAX_INTERVAL)
local configuredPort = configNumber('nsm_port', 'port', 0)

-- ---------------------------------------------------------------------------
-- server introspection
-- ---------------------------------------------------------------------------

local function detectPort()
    if configuredPort > 0 and configuredPort < 65536 then
        return math.floor(configuredPort)
    end

    -- endpoint_add_tcp / endpoint_add_udp look like "0.0.0.0:30120".
    for _, name in ipairs({ 'endpoint_add_tcp', 'endpoint_add_udp' }) do
        local value = GetConvar(name)
        if type(value) == 'string' then
            for candidate in value:gmatch('[%w%.]+:[%d]+') do
                local port = tonumber(candidate:match(':(%d+)$'))
                if port and port > 0 and port < 65536 then
                    return port
                end
            end
        end
    end

    local fallback = GetConvarInt('sv_port', 0)
    if fallback > 0 and fallback < 65536 then
        return fallback
    end

    return 30120
end

local function resourceList()
    local list = {}
    local ok, count = pcall(GetNumResources)
    if not ok or type(count) ~= 'number' then
        return list
    end
    for index = 0, count - 1 do
        local success, name = pcall(GetResourceName, index)
        if success and type(name) == 'string' and name ~= '' then
            list[#list + 1] = name
        end
    end
    table.sort(list)
    return list
end

local function serverVersion()
    for _, name in ipairs({ 'version', 'sv_version', 'server_version' }) do
        local value = trim(GetConvar(name) or '')
        if value ~= '' then
            return value
        end
    end
    return '1.0.0'
end

local function enhancedHostSupport()
    local value = trim(GetConvar('sv_enhancedHostSupport') or ''):lower()
    return value == 'true' or value == '1'
end

local function playerCount()
    local ok, count = pcall(GetNumPlayers)
    if ok and type(count) == 'number' then
        return count
    end
    return 0
end

local function serverVars()
    local vars = {}

    local function put(name)
        local value = trim(GetConvar(name) or '')
        if value ~= '' then
            vars[name] = value
        end
    end

    put('sv_hostname')
    put('sv_projectName')
    put('sv_projectDesc')
    put('sv_maxclients')
    put('sv_pureLevel')
    put('locale')
    put('gametype')
    put('mapname')
    put('onesync')
    put('sv_enhancedHostSupport')

    local tags = trim(GetConvar('tags') or '')
    if extraTags ~= '' then
        if tags ~= '' then
            tags = tags .. ',' .. extraTags
        else
            tags = extraTags
        end
    end
    if tags ~= '' then
        vars['tags'] = tags
    end

    return vars
end

-- ---------------------------------------------------------------------------
-- heartbeat
-- ---------------------------------------------------------------------------

local function buildHeartbeat(port)
    local vars = serverVars()
    local hostname = vars['sv_hostname'] or trim(GetConvar('sv_hostname') or '')
    if hostname == '' then
        hostname = 'FiveM Server'
    end

    local version = serverVersion()

    local dynamicVars = {}
    for key, value in pairs(vars) do
        dynamicVars[key] = value
    end
    dynamicVars['gamename'] = 'gta5'

    return {
        port = port,
        listingToken = '',
        ipOverride = ipOverride,
        private = isPrivate,
        fallbackData = {
            -- Player names/identifiers are deliberately not published; the
            -- masterlist only needs the count.
            players = {},
            info = {
                version = version,
                server = version,
                resources = resourceList(),
                vars = vars,
                enhancedHostSupport = enhancedHostSupport(),
            },
            dynamic = {
                clients = playerCount(),
                svMaxclients = GetConvarInt('sv_maxclients', 48),
                hostname = hostname,
                gametype = trim(GetConvar('gametype') or ''),
                mapname = trim(GetConvar('mapname') or ''),
                vars = dynamicVars,
            },
        },
    }
end

local function sendHeartbeat()
    local port = detectPort()
    local payload = buildHeartbeat(port)
    local body = json.encode(payload)

    local headers = { ['Content-Type'] = 'application/json' }
    if serverKey ~= '' then
        headers['Authorization'] = 'Bearer ' .. serverKey
        headers['X-NSM-Server-Key'] = serverKey
    end

    local url = masterlist .. '/api/serverlist/ingress'

    PerformHttpRequest(url, function(status, responseText)
        state.lastStatus = status or 0
        state.lastSent = GetGameTimer()

        if status == 200 or status == 201 then
            if not state.announced then
                state.announced = true
                print(('[%s] registered with the NSM server list (%s:%d)'):format(RESOURCE, ipOverride ~= '' and ipOverride or 'auto', port))
            end
            state.failures = 0
            state.lastError = ''
            return
        end

        state.failures = state.failures + 1
        state.lastError = ('HTTP %s: %s'):format(tostring(status), tostring(responseText or ''):sub(1, 200))

        if status == 401 or status == 403 then
            print(('[%s] the NSM masterlist rejected this server: %s'):format(RESOURCE, state.lastError))
            print(('[%s] check nsm_server_key (https://nsmultiplayer.com/keymaster)'):format(RESOURCE))
        else
            print(('[%s] heartbeat failed: %s'):format(RESOURCE, state.lastError))
        end
    end, 'POST', body, headers)
end

-- ---------------------------------------------------------------------------
-- loop
-- ---------------------------------------------------------------------------

CreateThread(function()
    while state.running do
        sendHeartbeat()

        local wait = interval * 1000
        if state.failures > 0 then
            -- Back off a little on repeated failures, but never stop trying.
            wait = math.min(wait * 1.5, MAX_INTERVAL * 1000)
        end

        Citizen.Wait(wait)
    end
end)

AddEventHandler('onResourceStop', function(resource)
    if resource == RESOURCE then
        state.running = false
    end
end)

-- ---------------------------------------------------------------------------
-- console command
-- ---------------------------------------------------------------------------

RegisterCommand('nsmbridge', function()
    local status = state.lastStatus
    print(('[%s] masterlist: %s'):format(RESOURCE, masterlist))
    print(('[%s] last heartbeat: HTTP %s%s'):format(
        RESOURCE,
        tostring(status),
        state.lastError ~= '' and (' - ' .. state.lastError) or ''
    ))
    print(('[%s] next heartbeat in ~%d seconds'):format(RESOURCE, interval))
end, false)
