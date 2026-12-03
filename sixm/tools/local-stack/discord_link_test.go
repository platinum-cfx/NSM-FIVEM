package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testDiscordSyncToken = "test-discord-sync-token-0123456789abcdef0123456789abcdef"

func configureTestDiscordRoles(t *testing.T) discordRoleConfig {
	t.Helper()
	t.Setenv("AFX_DISCORD_SYNC_TOKEN", testDiscordSyncToken)
	t.Setenv("AFX_DISCORD_GUILD_ID", "11111111111111111")
	t.Setenv("AFX_DISCORD_ROLE_COMMUNITY_MODERATORS", "22222222222222221")
	t.Setenv("AFX_DISCORD_ROLE_AXIOM_ARGENTUM", "33333333333333331")
	t.Setenv("AFX_DISCORD_ROLE_AXIOM_AURUM", "44444444444444441")
	t.Setenv("AFX_DISCORD_ROLE_AXIOM_PLATINUM", "55555555555555551")
	t.Setenv("AFX_DISCORD_ROLE_PARTNERS", "66666666666666661")
	t.Setenv("AFX_DISCORD_ROLE_COMMUNITY_CONTRIBUTOR", "77777777777777771")

	cfg, err := discordRoleConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func postDiscordRoleSnapshot(t *testing.T, h http.Handler, cfg discordRoleConfig, discordUserID string, roles ...string) *httptest.ResponseRecorder {
	t.Helper()
	if roles == nil {
		roles = []string{}
	}
	body, err := json.Marshal(discordRoleSyncRequest{
		GuildID:       cfg.GuildID,
		DiscordUserID: discordUserID,
		RoleIDs:       roles,
	})
	if err != nil {
		t.Fatal(err)
	}
	return requestAuth(h, http.MethodPost, "/api/discord/roles/sync", string(body), map[string]string{
		"Authorization": "Bearer " + testDiscordSyncToken,
	})
}

func TestDiscordRoleSyncAppliesAndRevokesMappedBenefits(t *testing.T) {
	h := setupTest(t)
	cfg := configureTestDiscordRoles(t)
	registerTestUser(t, h, "discordsync")

	const discordUserID = "88888888888888881"
	var accountID int64
	accMu.Lock()
	user := findUser("discordsync")
	if user == nil {
		accMu.Unlock()
		t.Fatal("test user missing")
	}
	user.PulseTier = "core"
	user.PulseSince = 1234
	accountID = user.ID
	acc.DiscordLinks[discordAccountKey(user.ID)] = newDiscordAccountLink(user, discordUserID)
	saveAccountsLocked()
	accMu.Unlock()

	publicProfile := request(h, http.MethodGet, "/u/discordsync.json", "")
	if publicProfile.Code != http.StatusOK || strings.Contains(publicProfile.Body.String(), discordUserID) || strings.Contains(publicProfile.Body.String(), "discordUserId") {
		t.Fatalf("verified Discord identity leaked through public profile JSON: %d %s", publicProfile.Code, publicProfile.Body.String())
	}

	allMappedRoles := []string{
		cfg.CommunityModerators,
		cfg.AxiomClubArgentum,
		cfg.AxiomClubAurum,
		cfg.AxiomClubPlatinum,
		cfg.Partners,
		cfg.CommunityContributor,
	}
	if w := postDiscordRoleSnapshot(t, h, cfg, discordUserID, allMappedRoles...); w.Code != http.StatusOK {
		t.Fatalf("full role snapshot failed: %d %s", w.Code, w.Body.String())
	}
	accMu.Lock()
	got := *userByID(accountID)
	accMu.Unlock()
	if got.Role != "staff" || got.PulseTier != "sovereign" || !got.IsPartner || !got.IsContributor {
		t.Fatalf("full role snapshot did not apply: role=%q tier=%q partner=%t contributor=%t", got.Role, got.PulseTier, got.IsPartner, got.IsContributor)
	}
	_, allBadges := computeUserBadges(&got, 0, 0, 0, 0, 0, false, false, "")
	contributorBadgeUnlocked := false
	for _, badge := range allBadges {
		if badge.ID == "afx_contributor" && badge.Unlocked {
			contributorBadgeUnlocked = true
		}
	}
	if !contributorBadgeUnlocked {
		t.Fatal("Discord Community Contributor role did not unlock its badge")
	}

	if w := postDiscordRoleSnapshot(t, h, cfg, discordUserID, cfg.CommunityModerators, cfg.AxiomClubArgentum); w.Code != http.StatusOK {
		t.Fatalf("reduced role snapshot failed: %d %s", w.Code, w.Body.String())
	}
	accMu.Lock()
	got = *userByID(accountID)
	accMu.Unlock()
	if got.Role != "staff" || got.PulseTier != "core" || got.IsPartner || got.IsContributor {
		t.Fatalf("reduced role snapshot was not authoritative: role=%q tier=%q partner=%t contributor=%t", got.Role, got.PulseTier, got.IsPartner, got.IsContributor)
	}

	if w := postDiscordRoleSnapshot(t, h, cfg, discordUserID, cfg.Partners); w.Code != http.StatusOK {
		t.Fatalf("partner-only snapshot failed: %d %s", w.Code, w.Body.String())
	}
	accMu.Lock()
	got = *userByID(accountID)
	accMu.Unlock()
	if got.Role != "partner" || !got.IsPartner || got.PulseTier != "core" {
		t.Fatalf("partner mapping did not apply: role=%q tier=%q partner=%t", got.Role, got.PulseTier, got.IsPartner)
	}

	if w := postDiscordRoleSnapshot(t, h, cfg, discordUserID); w.Code != http.StatusOK {
		t.Fatalf("empty role snapshot failed: %d %s", w.Code, w.Body.String())
	}
	accMu.Lock()
	got = *userByID(accountID)
	link := acc.DiscordLinks[discordAccountKey(accountID)]
	accMu.Unlock()
	if got.Role != "user" || got.PulseTier != "core" || got.PulseSince != 1234 || got.IsPartner || got.IsContributor {
		t.Fatalf("removed Discord roles did not revoke mapped benefits and restore baseline: role=%q tier=%q since=%d partner=%t contributor=%t", got.Role, got.PulseTier, got.PulseSince, got.IsPartner, got.IsContributor)
	}
	_, allBadges = computeUserBadges(&got, 0, 0, 0, 0, 0, false, false, "")
	for _, badge := range allBadges {
		if badge.ID == "afx_contributor" && badge.Unlocked {
			t.Fatal("removing the Discord contributor role did not revoke its badge")
		}
	}
	if link.DiscordStaff || link.DiscordPartner || link.DiscordPulseTier != "" || link.DiscordContributor {
		t.Fatalf("role-sync state still reports removed benefits: %+v", link)
	}
}

func TestDiscordRoleSyncPreservesOwnerAndAdminRoles(t *testing.T) {
	h := setupTest(t)
	cfg := configureTestDiscordRoles(t)
	registerTestUser(t, h, "discordadmin")

	const ownerDiscordID = "88888888888888882"
	const adminDiscordID = "88888888888888883"
	accMu.Lock()
	owner := userByID(1)
	admin := findUser("discordadmin")
	if owner == nil || admin == nil {
		accMu.Unlock()
		t.Fatal("seeded owner or test admin account missing")
	}
	admin.Role = "admin"
	ownerID, adminID := owner.ID, admin.ID
	acc.DiscordLinks[discordAccountKey(owner.ID)] = newDiscordAccountLink(owner, ownerDiscordID)
	acc.DiscordLinks[discordAccountKey(admin.ID)] = newDiscordAccountLink(admin, adminDiscordID)
	accMu.Unlock()

	allMappedRoles := []string{
		cfg.CommunityModerators,
		cfg.AxiomClubArgentum,
		cfg.AxiomClubAurum,
		cfg.AxiomClubPlatinum,
		cfg.Partners,
		cfg.CommunityContributor,
	}
	for _, discordID := range []string{ownerDiscordID, adminDiscordID} {
		if w := postDiscordRoleSnapshot(t, h, cfg, discordID, allMappedRoles...); w.Code != http.StatusOK {
			t.Fatalf("role snapshot failed for protected account: %d %s", w.Code, w.Body.String())
		}
	}
	accMu.Lock()
	gotOwner, gotAdmin := *userByID(ownerID), *userByID(adminID)
	accMu.Unlock()
	if gotOwner.Role != "owner" || gotOwner.PulseTier != "eternal" || !gotOwner.IsContributor {
		t.Fatalf("Discord roles changed founder protections or missed contributor badge: role=%q tier=%q contributor=%t", gotOwner.Role, gotOwner.PulseTier, gotOwner.IsContributor)
	}
	if gotAdmin.Role != "admin" {
		t.Fatalf("Discord roles changed administrator role: %q", gotAdmin.Role)
	}
	if w := postDiscordRoleSnapshot(t, h, cfg, ownerDiscordID); w.Code != http.StatusOK {
		t.Fatalf("empty owner role snapshot failed: %d %s", w.Code, w.Body.String())
	}
	accMu.Lock()
	gotOwner = *userByID(ownerID)
	accMu.Unlock()
	if gotOwner.Role != "owner" || gotOwner.PulseTier != "eternal" || gotOwner.IsContributor {
		t.Fatalf("role removal changed founder protections or failed to revoke contributor badge: role=%q tier=%q contributor=%t", gotOwner.Role, gotOwner.PulseTier, gotOwner.IsContributor)
	}
}

func TestDiscordRoleSyncRequiresSecretAndConfiguredGuild(t *testing.T) {
	h := setupTest(t)
	cfg := configureTestDiscordRoles(t)
	body := fmt.Sprintf(`{"guild_id":%q,"discord_user_id":%q,"role_ids":[]}`, cfg.GuildID, "88888888888888884")

	w := requestAuth(h, http.MethodPost, "/api/discord/roles/sync", body, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized sync status = %d, want %d", w.Code, http.StatusUnauthorized)
	}

	body = fmt.Sprintf(`{"guild_id":%q,"discord_user_id":%q,"role_ids":[]}`, "99999999999999999", "88888888888888884")
	w = requestAuth(h, http.MethodPost, "/api/discord/roles/sync", body, map[string]string{
		"Authorization": "Bearer " + testDiscordSyncToken,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("wrong-guild sync status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestDiscordOAuthStateIsSessionBoundAndSingleUse(t *testing.T) {
	state, err := beginDiscordOAuthState(42, "browser-session-token")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := consumeDiscordOAuthState(state, "different-session-token"); ok {
		t.Fatal("OAuth state accepted a different browser session")
	}

	state, err = beginDiscordOAuthState(42, "browser-session-token")
	if err != nil {
		t.Fatal(err)
	}
	record, ok := consumeDiscordOAuthState(state, "browser-session-token")
	if !ok || record.UserID != 42 {
		t.Fatal("valid OAuth state was not accepted for its original session")
	}
	if _, ok := consumeDiscordOAuthState(state, "browser-session-token"); ok {
		t.Fatal("OAuth state was reusable")
	}
}

func TestExchangeDiscordCodeFetchesOAuthVerifiedID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oauth2/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("client_secret") != "test-client-secret" || r.Form.Get("code") != "one-time-code" {
				t.Errorf("unexpected OAuth token form")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"test-access-token","token_type":"Bearer"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/users/@me":
			if r.Header.Get("Authorization") != "Bearer test-access-token" {
				t.Errorf("OAuth bearer token missing from identity request")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"12345678901234567"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := discordOAuthConfig{
		ClientID:     "12345678901234567",
		ClientSecret: "test-client-secret",
		RedirectURL:  "https://nsmultiplayer.com/account/discord/callback",
	}
	id, err := exchangeDiscordCode(context.Background(), cfg, "one-time-code", server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if id != "12345678901234567" {
		t.Fatalf("OAuth returned Discord ID %q", id)
	}
}

func TestDiscordOAuthConfigRejectsNonHTTPSPublicCallback(t *testing.T) {
	t.Setenv("AFX_DISCORD_OAUTH_CLIENT_ID", "12345678901234567")
	t.Setenv("AFX_DISCORD_OAUTH_CLIENT_SECRET", "private-test-secret")
	t.Setenv("AFX_DISCORD_OAUTH_REDIRECT_URL", "http://nsmultiplayer.com/account/discord/callback")
	if _, err := discordOAuthConfigFromEnv(); err == nil {
		t.Fatal("public HTTP callback URL should not be accepted")
	}

	t.Setenv("AFX_DISCORD_OAUTH_REDIRECT_URL", "http://localhost:8080/account/discord/callback")
	if _, err := discordOAuthConfigFromEnv(); err != nil {
		t.Fatalf("loopback HTTP callback should be permitted for development: %v", err)
	}
}
