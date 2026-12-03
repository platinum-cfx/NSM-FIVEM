// SIXM: owner-facing email (SMTP) configuration.
//
// SMTP settings can come from the environment or from mail_auth.json saved on
// /admin/mail. Credentials are never written to the log, and the file is
// gitignored so it cannot be committed by accident.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const mailStoreFile = "mail_auth.json"

type mailStoredCfg struct {
	Host    string `json:"host"`
	Port    string `json:"port"`
	User    string `json:"user"`
	Pass    string `json:"pass"`
	From    string `json:"from"`
	SavedBy string `json:"savedBy,omitempty"`
	SavedAt int64  `json:"savedAt,omitempty"`
}

var mailStoreMu sync.Mutex

func mailStoreRead() (mailStoredCfg, bool) {
	mailStoreMu.Lock()
	defer mailStoreMu.Unlock()
	var c mailStoredCfg
	b, err := os.ReadFile(mailStoreFile)
	if err != nil {
		return c, false
	}
	if json.Unmarshal(b, &c) != nil {
		return c, false
	}
	c.Host = strings.TrimSpace(c.Host)
	c.Port = strings.TrimSpace(c.Port)
	c.From = strings.TrimSpace(c.From)
	if c.Host == "" {
		return c, false
	}
	return c, true
}

func mailStoreWrite(c mailStoredCfg, by string) error {
	mailStoreMu.Lock()
	defer mailStoreMu.Unlock()
	c.SavedBy = by
	c.SavedAt = time.Now().Unix()
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := mailStoreFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, mailStoreFile); err != nil {
		return err
	}
	resetMailCfg()
	return nil
}

func mailStoreClear() error {
	mailStoreMu.Lock()
	defer mailStoreMu.Unlock()
	err := os.Remove(mailStoreFile)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	resetMailCfg()
	return nil
}

func mailStoreExists() bool {
	st, err := os.Stat(mailStoreFile)
	return err == nil && !st.IsDir()
}

func mailSourceLabel(src string) string {
	switch src {
	case "environment":
		return "server environment variables"
	case mailStoreFile:
		return "saved on this page (" + mailStoreFile + ")"
	default:
		return ""
	}
}

// adminMailPage is the owner-only SMTP settings screen.
func adminMailPage(w http.ResponseWriter, r *http.Request) {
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
			c := mailStoredCfg{
				Host: strings.TrimSpace(r.FormValue("host")),
				Port: strings.TrimSpace(r.FormValue("port")),
				User: strings.TrimSpace(r.FormValue("user")),
				Pass: r.FormValue("pass"),
				From: strings.TrimSpace(r.FormValue("from")),
			}
			if c.Port == "" {
				c.Port = "587"
			}
			if _, err := strconv.Atoi(c.Port); err != nil {
				errMsg = "Port must be a number (587 for STARTTLS, 465 for SSL)."
			} else if c.Host == "" {
				errMsg = "SMTP host is required (for example smtp.zoho.com)."
			} else if !validEmailAddress(c.From) {
				errMsg = "From address must be a real email address (for example support@nsmultiplayer.com)."
			} else if err := mailStoreWrite(c, u.Username); err != nil {
				errMsg = "Could not save: " + err.Error()
			} else {
				msg = "Saved. Verification and support emails will now be delivered."
				log.Printf("[mail] SMTP settings saved from /admin/mail by %s (host %s:%s)", u.Username, c.Host, c.Port)
			}
		case "clear":
			if err := mailStoreClear(); err != nil {
				errMsg = "Could not clear: " + err.Error()
			} else {
				msg = "Saved SMTP settings removed."
			}
		case "test":
			to := strings.TrimSpace(r.FormValue("test_to"))
			if !validEmailAddress(to) {
				errMsg = "Enter a valid address to send the test email to."
			} else if err := sendMail(to,
				"SIXM test email",
				"This is a test message from your SIXM server.\n\n"+
					"If you received this, email delivery is working — verification codes and support replies will arrive properly.\n\n"+
					"— SIXM"); err != nil {
				errMsg = "Test email FAILED: " + err.Error()
			} else {
				msg = "Test email sent to " + to + " — check that inbox (and the spam folder once)."
			}
		}
	}

	cfg := mailCfg()
	data := map[string]interface{}{
		"Title":       "Email Delivery - AFX Admin",
		"Page":        "/admin/mail",
		"Msg":         msg,
		"Error":       errMsg,
		"Configured":  cfg.Host != "",
		"Source":      mailSourceLabel(cfg.Source),
		"Host":        cfg.Host,
		"Port":        cfg.Port,
		"SmtpUser":    cfg.User,
		"From":        cfg.From,
		"HasPass":     cfg.Pass != "",
		"SavedExists": mailStoreExists(),
		"TestDefault": u.Email,
	}
	renderPage(w, r, "admin_mail.tmpl", data)
}
