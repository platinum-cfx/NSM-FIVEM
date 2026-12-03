// SIXM: owner-facing Google sign-in configuration.
//
// The OAuth client can be configured three ways, in priority order:
//
//  1. SIXM_GOOGLE_CLIENT_ID / SIXM_GOOGLE_CLIENT_SECRET environment variables
//  2. google_auth.json saved from /admin/google in the browser (this file)
//  3. a credential file dropped next to the exe (see google_auth.go)
//
// The browser form exists because finding the right folder on a live server is
// otherwise guesswork: the owner logs in, pastes the two values, and the
// button appears immediately — no restart, no file copying.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const googleStoreFile = "google_auth.json"

type googleStoredCreds struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	SavedBy      string `json:"savedBy,omitempty"`
	SavedAt      int64  `json:"savedAt,omitempty"`
}

var googleStoreMu sync.Mutex

// googleStoreRead returns the credentials saved from the admin page, if any.
func googleStoreRead() (id, secret string, ok bool) {
	googleStoreMu.Lock()
	defer googleStoreMu.Unlock()
	b, err := os.ReadFile(googleStoreFile)
	if err != nil {
		return "", "", false
	}
	var c googleStoredCreds
	if json.Unmarshal(b, &c) != nil {
		return "", "", false
	}
	id = strings.TrimSpace(c.ClientID)
	secret = strings.TrimSpace(c.ClientSecret)
	return id, secret, id != "" && secret != ""
}

// googleStoreWrite persists the credentials and makes the resolver pick them
// up on the very next request.
func googleStoreWrite(clientID, clientSecret, by string) error {
	googleStoreMu.Lock()
	defer googleStoreMu.Unlock()
	c := googleStoredCreds{
		ClientID:     strings.TrimSpace(clientID),
		ClientSecret: strings.TrimSpace(clientSecret),
		SavedBy:      by,
		SavedAt:      time.Now().Unix(),
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := googleStoreFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, googleStoreFile); err != nil {
		return err
	}
	resetGoogleCreds()
	return nil
}

// googleStoreClear removes the saved credentials (env / files still apply).
func googleStoreClear() error {
	googleStoreMu.Lock()
	defer googleStoreMu.Unlock()
	err := os.Remove(googleStoreFile)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	resetGoogleCreds()
	return nil
}

// resetGoogleCreds forces the next googleEnabled() call to re-resolve.
func resetGoogleCreds() {
	googleCredMu.Lock()
	defer googleCredMu.Unlock()
	googleResolved = false
	googleRescanAt = time.Time{}
	googleLoggedOff = false
	googleClientID = ""
	googleClientSec = ""
	googleCredSource = ""
}

type googlePathCheck struct {
	Path   string
	Exists bool
	Valid  bool
}

// googleDiagnostics lists every location the loader looked at, so the owner can
// see exactly where a file needs to go when it is not being picked up.
func googleDiagnostics() []googlePathCheck {
	var out []googlePathCheck
	for _, p := range googleCredFilePaths() {
		st, err := os.Stat(p)
		exists := err == nil && !st.IsDir()
		valid := false
		if exists {
			id, secret, ok := parseGoogleCredFile(p)
			valid = ok && id != "" && secret != ""
		}
		out = append(out, googlePathCheck{Path: p, Exists: exists, Valid: valid})
	}
	return out
}

// googleUploadDirs are the folders the app was started from / lives in.
func googleUploadDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	if wd, err := os.Getwd(); err == nil {
		add(wd)
	}
	if exe, err := os.Executable(); err == nil {
		add(filepath.Dir(exe))
	}
	return dirs
}

func adminGooglePage(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil || !(roleAtLeast(u.Role, "admin") || u.IsFounderAccount()) {
		http.Error(w, "owner or admin only", http.StatusForbidden)
		return
	}

	msg, errMsg := "", ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("action") {
		case "save":
			id := strings.TrimSpace(r.FormValue("client_id"))
			sec := strings.TrimSpace(r.FormValue("client_secret"))
			if id == "" {
				errMsg = "Client ID is required."
			} else if sec == "" {
				errMsg = "Client secret is required."
			} else if !strings.Contains(id, ".apps.googleusercontent.com") {
				errMsg = "That does not look like a Google OAuth client ID (it should end in .apps.googleusercontent.com)."
			} else if err := googleStoreWrite(id, sec, u.Username); err != nil {
				errMsg = "Could not save: " + err.Error()
			} else {
				msg = "Saved. Google sign-in is now live — the button shows on /login and /register."
				log.Printf("[google-auth] credentials saved from the admin page by %s", u.Username)
			}
		case "clear":
			if err := googleStoreClear(); err != nil {
				errMsg = "Could not clear: " + err.Error()
			} else {
				msg = "Saved credentials removed."
			}
		}
	}

	enabled := googleEnabled()
	googleCredMu.Lock()
	source := googleCredSource
	clientID := googleClientID
	googleCredMu.Unlock()

	redirectURI := publicBaseURL() + "/auth/google/callback"

	checks := googleDiagnostics()
	rows := make([]map[string]interface{}, 0, len(checks))
	for _, c := range checks {
		state := "not found"
		if c.Valid {
			state = "found & usable"
		} else if c.Exists {
			state = "found but unreadable"
		}
		rows = append(rows, map[string]interface{}{
			"Path":  c.Path,
			"State": state,
			"OK":    c.Valid,
		})
	}
	dirRows := make([]map[string]interface{}, 0, len(googleUploadDirs()))
	for _, d := range googleUploadDirs() {
		dirRows = append(dirRows, map[string]interface{}{"Dir": d})
	}

	data := map[string]interface{}{
		"Title":       "Google Sign-In - AFX Admin",
		"Page":        "/admin/google",
		"Msg":         msg,
		"Error":       errMsg,
		"Enabled":     enabled,
		"Source":      source,
		"ClientID":    clientID,
		"RedirectURI": redirectURI,
		"Checks":      rows,
		"Dirs":        dirRows,
		"SavedExists": googleStoreExists(),
	}
	renderPage(w, r, "admin_google.tmpl", data)
}

func googleStoreExists() bool {
	st, err := os.Stat(googleStoreFile)
	return err == nil && !st.IsDir()
}
