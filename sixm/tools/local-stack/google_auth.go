package main

// Google "Sign in with Google" for SIXM.
//
// Credentials are read from the environment OR from a file next to the
// executable — whichever the operator prefers. Environment wins.
//
//	SIXM_GOOGLE_CLIENT_ID      OAuth client id
//	SIXM_GOOGLE_CLIENT_SECRET  OAuth client secret
//	SIXM_PUBLIC_URL            public base URL for the OAuth callback
//	                            (default https://nsmultiplayer.com)
//	SIXM_GOOGLE_TOKEN_URL / SIXM_GOOGLE_USERINFO_URL
//	                        optional overrides (used by tests)
//
// File options, checked in the exe folder first and then the working folder:
//
//	google_oauth.txt        line 1 = client id, line 2 = client secret
//	google_client_secret.json   the JSON Google gives you to download
//	client_secret_*.json    same file, exactly as Google names it
//
// When Google is not configured the endpoints answer with a plain 503 and the
// buttons are hidden — success is never faked.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	googleCredMu     sync.Mutex
	googleResolved   bool
	googleRescanAt   time.Time
	googleLoggedOff  bool
	googleClientID   string
	googleClientSec  string
	googleCredSource string
)

// googleCredFilePaths lists where an operator may drop the downloaded
// credential file, in priority order. The exe folder comes first because that
// is where SIXM-Masterlist.exe is started from on the server.
func googleCredFilePaths() []string {
	var dirs []string
	seenDir := map[string]bool{}
	add := func(d string) {
		if d != "" && !seenDir[d] {
			seenDir[d] = true
			dirs = append(dirs, d)
		}
	}
	if exe, err := os.Executable(); err == nil {
		add(filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		add(wd)
	}
	var out []string
	seen := map[string]bool{}
	push := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, d := range dirs {
		push(filepath.Join(d, "google_oauth.txt"))
		push(filepath.Join(d, "google_client_secret.json"))
		// also a config/ subfolder, and any case of the usual names
		for _, sub := range []string{"", "config", "Config"} {
			base := d
			if sub != "" {
				base = filepath.Join(d, sub)
			}
			for _, pat := range []string{"client_secret_*", "google_client_secret*", "google_oauth*", "google_auth*.json"} {
				if matches, err := filepath.Glob(filepath.Join(base, pat)); err == nil {
					for _, m := range matches {
						push(m)
					}
				}
			}
		}
	}
	return out
}

// parseGoogleCredFile understands both the two-line text file and Google's
// own JSON download ({"web": {"client_id": ..., "client_secret": ...}}).
func parseGoogleCredFile(path string) (id, secret string, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	body := string(b)
	// Sniff by content, not extension: Windows often saves "file.json.txt".
	if strings.HasPrefix(strings.TrimSpace(body), "{") {
		var doc struct {
			Web *struct {
				ClientID     string `json:"client_id"`
				ClientSecret string `json:"client_secret"`
			} `json:"web"`
			Installed *struct {
				ClientID     string `json:"client_id"`
				ClientSecret string `json:"client_secret"`
			} `json:"installed"`
		}
		if json.Unmarshal(b, &doc) == nil {
			if doc.Web != nil && doc.Web.ClientID != "" && doc.Web.ClientSecret != "" {
				return strings.TrimSpace(doc.Web.ClientID), strings.TrimSpace(doc.Web.ClientSecret), true
			}
			if doc.Installed != nil && doc.Installed.ClientID != "" && doc.Installed.ClientSecret != "" {
				return strings.TrimSpace(doc.Installed.ClientID), strings.TrimSpace(doc.Installed.ClientSecret), true
			}
		}
	}
	// plain text: first non-empty line = id, second = secret
	var lines []string
	for _, ln := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" && !strings.HasPrefix(ln, "#") {
			lines = append(lines, ln)
		}
	}
	if len(lines) >= 2 {
		return lines[0], lines[1], true
	}
	return "", "", false
}

// resolveGoogleCreds loads the OAuth client from the environment or the
// credential file. Once configured the values are kept; while unconfigured it
// re-scans (at most every few seconds) so an operator can drop the JSON next to
// the exe and see the button appear without restarting. The secret is never
// written to the log.
func resolveGoogleCreds() {
	googleCredMu.Lock()
	defer googleCredMu.Unlock()
	if googleResolved && googleClientID != "" {
		return
	}
	// Environment first: two cheap reads, so a value set at any point is picked
	// up immediately.
	if id := strings.TrimSpace(os.Getenv("SIXM_GOOGLE_CLIENT_ID")); id != "" {
		if sec := strings.TrimSpace(os.Getenv("SIXM_GOOGLE_CLIENT_SECRET")); sec != "" {
			googleClientID, googleClientSec, googleCredSource = id, sec, "environment"
			googleResolved = true
			log.Printf("[google-auth] configured from environment (client %s)", shortClientID(id))
			return
		}
	}
	// File scan hits the disk, so throttle it while unconfigured.
	if !googleRescanAt.IsZero() && time.Since(googleRescanAt) < 5*time.Second {
		return
	}
	googleRescanAt = time.Now()
	// Credentials saved from the admin page.
	if id, sec, ok := googleStoreRead(); ok {
		googleClientID, googleClientSec, googleCredSource = id, sec, "saved in /admin/google"
		googleResolved = true
		log.Printf("[google-auth] configured from %s (client %s)", googleStoreFile, shortClientID(id))
		return
	}
	for _, p := range googleCredFilePaths() {
		if id, sec, ok := parseGoogleCredFile(p); ok {
			googleClientID, googleClientSec, googleCredSource = id, sec, p
			googleResolved = true
			log.Printf("[google-auth] configured from %s (client %s)", p, shortClientID(id))
			return
		}
	}
	googleClientID, googleClientSec, googleCredSource = "", "", ""
	googleResolved = true
	if !googleLoggedOff {
		googleLoggedOff = true
		log.Printf("[google-auth] not configured — set SIXM_GOOGLE_CLIENT_ID/SECRET or drop google_client_secret.json next to the exe; Google buttons stay hidden")
	}
}

func shortClientID(id string) string {
	if len(id) <= 14 {
		return id
	}
	return id[:10] + "…" + id[len(id)-16:]
}

func googleEnabled() bool {
	resolveGoogleCreds()
	return googleClientID != "" && googleClientSec != ""
}

func publicBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("SIXM_PUBLIC_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://nsmultiplayer.com"
}

func googleTokenURL() string {
	if v := strings.TrimSpace(os.Getenv("SIXM_GOOGLE_TOKEN_URL")); v != "" {
		return v
	}
	return "https://oauth2.googleapis.com/token"
}

func googleUserinfoURL() string {
	if v := strings.TrimSpace(os.Getenv("SIXM_GOOGLE_USERINFO_URL")); v != "" {
		return v
	}
	return "https://openidconnect.googleapis.com/v1/userinfo"
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func googleAuthStart(w http.ResponseWriter, r *http.Request) {
	if !googleEnabled() {
		http.Error(w, "Google Sign-In is not configured on this server. Set SIXM_GOOGLE_CLIENT_ID and SIXM_GOOGLE_CLIENT_SECRET, or place google_client_secret.json next to SIXM-Masterlist.exe.", http.StatusServiceUnavailable)
		return
	}
	state := randomHex(16)
	http.SetCookie(w, &http.Cookie{Name: "sixm_g_state", Value: state, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 600})
	next := r.URL.Query().Get("next")
	q := url.Values{
		"client_id":     {googleClientID},
		"redirect_uri":  {publicBaseURL() + "/auth/google/callback"},
		"response_type": {"code"},
		"scope":         {"openid email profile"},
		"state":         {state},
		"prompt":        {"select_account"},
	}
	if next != "" {
		q.Set("next", next)
	}
	http.Redirect(w, r, "https://accounts.google.com/o/oauth2/v2/auth?"+q.Encode(), http.StatusFound)
}

type googleUserinfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

func googleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if !googleEnabled() {
		http.Error(w, "Google Sign-In is not configured on this server.", http.StatusServiceUnavailable)
		return
	}
	_ = r.ParseForm()
	if errMsg := r.FormValue("error"); errMsg != "" {
		http.Error(w, "Google sign-in was cancelled or denied ("+errMsg+").", http.StatusBadRequest)
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	state := strings.TrimSpace(r.FormValue("state"))
	c, err := r.Cookie("sixm_g_state")
	if code == "" || state == "" || err != nil || c.Value != state {
		http.Error(w, "Google sign-in state mismatch — please try again.", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "sixm_g_state", Value: "", Path: "/", MaxAge: -1})

	// Exchange the authorization code for tokens.
	form := url.Values{
		"code":          {code},
		"client_id":     {googleClientID},
		"client_secret": {googleClientSec},
		"redirect_uri":  {publicBaseURL() + "/auth/google/callback"},
		"grant_type":    {"authorization_code"},
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.PostForm(googleTokenURL(), form)
	if err != nil {
		log.Printf("[google-auth] token exchange failed: %v", err)
		http.Error(w, "Could not reach Google to complete sign-in. Please try again.", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(body, &tok)
	if resp.StatusCode != http.StatusOK || tok.AccessToken == "" {
		log.Printf("[google-auth] token exchange rejected: HTTP %d %s", resp.StatusCode, tok.Error)
		http.Error(w, "Google rejected the sign-in attempt. Please try again.", http.StatusBadGateway)
		return
	}

	// Fetch the verified identity.
	req, _ := http.NewRequest("GET", googleUserinfoURL(), nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	uResp, err := client.Do(req)
	if err != nil {
		log.Printf("[google-auth] userinfo failed: %v", err)
		http.Error(w, "Could not read your Google profile. Please try again.", http.StatusBadGateway)
		return
	}
	defer uResp.Body.Close()
	uBody, _ := io.ReadAll(io.LimitReader(uResp.Body, 1<<20))
	var gu googleUserinfo
	_ = json.Unmarshal(uBody, &gu)
	if uResp.StatusCode != http.StatusOK || gu.Email == "" {
		log.Printf("[google-auth] userinfo rejected: HTTP %d", uResp.StatusCode)
		http.Error(w, "Google did not share an email address for this account.", http.StatusBadGateway)
		return
	}
	if !gu.EmailVerified {
		http.Error(w, "Your Google account's email address is not verified by Google.", http.StatusForbidden)
		return
	}

	accMu.Lock()
	var user *User
	for i := range acc.Users {
		if (gu.Sub != "" && acc.Users[i].GoogleID == gu.Sub) || strings.EqualFold(acc.Users[i].Email, gu.Email) {
			user = &acc.Users[i]
			break
		}
	}
	now := time.Now().UnixMilli()
	if user == nil {
		un := uniqueUsernameFromEmail(gu.Email)
		disp := gu.Name
		if disp == "" {
			disp = un
		}
		acc.Users = append(acc.Users, User{
			ID:            acc.NextID,
			Username:      un,
			DisplayName:   disp,
			Email:         gu.Email,
			GoogleID:      gu.Sub,
			EmailVerified: true,
			Role:          "user",
			CreatedAt:     now,
			UpdatedAt:     now,
			LastLogin:     now,
		})
		acc.NextID++
		user = &acc.Users[len(acc.Users)-1]
		log.Printf("[google-auth] created account %s (id %d) via Google", user.Username, user.ID)
	} else {
		user.GoogleID = gu.Sub
		user.EmailVerified = true
		user.LastLogin = now
		user.UpdatedAt = now
	}
	tokSess := newSession(user.ID)
	userCopy := *user
	saveAccountsLocked()
	accMu.Unlock()

	http.SetCookie(w, &http.Cookie{Name: "sixm_session", Value: tokSess, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
	recordWebsiteLoginForClientAuth(userCopy.ID)
	next := r.FormValue("next")
	if next == "" {
		next = r.URL.Query().Get("next")
	}
	http.Redirect(w, r, safeRedirectTarget(next), http.StatusSeeOther)
}

// uniqueUsernameFromEmail builds a free AFX username from a Google email.
func uniqueUsernameFromEmail(email string) string {
	base := strings.ToLower(strings.SplitN(email, "@", 2)[0])
	base = strings.Map(func(ch rune) rune {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			return ch
		}
		return -1
	}, base)
	if len(base) < 3 {
		base = "afx_" + base
	}
	if len(base) > 20 {
		base = base[:20]
	}
	name := base
	for i := 2; findUser(name) != nil; i++ {
		name = fmt.Sprintf("%s_%d", base, i)
		if i > 500 {
			name = base + "_" + randomHex(3)
			break
		}
	}
	return name
}
