-- nsm-bridge configuration.
--
-- Copy this file next to bridge.lua and edit it, or leave it as-is and use
-- server.cfg convars instead (see README.md). Convar values win over the
-- values in this file.

return {
    -- Base URL of the NSM masterlist that should list this server.
    masterlist = 'https://nsmultiplayer.com',

    -- NSM server key from https://nsmultiplayer.com/keymaster
    -- (looks like nsm_srv_<16 hex id>.<48 hex secret>).
    --
    -- Leave empty when the NSM masterlist does not require keys. When set,
    -- the key is sent in the Authorization header and is never published in
    -- the server list.
    serverKey = '',

    -- Seconds between heartbeats. The NSM masterlist expires an entry after
    -- 5 minutes without a heartbeat, so keep this comfortably below 300.
    interval = 180,

    -- Public IPv4 address of this server. Leave empty to let the NSM
    -- masterlist use the address your request came from (correct for almost
    -- every server). Set it explicitly only when the server sits behind
    -- another NAT/proxy layer.
    ipOverride = '',

    -- UDP/TCP game port. 0 = detect from endpoint_add_tcp / endpoint_add_udp.
    port = 0,

    -- Extra tags appended to the ones already set in server.cfg.
    extraTags = '',

    -- Set to false to publish this server in the public NSM browser.
    private = false,
}
