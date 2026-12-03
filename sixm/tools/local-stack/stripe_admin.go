// SIXM: owner-facing Stripe payments configuration.
//
// Keys can be supplied two ways, in priority order:
//
//  1. SIXM_STRIPE_SECRET_KEY / SIXM_STRIPE_PUBLISHABLE_KEY /
//     SIXM_STRIPE_WEBHOOK_SECRET environment variables
//  2. stripe_auth.json saved from /admin/payments in the browser (this file)
//
// The browser form exists so the owner never has to touch the server shell:
// paste the three values from the Stripe Dashboard and checkout goes live
// immediately — no restart. Keys are never logged and never rendered back
// into the page (only their mode: test/live and the last 4 characters).
package main

import (
	"log"
	"net/http"
	"strings"
)

func adminPaymentsPage(w http.ResponseWriter, r *http.Request) {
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
			pub := strings.TrimSpace(r.FormValue("publishable_key"))
			sec := strings.TrimSpace(r.FormValue("secret_key"))
			wh := strings.TrimSpace(r.FormValue("webhook_secret"))
			switch {
			case sec == "":
				errMsg = "Secret key is required."
			case !strings.HasPrefix(sec, "sk_test_") && !strings.HasPrefix(sec, "sk_live_"):
				errMsg = "That does not look like a Stripe secret key (it should start with sk_test_ or sk_live_)."
			case pub != "" && !strings.HasPrefix(pub, "pk_test_") && !strings.HasPrefix(pub, "pk_live_"):
				errMsg = "That does not look like a Stripe publishable key (it should start with pk_test_ or pk_live_)."
			case wh != "" && !strings.HasPrefix(wh, "whsec_"):
				errMsg = "That does not look like a webhook signing secret (it should start with whsec_)."
			default:
				if err := stripeStoreWrite(pub, sec, wh, u.Username); err != nil {
					errMsg = "Could not save: " + err.Error()
				} else {
					mode := "test"
					if strings.HasPrefix(sec, "sk_live_") {
						mode = "live"
					}
					msg = "Saved. Payments are now live in " + mode + " mode — the Subscribe buttons on the Pulse tab take real card payments."
					log.Printf("[stripe] keys saved from the admin page by %s (%s mode)", u.Username, mode)
				}
			}
		case "clear":
			if err := stripeStoreClear(); err != nil {
				errMsg = "Could not clear: " + err.Error()
			} else {
				msg = "Saved keys removed."
			}
		}
	}

	cfg, enabled := stripeCfg()
	mode := ""
	keyTail := ""
	if enabled {
		mode = stripeMode(cfg)
		if len(cfg.secret) > 4 {
			keyTail = "…" + cfg.secret[len(cfg.secret)-4:]
		}
	}

	data := map[string]interface{}{
		"Title":         "Payments (Stripe) - AFX Admin",
		"Page":          "/admin/payments",
		"Msg":           msg,
		"Error":         errMsg,
		"Enabled":       enabled,
		"Mode":          mode,
		"Source":        cfg.source,
		"KeyTail":       keyTail,
		"WebhookURL":    publicBaseURL() + "/api/stripe/webhook",
		"SavedExists":   stripeStoreExists(),
		"WebhookSet":    enabled && cfg.webhook != "",
		"PublishableSet": enabled && cfg.publishable != "",
	}
	renderPage(w, r, "stripe_admin.tmpl", data)
}
