package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	discordOAuthAuthorizeURL = "https://discord.com/oauth2/authorize"
	discordOAuthAPIBaseURL   = "https://discord.com/api/v10"
	discordOAuthStateTTL     = 10 * time.Minute
)

// DiscordAccountLink is persisted with account data, but is never included in
// public profile/account JSON responses. Discord IDs are stored separately
// from the editable DiscordTag profile field.
type DiscordAccountLink struct {
	DiscordUserID       string `json:"discordUserId"`
	LinkedAt            int64  `json:"linkedAt"`
	LastRoleSyncAt      int64  `json:"lastRoleSyncAt,omitempty"`
	BaseRole            string `json:"baseRole"`
	BasePulseTier       string `json:"basePulseTier,omitempty"`
	BasePulseSince      int64  `json:"basePulseSince,omitempty"`
	BaseIsPartner       bool   `json:"baseIsPartner,omitempty"`
	BaseIsContributor   bool   `json:"baseIsContributor,omitempty"`
	DiscordStaff        bool   `json:"discordStaff,omitempty"`
	DiscordPartner      bool   `json:"discordPartner,omitempty"`
	DiscordPulseTier    string `json:"discordPulseTier,omitempty"`
	DiscordContributor  bool   `json:"discordContributor,omitempty"`
}

type discordOAuthConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

type discordRoleConfig struct {
	GuildID              string
	CommunityModerators  string
	AxiomClubArgentum    string
	AxiomClubAurum       string
	AxiomClubPlatinum    string
	Partners             string
	CommunityContributor string
}

type discordOAuthState struct {
	UserID       int64
	SessionHash  [32]byte
	ExpiresAt    time.Time
}

var discordOAuthStates = struct {
	sync.Mutex
	values map[string]discordOAuthState
}{values: make(map[string]discordOAuthState)}

func discordAccountKey(userID int64) string {
	return strconv.FormatInt(userID, 10)
}

func discordLinkedForUser(userID int64) bool {
	accMu.Lock()
	defer accMu.Unlock()
	if acc == nil {
		return false
	}
	_, ok := acc.DiscordLinks[discordAccountKey(userID)]
	return ok
}

func isDiscordSnowflake(value string) bool {
	if value == "" || len(value) > 20 || (len(value) > 1 && value[0] == '0') {
		return false
	}
	id, err := strconv.ParseUint(value, 10, 64)
	return err == nil && id != 0
}

func validDiscordRedirectURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func discordOAuthConfigFromEnv() (discordOAuthConfig, error) {
	cfg := discordOAuthConfig{
		ClientID:     strings.TrimSpace(os.Getenv("AFX_DISCORD_OAUTH_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(os.Getenv("AFX_DISCORD_OAUTH_CLIENT_SECRET")),
		RedirectURL:  strings.TrimSpace(os.Getenv("AFX_DISCORD_OAUTH_REDIRECT_URL")),
	}
	if !isDiscordSnowflake(cfg.ClientID) || cfg.ClientSecret == "" || !validDiscordRedirectURL(cfg.RedirectURL) {
		return discordOAuthConfig{}, fmt.Errorf("Discord OAuth is not configured")
	}
	return cfg, nil
}

func discordOAuthConfigured() bool {
	_, err := discordOAuthConfigFromEnv()
	return err == nil
}

func discordRoleConfigFromEnv() (discordRoleConfig, error) {
	cfg := discordRoleConfig{
		GuildID:              strings.TrimSpace(os.Getenv("AFX_DISCORD_GUILD_ID")),
		CommunityModerators:  strings.TrimSpace(os.Getenv("AFX_DISCORD_ROLE_COMMUNITY_MODERATORS")),
		AxiomClubArgentum:    strings.TrimSpace(os.Getenv("AFX_DISCORD_ROLE_AXIOM_ARGENTUM")),
		AxiomClubAurum:       strings.TrimSpace(os.Getenv("AFX_DISCORD_ROLE_AXIOM_AURUM")),
		AxiomClubPlatinum:    strings.TrimSpace(os.Getenv("AFX_DISCORD_ROLE_AXIOM_PLATINUM")),
		Partners:             strings.TrimSpace(os.Getenv("AFX_DISCORD_ROLE_PARTNERS")),
		CommunityContributor: strings.TrimSpace(os.Getenv("AFX_DISCORD_ROLE_COMMUNITY_CONTRIBUTOR")),
	}
	ids := []string{
		cfg.GuildID,
		cfg.CommunityModerators,
		cfg.AxiomClubArgentum,
		cfg.AxiomClubAurum,
		cfg.AxiomClubPlatinum,
		cfg.Partners,
		cfg.CommunityContributor,
	}
	seen := make(map[string]struct{}, len(ids)-1)
	for i, id := range ids {
		if !isDiscordSnowflake(id) {
			return discordRoleConfig{}, fmt.Errorf("Discord guild and all six mapped role IDs must be configured")
		}
		if i == 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			return discordRoleConfig{}, fmt.Errorf("mapped Discord role IDs must be unique")
		}
		seen[id] = struct{}{}
	}
	return cfg, nil
}

func discordRoleSyncConfigured() bool {
	if len(strings.TrimSpace(os.Getenv("AFX_DISCORD_SYNC_TOKEN"))) < 32 {
		return false
	}
	_, err := discordRoleConfigFromEnv()
	return err == nil
}

func bearerTokenMatches(r *http.Request, expected string) bool {
	if expected == "" || len(expected) < 32 {
		return false
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expected)) == 1
}

func browserSessionToken(r *http.Request) string {
	cookie, err := r.Cookie("sixm_session")
	if err != nil {
		return ""
	}
	return cookie.Value
}

func beginDiscordOAuthState(userID int64, sessionToken string) (string, error) {
	if userID <= 0 || sessionToken == "" {
		return "", fmt.Errorf("missing account session")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("could not create OAuth state")
	}
	state := hex.EncodeToString(raw[:])
	record := discordOAuthState{
		UserID:      userID,
		SessionHash: sha256.Sum256([]byte(sessionToken)),
		ExpiresAt:   time.Now().Add(discordOAuthStateTTL),
	}

	discordOAuthStates.Lock()
	defer discordOAuthStates.Unlock()
	now := time.Now()
	for key, item := range discordOAuthStates.values {
		if !item.ExpiresAt.After(now) {
			delete(discordOAuthStates.values, key)
		}
	}
	if len(discordOAuthStates.values) >= 10000 {
		return "", fmt.Errorf("too many pending OAuth requests")
	}
	discordOAuthStates.values[state] = record
	return state, nil
}

func consumeDiscordOAuthState(state, sessionToken string) (discordOAuthState, bool) {
	if len(state) != 64 || sessionToken == "" {
		return discordOAuthState{}, false
	}
	if _, err := hex.DecodeString(state); err != nil {
		return discordOAuthState{}, false
	}

	discordOAuthStates.Lock()
	record, ok := discordOAuthStates.values[state]
	if !ok {
		discordOAuthStates.Unlock()
		return discordOAuthState{}, false
	}
	if !record.ExpiresAt.After(time.Now()) {
		delete(discordOAuthStates.values, state)
		discordOAuthStates.Unlock()
		return discordOAuthState{}, false
	}
	sessionHash := sha256.Sum256([]byte(sessionToken))
	if subtle.ConstantTimeCompare(sessionHash[:], record.SessionHash[:]) != 1 {
		discordOAuthStates.Unlock()
		return discordOAuthState{}, false
	}
	delete(discordOAuthStates.values, state)
	discordOAuthStates.Unlock()
	return record, true
}

func newDiscordAccountLink(user *User, discordUserID string) DiscordAccountLink {
	if user == nil {
		return DiscordAccountLink{}
	}
	baseRole := strings.ToLower(strings.TrimSpace(user.Role))
	if baseRole == "" {
		baseRole = "user"
	}
	return DiscordAccountLink{
		DiscordUserID:     discordUserID,
		LinkedAt:          time.Now().Unix(),
		BaseRole:          baseRole,
		BasePulseTier:     user.PulseTier,
		BasePulseSince:    user.PulseSince,
		BaseIsPartner:     user.IsPartner || user.Role == "partner",
		BaseIsContributor: user.IsContributor,
	}
}

func restoreDiscordBenefits(user *User, link DiscordAccountLink) {
	if user == nil {
		return
	}
	if user.IsFounderAccount() {
		user.IsContributor = link.BaseIsContributor
		return
	}
	if user.Role != "owner" && user.Role != "admin" {
		user.Role = link.BaseRole
		if user.Role == "" {
			user.Role = "user"
		}
	}
	user.PulseTier = link.BasePulseTier
	user.PulseSince = link.BasePulseSince
	user.IsPartner = link.BaseIsPartner
	user.IsContributor = link.BaseIsContributor
}

func updateDiscordRoleBaselineLocked(user *User, partnerGranted bool) {
	if acc == nil || user == nil {
		return
	}
	key := discordAccountKey(user.ID)
	link, ok := acc.DiscordLinks[key]
	if !ok {
		return
	}
	link.BaseRole = strings.ToLower(strings.TrimSpace(user.Role))
	if link.BaseRole == "" {
		link.BaseRole = "user"
	}
	if partnerGranted {
		link.BaseIsPartner = true
	}
	acc.DiscordLinks[key] = link
}

func updateDiscordPartnerBaselineLocked(user *User, roleChanged bool) {
	if acc == nil || user == nil {
		return
	}
	key := discordAccountKey(user.ID)
	link, ok := acc.DiscordLinks[key]
	if !ok {
		return
	}
	if roleChanged {
		link.BaseRole = strings.ToLower(strings.TrimSpace(user.Role))
		if link.BaseRole == "" {
			link.BaseRole = "user"
		}
	}
	link.BaseIsPartner = user.IsPartner
	acc.DiscordLinks[key] = link
}

func highestDiscordPulseTier(roleIDs map[string]struct{}, cfg discordRoleConfig) string {
	switch {
	case hasDiscordRole(roleIDs, cfg.AxiomClubPlatinum):
		return "sovereign"
	case hasDiscordRole(roleIDs, cfg.AxiomClubAurum):
		return "pro"
	case hasDiscordRole(roleIDs, cfg.AxiomClubArgentum):
		return "core"
	default:
		return ""
	}
}

func hasDiscordRole(roleIDs map[string]struct{}, roleID string) bool {
	_, ok := roleIDs[roleID]
	return ok
}

func applyDiscordRoleSnapshot(user *User, link *DiscordAccountLink, cfg discordRoleConfig, roleIDs []string, syncedAt time.Time) {
	if user == nil || link == nil {
		return
	}
	roles := make(map[string]struct{}, len(roleIDs))
	for _, roleID := range roleIDs {
		roles[roleID] = struct{}{}
	}
	isStaff := hasDiscordRole(roles, cfg.CommunityModerators)
	isPartner := hasDiscordRole(roles, cfg.Partners)
	pulseTier := highestDiscordPulseTier(roles, cfg)
	isContributor := hasDiscordRole(roles, cfg.CommunityContributor)

	if user.IsFounderAccount() {
		user.IsContributor = link.BaseIsContributor || isContributor
	} else {
		currentRole := strings.ToLower(strings.TrimSpace(user.Role))
		if currentRole != "owner" && currentRole != "admin" {
			baseRole := strings.ToLower(strings.TrimSpace(link.BaseRole))
			if baseRole == "" {
				baseRole = "user"
			}
			switch {
			case isStaff:
				user.Role = "staff"
			case isPartner && baseRole == "user":
				user.Role = "partner"
			default:
				user.Role = baseRole
			}
		}

		user.IsPartner = link.BaseIsPartner || isPartner
		user.IsContributor = link.BaseIsContributor || isContributor
		if pulseTier == "" {
			user.PulseTier = link.BasePulseTier
			user.PulseSince = link.BasePulseSince
		} else {
			if link.DiscordPulseTier != pulseTier {
				user.PulseSince = syncedAt.UnixMilli()
			}
			user.PulseTier = pulseTier
		}
	}

	link.DiscordStaff = isStaff
	link.DiscordPartner = isPartner
	link.DiscordPulseTier = pulseTier
	link.DiscordContributor = isContributor
	link.LastRoleSyncAt = syncedAt.Unix()
}

func accountDiscordConnectPage(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?next="+url.QueryEscape("/account/discord/connect"), http.StatusSeeOther)
		return
	}
	renderAccountPageWithMsg(w, r, user, "", "")
}

func accountDiscordOAuthStart(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	sessionToken := browserSessionToken(r)
	if user == nil || sessionToken == "" {
		http.Redirect(w, r, "/login?next="+url.QueryEscape("/account/discord/connect"), http.StatusSeeOther)
		return
	}
	cfg, err := discordOAuthConfigFromEnv()
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		renderAccountPageWithMsg(w, r, user, "", "Discord account linking is not configured yet.")
		return
	}
	state, err := beginDiscordOAuthState(user.ID, sessionToken)
	if err != nil {
		http.Error(w, "Could not start Discord linking. Please try again.", http.StatusServiceUnavailable)
		return
	}
	authorizeURL, _ := url.Parse(discordOAuthAuthorizeURL)
	query := authorizeURL.Query()
	query.Set("client_id", cfg.ClientID)
	query.Set("redirect_uri", cfg.RedirectURL)
	query.Set("response_type", "code")
	query.Set("scope", "identify")
	query.Set("state", state)
	authorizeURL.RawQuery = query.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, authorizeURL.String(), http.StatusFound)
}

func accountDiscordOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sessionToken := browserSessionToken(r)
	state, ok := consumeDiscordOAuthState(r.URL.Query().Get("state"), sessionToken)
	if !ok {
		http.Redirect(w, r, "/account?discord=expired", http.StatusSeeOther)
		return
	}
	user := currentUser(r)
	if user == nil || user.ID != state.UserID {
		http.Redirect(w, r, "/login?next="+url.QueryEscape("/account/discord/connect"), http.StatusSeeOther)
		return
	}
	if r.URL.Query().Get("error") != "" {
		http.Redirect(w, r, "/account?discord=cancelled", http.StatusSeeOther)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" || len(code) > 2048 {
		http.Redirect(w, r, "/account?discord=error", http.StatusSeeOther)
		return
	}
	cfg, err := discordOAuthConfigFromEnv()
	if err != nil {
		http.Redirect(w, r, "/account?discord=error", http.StatusSeeOther)
		return
	}
	discordUserID, err := exchangeDiscordCode(r.Context(), cfg, code, discordOAuthAPIBaseURL, newDiscordOAuthHTTPClient())
	if err != nil {
		http.Redirect(w, r, "/account?discord=error", http.StatusSeeOther)
		return
	}

	accMu.Lock()
	if acc == nil || acc.DiscordLinks == nil {
		accMu.Unlock()
		http.Redirect(w, r, "/account?discord=error", http.StatusSeeOther)
		return
	}
	linkedUser := userByID(state.UserID)
	if linkedUser == nil || (linkedUser.Banned && !linkedUser.IsFounderAccount()) {
		accMu.Unlock()
		http.Redirect(w, r, "/account?discord=error", http.StatusSeeOther)
		return
	}
	key := discordAccountKey(state.UserID)
	link, alreadyLinked := acc.DiscordLinks[key]
	if alreadyLinked && link.DiscordUserID != discordUserID {
		accMu.Unlock()
		http.Redirect(w, r, "/account?discord=unlink_first", http.StatusSeeOther)
		return
	}
	for otherKey, otherLink := range acc.DiscordLinks {
		if otherKey != key && otherLink.DiscordUserID == discordUserID {
			accMu.Unlock()
			http.Redirect(w, r, "/account?discord=already_linked", http.StatusSeeOther)
			return
		}
	}
	if !alreadyLinked {
		link = newDiscordAccountLink(linkedUser, discordUserID)
	}
	acc.DiscordLinks[key] = link
	saveAccountsLocked()
	accMu.Unlock()
	http.Redirect(w, r, "/account?discord=connected", http.StatusSeeOther)
}

func newDiscordOAuthHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func exchangeDiscordCode(ctx context.Context, cfg discordOAuthConfig, code, apiBase string, client *http.Client) (string, error) {
	if client == nil {
		client = newDiscordOAuthHTTPClient()
	}
	apiBase = strings.TrimRight(apiBase, "/")
	if apiBase == "" || code == "" {
		return "", fmt.Errorf("invalid Discord OAuth exchange parameters")
	}

	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	form.Set("client_secret", cfg.ClientSecret)
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", cfg.RedirectURL)
	tokenRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	tokenRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenRequest.Header.Set("Accept", "application/json")
	tokenRequest.Header.Set("User-Agent", "AFX-SIXM-Website (https://nsmultiplayer.com)")
	tokenResponse, err := client.Do(tokenRequest)
	if err != nil {
		return "", err
	}
	defer tokenResponse.Body.Close()
	if tokenResponse.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Discord OAuth token exchange failed")
	}
	var token struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := decodeDiscordJSON(tokenResponse.Body, &token); err != nil || token.AccessToken == "" || !strings.EqualFold(token.TokenType, "Bearer") {
		return "", fmt.Errorf("invalid Discord OAuth token response")
	}

	identityRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/users/@me", nil)
	if err != nil {
		return "", err
	}
	identityRequest.Header.Set("Authorization", "Bearer "+token.AccessToken)
	identityRequest.Header.Set("Accept", "application/json")
	identityRequest.Header.Set("User-Agent", "AFX-SIXM-Website (https://nsmultiplayer.com)")
	identityResponse, err := client.Do(identityRequest)
	if err != nil {
		return "", err
	}
	defer identityResponse.Body.Close()
	if identityResponse.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Discord identity lookup failed")
	}
	var identity struct {
		ID string `json:"id"`
	}
	if err := decodeDiscordJSON(identityResponse.Body, &identity); err != nil || !isDiscordSnowflake(identity.ID) {
		return "", fmt.Errorf("invalid Discord identity response")
	}
	return identity.ID, nil
}

func decodeDiscordJSON(body io.Reader, out interface{}) error {
	decoder := json.NewDecoder(io.LimitReader(body, 1<<20))
	if err := decoder.Decode(out); err != nil {
		return err
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing Discord response data")
	}
	return nil
}

func accountDiscordUnlink(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?next="+url.QueryEscape("/account/discord/connect"), http.StatusSeeOther)
		return
	}
	accMu.Lock()
	if acc == nil {
		accMu.Unlock()
		http.Error(w, "Account data is unavailable.", http.StatusServiceUnavailable)
		return
	}
	key := discordAccountKey(user.ID)
	link, ok := acc.DiscordLinks[key]
	if ok {
		if linkedUser := userByID(user.ID); linkedUser != nil {
			restoreDiscordBenefits(linkedUser, link)
			linkedUser.UpdatedAt = time.Now().UnixMilli()
		}
		delete(acc.DiscordLinks, key)
		saveAccountsLocked()
	}
	accMu.Unlock()
	http.Redirect(w, r, "/account?discord=unlinked", http.StatusSeeOther)
}

type discordRoleSyncRequest struct {
	GuildID       string   `json:"guild_id"`
	DiscordUserID string   `json:"discord_user_id"`
	RoleIDs       []string `json:"role_ids"`
}

func discordRoleSync(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(os.Getenv("AFX_DISCORD_SYNC_TOKEN"))
	if len(token) < 32 {
		http.Error(w, "Discord role sync is not configured.", http.StatusServiceUnavailable)
		return
	}
	if !bearerTokenMatches(r, token) {
		http.Error(w, "Unauthorized.", http.StatusUnauthorized)
		return
	}
	cfg, err := discordRoleConfigFromEnv()
	if err != nil {
		http.Error(w, "Discord role sync is not configured.", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request discordRoleSyncRequest
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, "Invalid role sync payload.", http.StatusBadRequest)
		return
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		http.Error(w, "Invalid role sync payload.", http.StatusBadRequest)
		return
	}
	if request.GuildID != cfg.GuildID || !isDiscordSnowflake(request.DiscordUserID) || request.RoleIDs == nil || len(request.RoleIDs) > 1000 {
		http.Error(w, "Invalid role sync payload.", http.StatusBadRequest)
		return
	}
	for _, roleID := range request.RoleIDs {
		if !isDiscordSnowflake(roleID) {
			http.Error(w, "Invalid role sync payload.", http.StatusBadRequest)
			return
		}
	}

	roleIDs := append([]string(nil), request.RoleIDs...)
	accMu.Lock()
	if acc == nil {
		accMu.Unlock()
		http.Error(w, "Account data is unavailable.", http.StatusServiceUnavailable)
		return
	}
	var user *User
	var linkKey string
	var link DiscordAccountLink
	for key, candidate := range acc.DiscordLinks {
		if candidate.DiscordUserID == request.DiscordUserID {
			linkKey = key
			link = candidate
			user = userByID(mustParseAccountID(key))
			break
		}
	}
	if user == nil {
		accMu.Unlock()
		http.Error(w, "No linked website account was found.", http.StatusNotFound)
		return
	}
	applyDiscordRoleSnapshot(user, &link, cfg, roleIDs, time.Now())
	user.UpdatedAt = time.Now().UnixMilli()
	acc.DiscordLinks[linkKey] = link
	saveAccountsLocked()
	accMu.Unlock()
	sendJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func mustParseAccountID(value string) int64 {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}
