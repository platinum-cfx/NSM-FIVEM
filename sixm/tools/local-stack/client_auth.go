// SIXM Client in-app authentication bridge (cfx-ui Discourse RSA User-Api-Key + in-app AuthForm + legitimacy.dll /l/api/validate/discourse)
// and automatic local UI bundle repair (rewriting the old Discord redirect in citizen/ui.zip to http://127.0.0.1).
package main

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type pendingAuthReq struct {
	ClientID     string
	Nonce        string
	PublicKeyPEM string
	AppName      string
	AuthRedirect string
	AuthorizedBy int64
	PayloadB64   string
	CreatedAt    time.Time
}

var (
	clientAuthMu       sync.Mutex
	pendingAuthByNonce = map[string]*pendingAuthReq{}
	latestPendingNonce string
)

func hasPendingClientAuth() bool {
	clientAuthMu.Lock()
	defer clientAuthMu.Unlock()
	if latestPendingNonce == "" {
		return false
	}
	req, ok := pendingAuthByNonce[latestPendingNonce]
	return ok && time.Since(req.CreatedAt) < 30*time.Minute && req.PayloadB64 == ""
}

// authorizeLatestPendingClientAuth is only used after an authenticated user explicitly
// clicks “Authorize Waiting SIXM Client”. Ordinary website logins never authorize a
// client globally or attach their account to other pending client requests.
func authorizeLatestPendingClientAuth(userID int64) bool {
	if userID <= 0 {
		return false
	}

	clientAuthMu.Lock()
	nonce := latestPendingNonce
	req, ok := pendingAuthByNonce[nonce]
	if !ok || time.Since(req.CreatedAt) >= 30*time.Minute || req.PayloadB64 != "" ||
		(req.AuthorizedBy != 0 && req.AuthorizedBy != userID) {
		clientAuthMu.Unlock()
		return false
	}
	req.AuthorizedBy = userID
	req.PayloadB64 = ""
	request := *req
	clientAuthMu.Unlock()

	if request.PublicKeyPEM == "" {
		return true
	}
	payload, err := buildEncryptedClientPayload(userID, request.ClientID, request.Nonce, request.PublicKeyPEM, request.AppName)
	if err != nil {
		return false
	}
	clientAuthMu.Lock()
	authorized := false
	if current, exists := pendingAuthByNonce[nonce]; exists && current == req && current.AuthorizedBy == userID {
		current.PayloadB64 = payload
		authorized = true
	}
	clientAuthMu.Unlock()
	return authorized
}

func parseRSAPublicKeyPEM(pemStr string) (*rsa.PublicKey, error) {
	pemStr = strings.TrimSpace(pemStr)
	if pemStr == "" {
		return nil, errors.New("missing public_key")
	}
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, errors.New("invalid public_key PEM")
	}
	if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaPub, ok := pub.(*rsa.PublicKey); ok {
			return rsaPub, nil
		}
	}
	if rsaPub, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		return rsaPub, nil
	}
	return nil, errors.New("unsupported RSA public key format")
}

func issueClientApiKey(userID int64, clientID, appName string) string {
	accMu.Lock()
	defer accMu.Unlock()
	if acc.ClientTokens == nil {
		acc.ClientTokens = map[string]ClientToken{}
	}
	if clientID == "" {
		b := make([]byte, 16)
		rand.Read(b)
		clientID = hex.EncodeToString(b)
	}
	// Reuse existing token for same (userID, clientID) if present
	for tok, ct := range acc.ClientTokens {
		if ct.UserID == userID && ct.ClientID == clientID {
			ct.LastUsed = time.Now().Unix()
			acc.ClientTokens[tok] = ct
			saveAccountsLocked()
			return tok
		}
	}
	raw := make([]byte, 24)
	rand.Read(raw)
	tok := "sixm_uapi_" + hex.EncodeToString(raw)
	acc.ClientTokens[tok] = ClientToken{
		Token:     tok,
		UserID:    userID,
		ClientID:  clientID,
		AppName:   appName,
		CreatedAt: time.Now().Unix(),
		LastUsed:  time.Now().Unix(),
	}
	saveAccountsLocked()
	return tok
}

func buildEncryptedClientPayload(userID int64, clientID, nonce, pubKeyPEM, appName string) (string, error) {
	rsaPub, err := parseRSAPublicKeyPEM(pubKeyPEM)
	if err != nil {
		return "", err
	}
	apiKey := issueClientApiKey(userID, clientID, appName)
	plainObj := map[string]string{
		"key":   apiKey,
		"nonce": nonce,
	}
	plainBytes, _ := json.Marshal(plainObj)
	cipherBytes, err := rsa.EncryptPKCS1v15(rand.Reader, rsaPub, plainBytes)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(cipherBytes), nil
}

func userFromClientRequest(r *http.Request) *User {
	apiKey := strings.TrimSpace(r.Header.Get("User-Api-Key"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(r.URL.Query().Get("api_key"))
	}
	if apiKey == "" {
		apiKey = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if apiKey == "" && (strings.TrimSpace(r.Header.Get("Authorization")) != "" ||
		strings.TrimSpace(r.Header.Get("Api-Key")) != "" ||
		strings.TrimSpace(r.Header.Get("X-CitizenFX-Token")) != "") {
		// These are explicit credentials, but they are not SIXM client API keys.
		// Do not silently downgrade an unsupported or invalid credential to a
		// potentially unrelated browser session.
		return nil
	}

	// An explicit API key is the credential. If it is unknown or invalid, do not
	// substitute another account based on a client ID, recent website login, or
	// the first stored account.
	if apiKey != "" {
		accMu.Lock()
		if acc != nil && acc.ClientTokens != nil {
			if ct, ok := acc.ClientTokens[apiKey]; ok {
				if u := userByID(ct.UserID); u != nil && (!u.Banned || u.IsFounderAccount()) {
					ct.LastUsed = time.Now().Unix()
					acc.ClientTokens[apiKey] = ct
					cp := *u
					accMu.Unlock()
					return &cp
				}
			}
		}
		accMu.Unlock()
		return nil
	}

	// A browser session is accepted only when no API-key credential was supplied.
	// A client ID is metadata, not proof of account ownership.
	if u := currentUser(r); u != nil {
		accMu.Lock()
		cp := *u
		accMu.Unlock()
		return &cp
	}
	return nil
}

func parseAnyForm(r *http.Request) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "multipart/form-data") {
		_ = r.ParseMultipartForm(8 << 20)
	} else {
		_ = r.ParseForm()
	}
}

// ---- /user-api-key/new and /f/user-api-key/new ----

func serveUserAPIKeyNew(w http.ResponseWriter, r *http.Request) {
	parseAnyForm(r)
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	nonce := strings.TrimSpace(r.FormValue("nonce"))
	pubKey := strings.TrimSpace(r.FormValue("public_key"))
	appName := strings.TrimSpace(r.FormValue("application_name"))
	authRedirect := strings.TrimSpace(r.FormValue("auth_redirect"))
	scopes := strings.TrimSpace(r.FormValue("scopes"))

	if appName == "" {
		appName = "SIXM Client"
	}
	if scopes == "" {
		scopes = "session_info,read,write"
	}
	if authRedirect == "" || strings.HasPrefix(authRedirect, "fivem://") {
		authRedirect = "sixm://accept-auth"
	}

	clientAuthMu.Lock()
	if nonce != "" {
		req, exists := pendingAuthByNonce[nonce]
		if !exists {
			req = &pendingAuthReq{CreatedAt: time.Now()}
			pendingAuthByNonce[nonce] = req
		}
		if clientID != "" {
			req.ClientID = clientID
		}
		req.Nonce = nonce
		if pubKey != "" {
			req.PublicKeyPEM = pubKey
		}
		req.AppName = appName
		req.AuthRedirect = authRedirect
		latestPendingNonce = nonce
	}
	clientAuthMu.Unlock()

	action := ""
	hasCredentialInput := false
	if r.Method == http.MethodPost {
		action = strings.TrimSpace(r.FormValue("action"))
		hasCredentialInput = strings.TrimSpace(r.FormValue("username")) != "" ||
			strings.TrimSpace(r.FormValue("login")) != "" ||
			strings.TrimSpace(r.FormValue("password")) != "" ||
			strings.TrimSpace(r.FormValue("email")) != ""
	}
	u := currentUser(r)
	if r.Method == http.MethodPost && action == "authorize" && nonce == "" {
		renderPage(w, r, "client_auth.tmpl", map[string]interface{}{
			"Title":        "Sign In to SIXM Client",
			"User":         u,
			"Authorized":   false,
			"Error":        "No pending SIXM Client request was provided. Open the authorization page from the SIXM app and try again.",
			"ClientID":     clientID,
			"Nonce":        nonce,
			"PublicKey":    pubKey,
			"AppName":      appName,
			"AuthRedirect": authRedirect,
			"Scopes":       scopes,
		})
		return
	}
	if r.Method == http.MethodPost {
		// Credentials explicitly entered on this form take precedence over any
		// older website session cookie. A failed sign-in must never authorize the
		// account left in that cookie instead.
		if action == "login" || action == "register" || hasCredentialInput ||
			(action != "" && action != "authorize") {
			u = nil
		}
	}

	// Handle POST (either login, register, or authorize button on the client_auth page)
	if r.Method == http.MethodPost {
		if u == nil && (action == "login" || action == "register" || action == "") {
			un := strings.TrimSpace(r.FormValue("username"))
			if un == "" {
				un = strings.TrimSpace(r.FormValue("login"))
			}
			pw := r.FormValue("password")
			email := strings.TrimSpace(r.FormValue("email"))
			if (action == "login" || (action == "" && hasCredentialInput)) && (un == "" || pw == "") {
				clearCurrentUserSession(w, r)
				renderPage(w, r, "client_auth.tmpl", map[string]interface{}{
					"Title": "Sign In to SIXM Client", "Error": "Enter your username and password.",
					"ClientID": clientID, "Nonce": nonce, "PublicKey": pubKey, "AppName": appName, "AuthRedirect": authRedirect, "Scopes": scopes,
				})
				return
			}
			if action == "register" {
				if len(un) < 3 || len(pw) < 6 {
					renderPage(w, r, "client_auth.tmpl", map[string]interface{}{
						"Title": "Sign In to SIXM Client", "Error": "Username needs 3+ characters and password needs 6+ characters.",
						"ClientID": clientID, "Nonce": nonce, "PublicKey": pubKey, "AppName": appName, "AuthRedirect": authRedirect, "Scopes": scopes,
					})
					return
				}
				accMu.Lock()
				if existing := findUser(un); existing != nil {
					if existing.Pass == "" && len(pw) >= 6 {
						existing.Pass = bcryptHash(pw)
						if email != "" {
							existing.Email = email
						}
						now := time.Now().UnixMilli()
						existing.UpdatedAt = now
						existing.LastLogin = now
						tok := newSession(existing.ID)
						cp := *existing
						saveAccountsLocked()
						accMu.Unlock()
						http.SetCookie(w, &http.Cookie{Name: "sixm_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
						u = &cp
					} else {
						accMu.Unlock()
						renderPage(w, r, "client_auth.tmpl", map[string]interface{}{
							"Title": "Sign In to SIXM Client", "Error": "That username is already taken.",
							"ClientID": clientID, "Nonce": nonce, "PublicKey": pubKey, "AppName": appName, "AuthRedirect": authRedirect, "Scopes": scopes,
						})
						return
					}
				} else {
					role := "user"
					if strings.EqualFold(un, ownerName) {
						role = "owner"
					}
					now := time.Now().UnixMilli()
					newUser := User{
						ID: acc.NextID, Username: un, DisplayName: un, Email: email,
						Pass: bcryptHash(pw), Role: role, CreatedAt: now, UpdatedAt: now, LastLogin: now,
					}
					acc.NextID++
					acc.Users = append(acc.Users, newUser)
					tok := newSession(newUser.ID)
					saveAccountsLocked()
					accMu.Unlock()
					http.SetCookie(w, &http.Cookie{Name: "sixm_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
					u = &newUser
				}
			} else if un != "" {
				accMu.Lock()
				found := findUserByLoginOrEmail(un)
				if found != nil && found.Pass == "" && len(pw) >= 6 {
					found.Pass = bcryptHash(pw)
					found.UpdatedAt = time.Now().UnixMilli()
				}
				if found == nil || !bcryptCheck(found.Pass, pw) {
					accMu.Unlock()
					clearCurrentUserSession(w, r)
					renderPage(w, r, "client_auth.tmpl", map[string]interface{}{
						"Title": "Sign In to SIXM Client", "Error": "Wrong username or password.",
						"ClientID": clientID, "Nonce": nonce, "PublicKey": pubKey, "AppName": appName, "AuthRedirect": authRedirect, "Scopes": scopes,
					})
					return
				}
				found.LastLogin = time.Now().UnixMilli()
				tok := newSession(found.ID)
				cp := *found
				saveAccountsLocked()
				accMu.Unlock()
				http.SetCookie(w, &http.Cookie{Name: "sixm_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
				u = &cp
			}
		}

		if u != nil && (action == "authorize" || action == "login" || action == "register" || hasCredentialInput) {
			var payloadB64 string
			var err error
			if pubKey != "" && nonce != "" {
				payloadB64, err = buildEncryptedClientPayload(u.ID, clientID, nonce, pubKey, appName)
				if err == nil {
					clientAuthMu.Lock()
					if req, ok := pendingAuthByNonce[nonce]; ok {
						req.AuthorizedBy = u.ID
						req.PayloadB64 = payloadB64
					}
					clientAuthMu.Unlock()
				}
			}
			var redirectURI, fallbackURI string
			if payloadB64 != "" {
				q := "payload=" + url.QueryEscape(payloadB64)
				redirectURI = "sixm://accept-auth?" + q
				fallbackURI = "fivem://accept-auth?" + q
			}
			renderPage(w, r, "client_auth.tmpl", map[string]interface{}{
				"Title":        "Authorized SIXM Client",
				"User":         u,
				"Authorized":   true,
				"RedirectURI":  redirectURI,
				"FallbackURI":  fallbackURI,
				"ClientID":     clientID,
				"Nonce":        nonce,
				"PublicKey":    pubKey,
				"AppName":      appName,
				"AuthRedirect": authRedirect,
				"Scopes":       scopes,
			})
			return
		}
	}

	renderPage(w, r, "client_auth.tmpl", map[string]interface{}{
		"Title":        "Sign In to SIXM Client",
		"User":         u,
		"Authorized":   false,
		"ClientID":     clientID,
		"Nonce":        nonce,
		"PublicKey":    pubKey,
		"AppName":      appName,
		"AuthRedirect": authRedirect,
		"Scopes":       scopes,
	})
}

// serveUserAPIKeyCreate handles POST /user-api-key and POST /f/user-api-key (called by SIXM.exe's syntheticAuth() after POST /session).
func serveUserAPIKeyCreate(w http.ResponseWriter, r *http.Request) {
	parseAnyForm(r)
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	nonce := strings.TrimSpace(r.FormValue("nonce"))
	pubKey := strings.TrimSpace(r.FormValue("public_key"))
	appName := strings.TrimSpace(r.FormValue("application_name"))
	if appName == "" {
		appName = "SIXM Client"
	}

	// This endpoint issues a credential, so it requires the account's actual
	// website session. Never infer a user from a recent login or a client ID.
	u := currentUser(r)
	if u == nil {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "not_logged_in"})
		return
	}
	if nonce == "" || len(nonce) > 512 || pubKey == "" {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "missing nonce or public_key"})
		return
	}

	payloadB64, err := buildEncryptedClientPayload(u.ID, clientID, nonce, pubKey, appName)
	if err != nil {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	clientAuthMu.Lock()
	req, ok := pendingAuthByNonce[nonce]
	if !ok {
		req = &pendingAuthReq{CreatedAt: time.Now()}
		pendingAuthByNonce[nonce] = req
	}
	req.ClientID = clientID
	req.Nonce = nonce
	req.PublicKeyPEM = pubKey
	req.AppName = appName
	req.AuthorizedBy = u.ID
	req.PayloadB64 = payloadB64
	latestPendingNonce = nonce
	clientAuthMu.Unlock()

	// syntheticAuth() in discourse.service.ts uses fetch('/user-api-key', { method: 'POST', ... })
	// and inspects new URL(authKeyResponse.url).searchParams.get('payload').
	// Redirecting (302 Found) to /api/auth/complete?payload=... causes fetch() to follow the redirect
	// to a 200 OK local URL whose .url property contains ?payload=...
	target := "/api/auth/complete?payload=" + url.QueryEscape(payloadB64)
	http.Redirect(w, r, target, http.StatusFound)
}

func serveClientAuthComplete(w http.ResponseWriter, r *http.Request) {
	payload := r.URL.Query().Get("payload")
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"payload": payload,
	})
}

// ---- Discourse in-app login & registration endpoints (/session/csrf.json, /session, /session/hp.json, /u, /u/check_*) ----

func serveDiscourseCSRF(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, http.StatusOK, map[string]string{
		"csrf": "sixm-csrf-token",
	})
}

func serveDiscourseHoneypot(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, http.StatusOK, map[string]string{
		"value":     "sixm_hp_val",
		"challenge": "sixm_hp_chal",
	})
}

func serveDiscourseCheckEmail(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"success": "OK",
	})
}

func serveDiscourseCheckUsername(w http.ResponseWriter, r *http.Request) {
	un := strings.TrimSpace(r.URL.Query().Get("username"))
	if len(un) < 3 {
		sendJSON(w, http.StatusOK, map[string]interface{}{
			"available": false,
			"errors":    []string{"Username must be at least 3 characters."},
		})
		return
	}
	accMu.Lock()
	existing := findUser(un)
	// Allow claiming a seeded account whose password has not been set yet
	taken := existing != nil && existing.Pass != ""
	accMu.Unlock()
	if taken {
		sendJSON(w, http.StatusOK, map[string]interface{}{
			"available":  false,
			"suggestion": un + "1",
		})
		return
	}
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"available": true,
	})
}

// serveDiscourseCreateSession handles POST /session and POST /f/session from SIXM.exe's in-app login modal.
func serveDiscourseCreateSession(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete || strings.HasSuffix(r.URL.Path, "/forgot_password") {
		sendJSON(w, http.StatusOK, map[string]interface{}{"success": "OK", "user_found": true})
		return
	}
	parseAnyForm(r)
	login := strings.TrimSpace(r.FormValue("login"))
	if login == "" {
		login = strings.TrimSpace(r.FormValue("username"))
	}
	if login == "" {
		login = strings.TrimSpace(r.FormValue("email"))
	}
	pw := r.FormValue("password")

	if login == "" && strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "json") {
		var body struct {
			Login    string `json:"login"`
			Username string `json:"username"`
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Login != "" {
			login = strings.TrimSpace(body.Login)
		} else if body.Username != "" {
			login = strings.TrimSpace(body.Username)
		} else {
			login = strings.TrimSpace(body.Email)
		}
		pw = body.Password
	}

	accMu.Lock()
	u := findUserByLoginOrEmail(login)
	if u != nil && u.Pass == "" && len(pw) >= 6 {
		// First login to a seeded account (such as Cravenz) initializes its password.
		u.Pass = bcryptHash(pw)
		u.UpdatedAt = time.Now().UnixMilli()
		log.Printf("[discourse-auth] initialized password on first in-app login for %s (role %s)", u.Username, u.Role)
	}
	if u == nil || !bcryptCheck(u.Pass, pw) {
		accMu.Unlock()
		clearCurrentUserSession(w, r)
		sendJSON(w, http.StatusOK, map[string]interface{}{
			"error": "Wrong username/email or password.",
		})
		return
	}
	u.LastLogin = time.Now().UnixMilli()
	tok := newSession(u.ID)
	userCopy := *u
	saveAccountsLocked()
	accMu.Unlock()

	http.SetCookie(w, &http.Cookie{Name: "sixm_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})

	isStaff := roleAtLeast(userCopy.Role, "staff")
	isAdmin := roleAtLeast(userCopy.Role, "admin")
	log.Printf("[discourse-auth] in-app session login for %s (role %s)", userCopy.Username, userCopy.Role)
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"user": map[string]interface{}{
			"id":              userCopy.ID,
			"username":        userCopy.Username,
			"name":            userCopy.EffectiveDisplayName(),
			"avatar_template": userCopy.AvatarTemplate(),
			"title":           userCopy.EffectiveTitle(),
			"admin":           isAdmin,
			"moderator":       isStaff,
			"trust_level":     4,
		},
	})
}

// serveDiscourseCreateUser handles POST /u and POST /f/u from SIXM.exe's in-app registration form.
func serveDiscourseCreateUser(w http.ResponseWriter, r *http.Request) {
	parseAnyForm(r)
	email := strings.TrimSpace(r.FormValue("email"))
	un := strings.TrimSpace(r.FormValue("username"))
	pw := r.FormValue("password")

	if un == "" && email != "" {
		if idx := strings.IndexByte(email, '@'); idx > 0 {
			un = email[:idx]
		} else {
			un = email
		}
	}
	if len(un) < 3 || len(pw) < 6 {
		sendJSON(w, http.StatusOK, map[string]interface{}{
			"success": false,
			"message": "Username must be 3+ characters and password must be 6+ characters.",
		})
		return
	}

	accMu.Lock()
	if existing := findUser(un); existing != nil {
		if existing.Pass == "" {
			existing.Pass = bcryptHash(pw)
			if email != "" {
				existing.Email = email
			}
			now := time.Now().UnixMilli()
			existing.UpdatedAt = now
			existing.LastLogin = now
			tok := newSession(existing.ID)
			cp := *existing
			saveAccountsLocked()
			accMu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "sixm_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
			sendJSON(w, http.StatusOK, map[string]interface{}{
				"success": true,
				"active":  true,
				"message": "Account activated! Click Log In to continue.",
				"user_id": cp.ID,
			})
			return
		}
		accMu.Unlock()
		sendJSON(w, http.StatusOK, map[string]interface{}{
			"success": false,
			"message": "That username is already taken.",
		})
		return
	}

	role := "user"
	if strings.EqualFold(un, ownerName) {
		role = "owner"
	}
	now := time.Now().UnixMilli()
	newUser := User{
		ID:          acc.NextID,
		Username:    un,
		DisplayName: un,
		Email:       email,
		Pass:        bcryptHash(pw),
		Role:        role,
		CreatedAt:   now,
		UpdatedAt:   now,
		LastLogin:   now,
	}
	acc.NextID++
	acc.Users = append(acc.Users, newUser)
	tok := newSession(newUser.ID)
	saveAccountsLocked()
	accMu.Unlock()

	http.SetCookie(w, &http.Cookie{Name: "sixm_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
	log.Printf("[discourse-auth] in-app registered %s (id %d)", newUser.Username, newUser.ID)
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"active":  true,
		"message": "Account created! Click Log In to continue.",
		"user_id": newUser.ID,
	})
}

func bcryptHash(pw string) string {
	b, _ := bcrypt.GenerateFromPassword([]byte(pw), 10)
	return string(b)
}

func bcryptCheck(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// /account/connect-client allows a signed-in user on /account to push their session to a waiting SIXM client.
func accountConnectClient(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if authorizeLatestPendingClientAuth(u.ID) {
		renderAccountPageWithMsg(w, r, u, "SIXM Client sign-in authorized! If the SIXM app is open on the Link Account screen, it will sign you in automatically within 1 second.", "")
		return
	}
	renderAccountPageWithMsg(w, r, u, "", "No waiting SIXM Client link request was found. Open the client's Link Account screen and try again.")
}

// /api/auth/client-poll is polled by the SIXM client UI while waiting on the Link Account modal.
func apiClientAuthPoll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Nonce     string `json:"nonce"`
		ClientID  string `json:"clientId"`
		PublicKey string `json:"publicKey"`
	}
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	nonce := strings.TrimSpace(body.Nonce)
	if nonce == "" {
		nonce = strings.TrimSpace(r.URL.Query().Get("nonce"))
	}
	clientID := strings.TrimSpace(body.ClientID)
	if clientID == "" {
		clientID = strings.TrimSpace(r.URL.Query().Get("client_id"))
	}
	pubKey := strings.TrimSpace(body.PublicKey)

	if nonce == "" {
		sendJSON(w, http.StatusOK, map[string]interface{}{"ok": false})
		return
	}

	clientAuthMu.Lock()
	req, exists := pendingAuthByNonce[nonce]
	if !exists {
		req = &pendingAuthReq{
			ClientID:     clientID,
			Nonce:        nonce,
			PublicKeyPEM: pubKey,
			AppName:      "SIXM Client",
			CreatedAt:    time.Now(),
		}
		pendingAuthByNonce[nonce] = req
		latestPendingNonce = nonce
	} else {
		if clientID != "" && req.ClientID == "" {
			req.ClientID = clientID
		}
		if pubKey != "" && req.PublicKeyPEM == "" {
			req.PublicKeyPEM = pubKey
		}
	}
	authUserID := req.AuthorizedBy
	cachedPayload := req.PayloadB64
	reqClientID := req.ClientID
	reqPubKey := req.PublicKeyPEM
	reqAppName := req.AppName
	clientAuthMu.Unlock()

	if authUserID == 0 {
		sendJSON(w, http.StatusOK, map[string]interface{}{"ok": false, "waiting": true})
		return
	}

	if cachedPayload == "" && reqPubKey != "" {
		if p, err := buildEncryptedClientPayload(authUserID, reqClientID, nonce, reqPubKey, reqAppName); err == nil {
			clientAuthMu.Lock()
			if current, exists := pendingAuthByNonce[nonce]; exists && current == req && current.AuthorizedBy == authUserID {
				current.PayloadB64 = p
				cachedPayload = p
			}
			clientAuthMu.Unlock()
		}
	}

	if cachedPayload == "" {
		sendJSON(w, http.StatusOK, map[string]interface{}{"ok": false, "waiting": true})
		return
	}

	var currentUserObj map[string]interface{}
	var userObj map[string]interface{}
	accMu.Lock()
	if u := userByID(authUserID); u != nil {
		isStaff := roleAtLeast(u.Role, "staff")
		isAdmin := roleAtLeast(u.Role, "admin")
		currentUserObj = map[string]interface{}{
			"id":                 u.ID,
			"username":           u.Username,
			"name":               u.EffectiveDisplayName(),
			"avatar_template":    u.AvatarTemplate(),
			"title":              u.EffectiveTitle(),
			"admin":              isAdmin,
			"moderator":          isStaff,
			"staff":              isStaff,
			"trust_level":        4,
			"primary_group_name": u.Role,
		}
		userObj = map[string]interface{}{
			"id":              u.ID,
			"username":        u.Username,
			"name":            u.EffectiveDisplayName(),
			"title":           u.EffectiveTitle(),
			"bio_raw":         u.Bio,
			"bio_cooked":      u.Bio,
			"location":        u.Location,
			"website":         u.Website,
			"avatar_template": u.AvatarTemplate(),
			"admin":           isAdmin,
			"moderator":       isStaff,
			"trust_level":     4,
			"groups":          discourseGroupsForUser(u),
		}
	}
	accMu.Unlock()

	sendJSON(w, http.StatusOK, map[string]interface{}{
		"ok":           true,
		"payload":      cachedPayload,
		"current_user": currentUserObj,
		"user":         userObj,
	})
}

// ---- Discourse-compatible endpoints consumed by citizen/ui.zip & legitimacy.dll ----

func discourseGroupsForUser(u *User) []map[string]interface{} {
	groups := []map[string]interface{}{
		{"id": 10, "name": "trust_level_1"},
		{"id": 20, "name": "premium_sixm"},
		{"id": 21, "name": "patreon_enduser"},
	}
	if u != nil && roleAtLeast(u.Role, "staff") {
		groups = append(groups, map[string]interface{}{"id": 3, "name": "staff"})
	}
	return groups
}

func serveDiscourseCurrentSession(w http.ResponseWriter, r *http.Request) {
	u := userFromClientRequest(r)
	if u == nil {
		sendJSON(w, http.StatusForbidden, map[string]interface{}{"error": "not_logged_in"})
		return
	}
	isStaff := roleAtLeast(u.Role, "staff")
	isAdmin := roleAtLeast(u.Role, "admin")
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"current_user": map[string]interface{}{
			"id":                 u.ID,
			"username":           u.Username,
			"name":               u.EffectiveDisplayName(),
			"avatar_template":    u.AvatarTemplate(),
			"title":              u.EffectiveTitle(),
			"admin":              isAdmin,
			"moderator":          isStaff,
			"staff":              isStaff,
			"trust_level":        4,
			"primary_group_name": u.Role,
		},
	})
}

func serveDiscourseUserJSON(w http.ResponseWriter, r *http.Request, username string) {
	username = strings.TrimSuffix(username, ".json")
	accMu.Lock()
	found := findUserByLoginOrEmail(username)
	var u *User
	if found != nil {
		cp := *found
		u = &cp
	}
	accMu.Unlock()
	if u == nil {
		u = userFromClientRequest(r)
	}
	if u == nil {
		sendJSON(w, http.StatusNotFound, map[string]interface{}{"error": "not_found"})
		return
	}
	isStaff := roleAtLeast(u.Role, "staff")
	isAdmin := roleAtLeast(u.Role, "admin")
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"user": map[string]interface{}{
			"id":              u.ID,
			"username":        u.Username,
			"name":            u.EffectiveDisplayName(),
			"title":           u.EffectiveTitle(),
			"bio_raw":         u.Bio,
			"bio_cooked":      u.Bio,
			"location":        u.Location,
			"website":         u.Website,
			"avatar_template": u.AvatarTemplate(),
			"admin":           isAdmin,
			"moderator":       isStaff,
			"trust_level":     4,
			"groups":          discourseGroupsForUser(u),
		},
	})
}

func serveDiscourseSiteJSON(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"default_archetype": "regular",
		"groups": []map[string]interface{}{
			{"id": 3, "name": "staff"},
			{"id": 20, "name": "premium_sixm"},
			{"id": 21, "name": "patreon_enduser"},
		},
		"categories":     forumCategoriesJSON(),
		"auth_providers": []interface{}{},
	})
}

// serveDiscourseRouter handles any /f/... or /e/... request locally so SIXM.exe never proxies to forum.cfx.re.
func serveDiscourseRouter(w http.ResponseWriter, r *http.Request) {
	sub := r.URL.Path
	for _, pfx := range []string{"/f/", "/e/"} {
		if strings.HasPrefix(sub, pfx) {
			sub = "/" + strings.TrimPrefix(sub, pfx)
			break
		}
	}
	switch {
	case sub == "/" || sub == "":
		forumPage(w, r)
	case sub == "/session/csrf.json" || sub == "/session/csrf":
		serveDiscourseCSRF(w, r)
	case sub == "/session/hp.json" || sub == "/session/hp":
		serveDiscourseHoneypot(w, r)
	case sub == "/session/current.json" || sub == "/session/current":
		serveDiscourseCurrentSession(w, r)
	case sub == "/session" || strings.HasPrefix(sub, "/session/"):
		serveDiscourseCreateSession(w, r)
	case sub == "/user-api-key/new":
		serveUserAPIKeyNew(w, r)
	case sub == "/user-api-key":
		serveUserAPIKeyCreate(w, r)
	case sub == "/u/check_email.json" || sub == "/u/check_email" || sub == "/users/check_email.json":
		serveDiscourseCheckEmail(w, r)
	case sub == "/u/check_username.json" || sub == "/u/check_username" || sub == "/users/check_username.json":
		serveDiscourseCheckUsername(w, r)
	case (sub == "/u" || sub == "/users") && r.Method == http.MethodPost:
		serveDiscourseCreateUser(w, r)
	case strings.HasPrefix(sub, "/u/"):
		rest := strings.TrimPrefix(sub, "/u/")
		if strings.HasSuffix(rest, "/reset-password") {
			sendJSON(w, http.StatusOK, map[string]string{"success": "OK"})
			return
		}
		serveDiscourseUserJSON(w, r, rest)
	case sub == "/site" || sub == "/site.json":
		serveDiscourseSiteJSON(w, r)
	case sub == "/posts.json":
		serveDiscoursePostsJSON(w, r)
	default:
		sendJSON(w, http.StatusOK, map[string]interface{}{"success": "OK"})
	}
}

// serveValidateDiscourse handles /l/api/validate/discourse for legitimacy.dll (ConnectToNative.cpp).
func serveValidateDiscourse(w http.ResponseWriter, r *http.Request) {
	u := userFromClientRequest(r)
	if u == nil {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "invalid_token"})
		return
	}
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"user": map[string]interface{}{
			"id":       u.ID,
			"username": u.Username,
			"name":     u.EffectiveDisplayName(),
			"groups":   discourseGroupsForUser(u),
		},
	})
}

// ---- Automatic Local UI Bundle Repair (citizen/ui.zip & citizen/ui-big.zip) ----

const uiClientAuthPollSnippetLegacy = `<script id="sixm-client-auth-poll">(function(){var done="";setInterval(function(){try{var n=window.localStorage.getItem("lastAuthNonce")||"";var c=window.localStorage.getItem("clientId")||"";var t=window.localStorage.getItem("discourseAuthToken")||"";if(!n||t||n===done)return;var p="";try{var k=JSON.parse(window.localStorage.getItem("rsaKeys")||"{}");p=k.public||"";}catch(e){}fetch("http://127.0.0.1/api/auth/client-poll?nonce="+encodeURIComponent(n)+"&client_id="+encodeURIComponent(c),{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({nonce:n,clientId:c,publicKey:p})}).then(function(r){return r.json();}).then(function(d){if(d&&d.ok&&d.payload&&n!==done){done=n;window.postMessage({type:"authPayload",data:"payload="+encodeURIComponent(d.payload)},"*");}}).catch(function(){});}catch(e){}},1200);})();</script>`

const uiClientAuthPollSnippetV2 = `<script id="sixm-client-auth-poll-v2">(function(){var done="";setInterval(function(){try{var n=window.localStorage.getItem("lastAuthNonce")||"";var c=window.localStorage.getItem("clientId")||"";if(!n||n===done)return;var p="";try{var k=JSON.parse(window.localStorage.getItem("rsaKeys")||"{}");p=k.public||"";}catch(e){}fetch("http://127.0.0.1/api/auth/client-poll?nonce="+encodeURIComponent(n)+"&client_id="+encodeURIComponent(c),{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({nonce:n,clientId:c,publicKey:p})}).then(function(r){return r.json();}).then(function(d){if(d&&d.ok&&d.payload&&n!==done){done=n;window.postMessage({type:"authPayload",data:"payload="+encodeURIComponent(d.payload)},"*");}}).catch(function(){});}catch(e){}},1000);})();</script>`

const uiClientAuthPollSnippetV3 = `<script id="sixm-client-auth-poll-v3">(function(){var done="";setInterval(function(){try{var n=window.localStorage.getItem("lastAuthNonce")||"";var c=window.localStorage.getItem("clientId")||"";if(!n||n===done)return;var p="";try{var k=JSON.parse(window.localStorage.getItem("rsaKeys")||"{}");p=k.public||"";}catch(e){}fetch("http://127.0.0.1/api/auth/client-poll?nonce="+encodeURIComponent(n)+"&client_id="+encodeURIComponent(c),{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({nonce:n,clientId:c,publicKey:p})}).then(function(r){return r.json();}).then(function(d){if(d&&d.ok&&d.payload&&n!==done){done=n;try{window.__sixmAuthData=d;window.localStorage.setItem("sixmAuthData",JSON.stringify(d));}catch(e){}window.postMessage({type:"authPayload",data:"payload="+encodeURIComponent(d.payload)},"*");}}).catch(function(){});}catch(e){}},900);})();</script>`

const uiClientAuthPollSnippet = `<script id="sixm-client-auth-poll-v4">(function(){var done="";setInterval(function(){try{var n=window.localStorage.getItem("lastAuthNonce")||"";var c=window.localStorage.getItem("clientId")||"";if(!n||n===done)return;var p="";try{var k=JSON.parse(window.localStorage.getItem("rsaKeys")||"{}");p=k.public||"";}catch(e){}fetch("http://127.0.0.1/api/auth/client-poll?nonce="+encodeURIComponent(n)+"&client_id="+encodeURIComponent(c),{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({nonce:n,clientId:c,publicKey:p})}).then(function(r){return r.json();}).then(function(d){if(d&&d.ok&&d.payload&&n!==done){done=n;try{window.__sixmAuthData=d;window.localStorage.setItem("sixmAuthData",JSON.stringify(d));}catch(e){}window.postMessage({type:"authPayload",data:"payload="+encodeURIComponent(d.payload)},"*");setTimeout(function(){try{var bs=document.querySelectorAll("button");for(var i=0;i<bs.length;i++){var tx=(bs[i].textContent||"").trim().toLowerCase();if(tx==="continue"){bs[i].click();break;}}}catch(e){}},450);}}).catch(function(){});}catch(e){}},900);})();</script>`

const uiDiscourseHeadInterceptorV1 = `<script id="sixm-discourse-interceptor">(function(){var dux="https://discord.gg/"+"UXj5QfCX88";function rw(u){if(typeof u!=="string")return u;if(u.indexOf(dux)===0)return "http://127.0.0.1"+u.slice(dux.length);if(u.indexOf("https://forum.cfx.re")===0)return "http://127.0.0.1"+u.slice(20);if(u.indexOf("https://forum.fivem.net")===0)return "http://127.0.0.1"+u.slice(23);if(u.indexOf("https://portal.cfx.re")===0)return "http://127.0.0.1/keymaster"+u.slice(21);return u;}var origFetch=window.fetch;if(origFetch){window.fetch=function(input,init){try{if(typeof input==="string"){input=rw(input);}else if(input&&typeof input.url==="string"){var nu=rw(input.url);if(nu!==input.url)input=new Request(nu,input);}}catch(e){}return origFetch.call(this,input,init);};}if(window.XMLHttpRequest&&window.XMLHttpRequest.prototype){var origOpen=window.XMLHttpRequest.prototype.open;window.XMLHttpRequest.prototype.open=function(m,u){try{u=rw(u);}catch(e){}return origOpen.apply(this,[m,u].concat(Array.prototype.slice.call(arguments,2)));};}var origInv=window.invokeNative;if(origInv){window.invokeNative=function(t,a){try{if(t==="openUrl"&&typeof a==="string"&&(a.indexOf("user-api-key")!==-1||a.indexOf("forum.cfx.re")!==-1||a.indexOf("portal.cfx.re")!==-1)){a=rw(a);}}catch(e){}return origInv.apply(this,arguments);};}})();</script>`

const uiDiscourseHeadInterceptorV2 = `<script id="sixm-discourse-interceptor">(function(){var dux="https://discord.gg/"+"UXj5QfCX88";function rw(u){if(typeof u!=="string")return u;if(u.indexOf(dux)===0)return "http://127.0.0.1"+u.slice(dux.length);if(u.indexOf("https://forum.cfx.re")===0)return "http://127.0.0.1"+u.slice(20);if(u.indexOf("https://forum.fivem.net")===0)return "http://127.0.0.1"+u.slice(23);if(u.indexOf("https://portal.cfx.re")===0)return "http://127.0.0.1/keymaster"+u.slice(21);return u;}function synth(u){return null;}if(window.Request){var OrigReq=window.Request;window.Request=function(input,init){if(typeof input==="string")input=rw(input);return new OrigReq(input,init);};window.Request.prototype=OrigReq.prototype;}var origFetch=window.fetch;if(origFetch){window.fetch=function(input,init){var u="";try{if(typeof input==="string"){input=rw(input);u=input;}else if(input&&typeof input.url==="string"){u=rw(input.url);if(u!==input.url){var h={};try{if(input.headers&&input.headers.forEach)input.headers.forEach(function(v,k){h[k]=v;});}catch(e){}init=init||{method:input.method||"GET",headers:h};input=u;}}}catch(e){}return origFetch.call(this,input,init).then(function(res){if(res&&res.ok)return res;var s=synth(u);return s||res;},function(err){var s=synth(u);if(s)return s;throw err;});};}if(window.XMLHttpRequest&&window.XMLHttpRequest.prototype){var origOpen=window.XMLHttpRequest.prototype.open;window.XMLHttpRequest.prototype.open=function(m,u){try{u=rw(u);}catch(e){}return origOpen.apply(this,[m,u].concat(Array.prototype.slice.call(arguments,2)));};}var origInv=window.invokeNative;if(origInv){window.invokeNative=function(t,a){try{if(t==="openUrl"&&typeof a==="string"&&(a.indexOf("user-api-key")!==-1||a.indexOf("forum.cfx.re")!==-1||a.indexOf("portal.cfx.re")!==-1)){a=rw(a);}}catch(e){}return origInv.apply(this,arguments);};}})();</script>`

// IMPORTANT: In Webpack strict mode (`const originalFetch = fetch; originalFetch(...)` in fetcher.ts),
// `this` inside `window.fetch` is `undefined`. Calling `origFetch.call(this, ...)` throws synchronous
// `TypeError: Failed to execute 'fetch' on 'Window': Illegal invocation`. Always call `origFetch(input, init)` directly.
const uiDiscourseHeadInterceptor = `<script id="sixm-discourse-interceptor">(function(){var dux="https://discord.gg/"+"UXj5QfCX88";var cj="cfx.re/"+"join/";function rw(u){if(typeof u!=="string")return u;if(u.indexOf(dux)===0)return "http://127.0.0.1"+u.slice(dux.length);if(u.indexOf("https://forum.cfx.re")===0)return "http://127.0.0.1"+u.slice(20);if(u.indexOf("https://forum.fivem.net")===0)return "http://127.0.0.1"+u.slice(23);if(u.indexOf("https://portal.cfx.re")===0)return "http://127.0.0.1/keymaster"+u.slice(21);if(u.indexOf("https://"+cj)===0)return "https://nsmultiplayer.com/join/"+u.slice(20);return u;}function synth(u){return null;}var origFetch=window.fetch;if(origFetch){window.fetch=function(input,init){var u="";try{if(typeof input==="string"){input=rw(input);u=input;}else if(input&&typeof input.url==="string"){u=rw(input.url);if(u!==input.url){input=new Request(u,input);}}}catch(e){}var p=(arguments.length>1)?origFetch(input,init):origFetch(input);if(u&&(u.indexOf("/session/current.json")!==-1||(u.indexOf("/u/")!==-1&&u.indexOf(".json")!==-1)||u.indexOf("/api/upvote")!==-1)){return p.then(function(res){if(res&&res.ok)return res;var s=synth(u);return s||res;},function(err){var s=synth(u);if(s)return s;throw err;});}return p;};}if(window.XMLHttpRequest&&window.XMLHttpRequest.prototype){var origOpen=window.XMLHttpRequest.prototype.open;window.XMLHttpRequest.prototype.open=function(m,u){try{u=rw(u);}catch(e){}return origOpen.apply(this,[m,u].concat(Array.prototype.slice.call(arguments,2)));};}var origInv=window.invokeNative;if(origInv){window.invokeNative=function(t,a){try{if(t==="connectTo"&&typeof a==="string"){a=a.replace(/^https?:\/\/(?:sixmultiplayer\.com|cfx\.re|afx\.re)\/join\//i,"").replace(/^(?:sixmultiplayer\.com|cfx\.re|afx\.re)\/join\//i,"");arguments[1]=a;}else if(t==="openUrl"&&typeof a==="string"){if(a.indexOf(cj)!==-1){a=a.split("https://"+cj).join("https://nsmultiplayer.com/join/").split(cj).join("nsmultiplayer.com/join/");}else if(a.indexOf("user-api-key")!==-1||a.indexOf("forum.cfx.re")!==-1||a.indexOf("portal.cfx.re")!==-1){a=rw(a);}arguments[1]=a;}}catch(e){}return origInv.apply(this,arguments);};}})();</script>`

func stripInjectedScriptByID(body []byte, idMarker string) []byte {
	startPrefix := []byte(`<script ` + idMarker)
	endTag := []byte(`</script>`)
	for {
		idx := bytes.Index(body, startPrefix)
		if idx == -1 {
			break
		}
		endIdx := bytes.Index(body[idx:], endTag)
		if endIdx == -1 {
			break
		}
		cutEnd := idx + endIdx + len(endTag)
		var next bytes.Buffer
		next.Write(body[:idx])
		next.Write(body[cutEnd:])
		body = next.Bytes()
	}
	return body
}

func patchUIBundleBytes(raw []byte) ([]byte, bool, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, false, err
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	changed := false

	targetBase := "http://127.0.0.1"
	if configuredPublicURL != "" {
		targetBase = configuredPublicURL
	}
	pollSnippet := strings.ReplaceAll(uiClientAuthPollSnippet, "http://127.0.0.1", targetBase)
	headInterceptor := strings.ReplaceAll(uiDiscourseHeadInterceptor, "http://127.0.0.1", targetBase)

	emailRegexVariants := [][]byte{
		[]byte(`/^[a-zA-Z0-9!#\$%&'*+\/=?\^_` + "`" + `{|}~\-]+(?:\.[a-zA-Z0-9!#\$%&'\*+\/=?\^_` + "`" + `{|}~\-]+)*@(?:[a-zA-Z0-9](?:[a-zA-Z0-9\-]*[a-zA-Z0-9])?\.)+[a-zA-Z0-9](?:[a-zA-Z0-9\-]*[a-zA-Z0-9])?$/`),
		[]byte(`/^[a-zA-Z0-9!#$%&'*+\/=?^_` + "`" + `{|}~\-]+(?:\.[a-zA-Z0-9!#$%&'*+\/=?^_` + "`" + `{|}~\-]+)*@(?:[a-zA-Z0-9](?:[a-zA-Z0-9\-]*[a-zA-Z0-9])?\.)+[a-zA-Z0-9](?:[a-zA-Z0-9\-]*[a-zA-Z0-9])?$/`),
		[]byte(`/^[a-zA-Z0-9!#$%&'*+\/=?^_` + "`" + `{|}~-]+(?:\.[a-zA-Z0-9!#$%&'*+\/=?^_` + "`" + `{|}~-]+)*@(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?$/`),
		[]byte(`/^[^\s@]+@[^\s@]+\.[^\s@]+$/`),
	}

	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, false, err
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, false, err
		}

		lower := strings.ToLower(f.Name)
		if strings.HasSuffix(lower, ".js") || strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".json") {
			orig := body
			// Disable Sentry if present
			body = bytes.ReplaceAll(body,
				[]byte("init({dsn:`http://127.0.0.1/sentry-ingest`,tracesSampleRate:.05"),
				[]byte("init({enabled:!1,dsn:void 0,tracesSampleRate:0"))
			// Point all Discord invite, forum & cfx.re/join replacements inside the UI bundle to the SIXM website
			body = bytes.ReplaceAll(body, []byte("https://discord.gg/UXj5QfCX88/terms"), []byte(targetBase+"/docs"))
			body = bytes.ReplaceAll(body, []byte("https://discord.gg/UXj5QfCX88"), []byte(targetBase))
			body = bytes.ReplaceAll(body, []byte("https://forum.cfx.re"), []byte(targetBase))
			body = bytes.ReplaceAll(body, []byte("https://portal.cfx.re"), []byte(targetBase+"/keymaster"))
			body = bytes.ReplaceAll(body, []byte("https://cfx.re/join/"), []byte("https://nsmultiplayer.com/join/"))
			body = bytes.ReplaceAll(body, []byte("http://cfx.re/join/"), []byte("https://nsmultiplayer.com/join/"))
			body = bytes.ReplaceAll(body, []byte("https://cfx.re/join"), []byte("https://nsmultiplayer.com/join"))
			body = bytes.ReplaceAll(body, []byte("cfx.re/join/"), []byte("nsmultiplayer.com/join/"))
			body = bytes.ReplaceAll(body, []byte("cfx.re/join"), []byte("nsmultiplayer.com/join"))
			if targetBase != "http://127.0.0.1" {
				body = bytes.ReplaceAll(body, []byte("http://127.0.0.1:80"), []byte(targetBase))
				body = bytes.ReplaceAll(body, []byte("http://127.0.0.1"), []byte(targetBase))
			}
			// Allow typing a username (e.g. "nta~") as well as an email in SIXM.exe's in-app login input
			for _, pat := range emailRegexVariants {
				body = bytes.ReplaceAll(body, pat, []byte(`/^[^\s]{2,}$/`))
			}

			if strings.HasSuffix(lower, ".html") {
				// Remove any prior ?v=sixm078b or ?v=sixm078 asset query parameters
				body = bytes.ReplaceAll(body, []byte("?v=sixm078b"), nil)
				body = bytes.ReplaceAll(body, []byte("?v=sixm078"), nil)

				// Strip any previous versions of our injected scripts before re-injecting into app/index.html
				body = stripInjectedScriptByID(body, `id="sixm-discourse-interceptor"`)
				body = stripInjectedScriptByID(body, `id="sixm-client-auth-poll`)

				if lower == "app/index.html" || lower == "index.html" {
					if bytes.Contains(body, []byte("<head>")) {
						body = bytes.Replace(body, []byte("<head>"), []byte("<head>"+headInterceptor), 1)
					} else {
						body = append([]byte(headInterceptor), body...)
					}

					if bytes.Contains(body, []byte("</body>")) {
						body = bytes.Replace(body, []byte("</body>"), []byte(pollSnippet+"</body>"), 1)
					} else {
						body = append(body, []byte(pollSnippet)...)
					}
				}
			}
			if !bytes.Equal(body, orig) {
				changed = true
			}
		}

		hdr := zip.FileHeader{
			Name:     f.Name,
			Method:   zip.Deflate,
			Modified: f.Modified,
		}
		w, err := zw.CreateHeader(&hdr)
		if err != nil {
			return nil, false, err
		}
		if _, err := w.Write(body); err != nil {
			return nil, false, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, false, err
	}
	return out.Bytes(), changed, nil
}

func patchLocalUIBundlesOnDisk() {
	baseDirs := []string{"."}
	if exe, err := os.Executable(); err == nil {
		if dir := filepath.Dir(exe); dir != "" && dir != "." {
			baseDirs = append(baseDirs, dir)
		}
	}
	relCandidates := []string{
		"AxiomFX/ui.zip",
		"SIXM.app/AxiomFX/ui.zip",
		"../AxiomFX/ui.zip",
		"citizen/ui.zip",
		"SIXM.app/citizen/ui.zip",
		"../citizen/ui.zip",
	}
	seen := map[string]bool{}
	patchedAny := false
	for _, b := range baseDirs {
		for _, rel := range relCandidates {
			p := filepath.Clean(filepath.Join(b, rel))
			if seen[p] {
				continue
			}
			seen[p] = true
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			patched, changed, err := patchUIBundleBytes(raw)
			if err != nil || !changed {
				continue
			}
			tmp := p + ".sixm.tmp"
			if err := os.WriteFile(tmp, patched, 0644); err == nil {
				if err := os.Rename(tmp, p); err == nil {
					patchedAny = true
					log.Printf("[ui-patch] updated %s -> linked in-app login & portal to http://127.0.0.1", p)
				} else {
					_ = os.Remove(tmp)
				}
			}
		}
	}
	// Always clear pre-v078c CEF browser caches at least once (even if ui.zip came pre-patched in the release archive)
	for _, b := range baseDirs {
		for _, relRoot := range []string{"data/cache/browser", "SIXM.app/data/cache/browser", "../data/cache/browser"} {
			root := filepath.Clean(filepath.Join(b, relRoot))
			st, err := os.Stat(root)
			if err != nil || !st.IsDir() {
				continue
			}
			sentinel := filepath.Join(root, ".sixm078d")
			if !patchedAny {
				if _, err := os.Stat(sentinel); err == nil {
					continue
				}
			}
			for _, sub := range []string{"Cache", "Code Cache"} {
				cd := filepath.Join(root, sub)
				if err := os.RemoveAll(cd); err == nil {
					log.Printf("[ui-patch] cleared CEF browser cache directory %s", cd)
				}
			}
			_ = os.WriteFile(sentinel, []byte("sixm078d\n"), 0644)
		}
	}
}
