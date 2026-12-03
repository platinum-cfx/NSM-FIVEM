# Discord account linking and role sync (website stage)

This website-side foundation links a signed-in SIXM account to a Discord identity verified through Discord OAuth. It does not use the editable `DiscordTag` profile field as proof of identity. The future status-channel button labelled **Sync account with website** should open:

```text
https://nsmultiplayer.com/account/discord/connect
```

That page asks the visitor to sign in if needed, then offers the Discord OAuth link action. OAuth uses the `identify` scope and returns to the configured callback URL. The website persists the verified Discord ID for server-side role matching, but discards OAuth access tokens and never returns the ID in public profile/account JSON.

## Private runtime configuration

Configure these values in the website process's private environment or secret manager. Do not place real values in source, chat, checked-in `.env` files, public logs, or built client executables.

```text
AFX_DISCORD_OAUTH_CLIENT_ID=<Discord OAuth application ID>
AFX_DISCORD_OAUTH_CLIENT_SECRET=<Discord OAuth application secret>
AFX_DISCORD_OAUTH_REDIRECT_URL=https://nsmultiplayer.com/account/discord/callback

AFX_DISCORD_SYNC_TOKEN=<random secret of at least 32 characters>
AFX_DISCORD_GUILD_ID=<Discord guild snowflake>
AFX_DISCORD_ROLE_COMMUNITY_MODERATORS=<role snowflake>
AFX_DISCORD_ROLE_AXIOM_ARGENTUM=<role snowflake>
AFX_DISCORD_ROLE_AXIOM_AURUM=<role snowflake>
AFX_DISCORD_ROLE_AXIOM_PLATINUM=<role snowflake>
AFX_DISCORD_ROLE_PARTNERS=<role snowflake>
AFX_DISCORD_ROLE_COMMUNITY_CONTRIBUTOR=<role snowflake>
```

The OAuth redirect URL must also be registered in the Discord application. Public callback URLs must use HTTPS; loopback HTTP is accepted only for local development. All six mapped role IDs must be valid, distinct snowflakes. The guild ID and role IDs are runtime configuration because the repository does not contain the live Discord IDs or credentials.

Generate the sync token privately on the host (for example, `openssl rand -hex 32`) and install it only in the website and future bot/service secret stores. Do not paste the generated value into chat or documentation.

## Role snapshot API for the future bot

The website exposes this endpoint for the future bot to call over HTTPS; never send the shared secret in a URL or from browser-side code:

```text
POST /api/discord/roles/sync
Authorization: Bearer <AFX_DISCORD_SYNC_TOKEN>
Content-Type: application/json
```

Payloads contain a **complete current role-ID snapshot**, not a role name or only the changed role:

```json
{
  "guild_id": "<configured guild snowflake>",
  "discord_user_id": "<OAuth-linked Discord user snowflake>",
  "role_ids": ["<current role snowflake>"]
}
```

Send `"role_ids": []` when the member has none of the mapped roles (including when they leave the configured guild) so the website can revoke Discord-managed benefits. The endpoint ignores unrelated role IDs, rejects a mismatched guild, and requires the shared bearer secret. The bot is not implemented in this website stage, so it must be added later to submit snapshots.

| Configured Discord role | Website benefit |
| --- | --- |
| Community Moderators | `staff` website role (never Owner/Admin) |
| Axiom Club Argentum | AFX Pulse Core |
| Axiom Club Aurum | AFX Pulse Pro |
| Axiom Club Platinum | AFX Pulse Sovereign |
| ❤️Partners | Partner status |
| 🔧Community Contributor | AFX Community Contributor badge |

For members holding multiple AFX Pulse tier roles, the highest mapped tier wins. A complete snapshot without a mapped role removes that Discord-managed benefit and restores the account's pre-sync value. Unlinking also clears Discord-managed benefits and restores those baseline values. Founder Eternal status is kept separate, and Discord sync cannot grant or demote Owner/Admin privileges.
