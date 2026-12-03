// SIXM: real payments via Stripe.
//
// How it works, end to end:
//
//  1. The owner pastes Stripe keys (publishable + secret + webhook signing
//     secret) into /admin/payments — same pattern as /admin/google. Keys are
//     saved to stripe_auth.json (gitignored, 0600) and take effect immediately.
//     Environment variables (SIXM_STRIPE_SECRET_KEY etc.) always win and are
//     read fresh on every call.
//  2. A buyer clicks "Subscribe" on a Pulse tier. The site creates a Stripe
//     Checkout Session via the API and redirects the buyer to Stripe's hosted
//     checkout page. Card details never touch this server.
//  3. After paying, Stripe sends a signed webhook (checkout.session.completed)
//     to /api/stripe/webhook. The signature is verified with HMAC-SHA256; only
//     then is the item granted (Pulse tier set on the account).
//  4. If the buyer cancels their subscription, Stripe sends
//     customer.subscription.deleted and the tier is revoked (founder "eternal"
//     is never revoked).
//
// The success page also verifies the session with Stripe directly, so the
// buyer sees confirmation immediately even if the webhook is still in flight.
// Granting is idempotent (processed session IDs are remembered), so the
// webhook and the success page can never double-grant.
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// File paths are vars (not consts) so tests can point them at a temp dir.
var stripeStoreFile = "stripe_auth.json"
var stripeProcessedFile = "stripe_processed.json"

const stripeAPIBase = "https://api.stripe.com/v1"

type stripeStoredKeys struct {
	PublishableKey string `json:"publishableKey"`
	SecretKey      string `json:"secretKey"`
	WebhookSecret  string `json:"webhookSecret"`
	SavedBy        string `json:"savedBy,omitempty"`
	SavedAt        int64  `json:"savedAt,omitempty"`
}

type stripeConfig struct {
	publishable string
	secret      string
	webhook     string
	source      string // "environment variables" or "saved from /admin/payments"
}

// stripeCfg resolves the Stripe keys: environment first (fresh every call so
// tests and restarts behave), then the file saved from the admin page.
func stripeCfg() (stripeConfig, bool) {
	sec := strings.TrimSpace(os.Getenv("SIXM_STRIPE_SECRET_KEY"))
	if sec != "" {
		return stripeConfig{
			publishable: strings.TrimSpace(os.Getenv("SIXM_STRIPE_PUBLISHABLE_KEY")),
			secret:      sec,
			webhook:     strings.TrimSpace(os.Getenv("SIXM_STRIPE_WEBHOOK_SECRET")),
			source:      "environment variables",
		}, true
	}
	stripeStoreMu.Lock()
	defer stripeStoreMu.Unlock()
	b, err := os.ReadFile(stripeStoreFile)
	if err != nil {
		return stripeConfig{}, false
	}
	var k stripeStoredKeys
	if json.Unmarshal(b, &k) != nil {
		return stripeConfig{}, false
	}
	sec = strings.TrimSpace(k.SecretKey)
	if sec == "" {
		return stripeConfig{}, false
	}
	return stripeConfig{
		publishable: strings.TrimSpace(k.PublishableKey),
		secret:      sec,
		webhook:     strings.TrimSpace(k.WebhookSecret),
		source:      "saved from /admin/payments",
	}, true
}

// stripeEnabled reports whether real checkout can run (secret key present).
func stripeEnabled() bool {
	_, ok := stripeCfg()
	return ok
}

// stripeMode returns "test" for sk_test_ keys, "live" for sk_live_, else "".
func stripeMode(cfg stripeConfig) string {
	switch {
	case strings.HasPrefix(cfg.secret, "sk_test_"):
		return "test"
	case strings.HasPrefix(cfg.secret, "sk_live_"):
		return "live"
	}
	return ""
}

var stripeStoreMu sync.Mutex

func stripeStoreWrite(pub, sec, wh, by string) error {
	stripeStoreMu.Lock()
	defer stripeStoreMu.Unlock()
	k := stripeStoredKeys{
		PublishableKey: strings.TrimSpace(pub),
		SecretKey:      strings.TrimSpace(sec),
		WebhookSecret:  strings.TrimSpace(wh),
		SavedBy:        by,
		SavedAt:        time.Now().Unix(),
	}
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	tmp := stripeStoreFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, stripeStoreFile)
}

func stripeStoreClear() error {
	stripeStoreMu.Lock()
	defer stripeStoreMu.Unlock()
	err := os.Remove(stripeStoreFile)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func stripeStoreExists() bool {
	st, err := os.Stat(stripeStoreFile)
	return err == nil && !st.IsDir()
}

// --- Product catalog -------------------------------------------------------

type stripeProduct struct {
	Item        string // metadata item id
	Name        string // shown on the Stripe checkout page
	AmountCents int64
	Interval    string // "month" = subscription, "" = one-time
	Tier        string // Pulse tier granted on purchase ("" = nothing to grant)
}

var stripeProducts = map[string]stripeProduct{
	"pulse_core":      {Item: "pulse_core", Name: "AFX Pulse Core", AmountCents: 499, Interval: "month", Tier: "core"},
	"pulse_pro":       {Item: "pulse_pro", Name: "AFX Pulse Pro", AmountCents: 999, Interval: "month", Tier: "pro"},
	"pulse_sovereign": {Item: "pulse_sovereign", Name: "AFX Pulse Sovereign", AmountCents: 1999, Interval: "month", Tier: "sovereign"},
}

// --- Stripe API client (raw HTTP, no SDK dependency) ------------------------

type stripeAPIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

func stripeDoRequest(cfg stripeConfig, method, path string, form url.Values) (int, []byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, stripeAPIBase+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.secret)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

func stripeErrMessage(b []byte) string {
	var e struct {
		Error stripeAPIError `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return "Stripe API error"
}

// stripeCreateCheckoutSession creates a hosted Checkout Session and returns
// the URL the buyer must be redirected to.
func stripeCreateCheckoutSession(cfg stripeConfig, u *User, p stripeProduct) (string, error) {
	base := publicBaseURL()
	form := url.Values{}
	form.Set("mode", "subscription")
	form.Set("line_items[0][quantity]", "1")
	form.Set("line_items[0][price_data][currency]", "usd")
	form.Set("line_items[0][price_data][unit_amount]", strconv.FormatInt(p.AmountCents, 10))
	form.Set("line_items[0][price_data][product_data][name]", p.Name)
	form.Set("line_items[0][price_data][recurring][interval]", p.Interval)
	form.Set("success_url", base+"/billing/success?session_id={CHECKOUT_SESSION_ID}")
	form.Set("cancel_url", base+"/billing/cancel")
	form.Set("metadata[user_id]", strconv.FormatInt(u.ID, 10))
	form.Set("metadata[item]", p.Item)
	form.Set("metadata[username]", u.Username)
	form.Set("client_reference_id", strconv.FormatInt(u.ID, 10))
	if strings.TrimSpace(u.Email) != "" {
		form.Set("customer_email", strings.TrimSpace(u.Email))
	}
	status, b, err := stripeDoRequest(cfg, http.MethodPost, "/checkout/sessions", form)
	if err != nil {
		return "", fmt.Errorf("could not reach Stripe: %v", err)
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("%s", stripeErrMessage(b))
	}
	var out struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.URL == "" {
		return "", fmt.Errorf("unexpected response from Stripe")
	}
	return out.URL, nil
}

type stripeSession struct {
	ID            string            `json:"id"`
	PaymentStatus string            `json:"payment_status"`
	Status        string            `json:"status"`
	Customer      string            `json:"customer"`
	Metadata      map[string]string `json:"metadata"`
}

// stripeRetrieveSession fetches a Checkout Session (used by /billing/success
// to confirm payment directly with Stripe).
func stripeRetrieveSession(cfg stripeConfig, sessionID string) (*stripeSession, error) {
	status, b, err := stripeDoRequest(cfg, http.MethodGet, "/checkout/sessions/"+url.PathEscape(sessionID), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("%s", stripeErrMessage(b))
	}
	var s stripeSession
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// --- Webhook signature verification -----------------------------------------

func stripeVerifyWebhook(cfg stripeConfig, payload []byte, sigHeader string) bool {
	if cfg.webhook == "" || sigHeader == "" {
		return false
	}
	var t, v1 string
	for _, part := range strings.Split(sigHeader, ",") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch strings.TrimSpace(kv[0]) {
		case "t":
			t = strings.TrimSpace(kv[1])
		case "v1":
			v1 = strings.TrimSpace(kv[1])
		}
	}
	if t == "" || v1 == "" {
		return false
	}
	ts, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return false
	}
	if math.Abs(float64(time.Now().Unix()-ts)) > 300 {
		return false // replay protection: Stripe timestamps must be fresh
	}
	mac := hmac.New(sha256.New, []byte(cfg.webhook))
	mac.Write([]byte(t + "."))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(v1))
}

// --- Grant / revoke ----------------------------------------------------------

// stripeMarkProcessed records a Checkout Session as handled. Returns false if
// it was already handled (Stripe retries webhooks; the success page may also
// grant first).
var stripeProcMu sync.Mutex

func stripeMarkProcessed(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	stripeProcMu.Lock()
	defer stripeProcMu.Unlock()
	m := map[string]int64{}
	if b, err := os.ReadFile(stripeProcessedFile); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	if _, seen := m[sessionID]; seen {
		return false
	}
	now := time.Now().Unix()
	for id, at := range m {
		if now-at > 90*24*3600 {
			delete(m, id)
		}
	}
	m[sessionID] = now
	if b, err := json.Marshal(m); err == nil {
		_ = os.WriteFile(stripeProcessedFile, b, 0o600)
	}
	return true
}

// grantStripePurchase applies a confirmed purchase to the buyer's account.
// Safe to call twice (webhook + success page): the processed-session check
// makes the second call a no-op.
func grantStripePurchase(sessionID, customerID string, metadata map[string]string) {
	if sessionID == "" || metadata == nil {
		return
	}
	if !stripeMarkProcessed(sessionID) {
		return
	}
	userID, err := strconv.ParseInt(metadata["user_id"], 10, 64)
	if err != nil || userID == 0 {
		log.Printf("[stripe] purchase %s has no valid user_id metadata — ignored", sessionID)
		return
	}
	p, ok := stripeProducts[metadata["item"]]
	if !ok {
		log.Printf("[stripe] purchase %s has unknown item %q — ignored", sessionID, metadata["item"])
		return
	}
	accMu.Lock()
	target := userByID(userID)
	if target == nil {
		accMu.Unlock()
		log.Printf("[stripe] purchase %s for missing user %d — ignored", sessionID, userID)
		return
	}
	if customerID != "" {
		target.StripeCustomerID = customerID
	}
	if p.Tier != "" && target.PulseTier != "eternal" {
		target.PulseTier = p.Tier
		if target.PulseSince == 0 {
			target.PulseSince = time.Now().UnixMilli()
		}
		if target.AvatarDecoration == "" || target.AvatarDecoration == "none" {
			target.AvatarDecoration = "cat_ears"
		}
		if target.ProfileEffect == "" || target.ProfileEffect == "none" {
			target.ProfileEffect = "aurora_waves"
		}
	}
	target.UpdatedAt = time.Now().UnixMilli()
	username := target.Username
	saveAccountsLocked()
	accMu.Unlock()
	log.Printf("[stripe] granted %s to %s (session %s)", p.Item, username, sessionID)
}

// revokeStripeSubscription removes Pulse when Stripe reports the subscription
// was deleted (buyer cancelled). Founder "eternal" is never revoked.
func revokeStripeSubscription(customerID string) {
	if customerID == "" {
		return
	}
	accMu.Lock()
	defer accMu.Unlock()
	for i := range acc.Users {
		if acc.Users[i].StripeCustomerID == customerID {
			if acc.Users[i].PulseTier != "" && acc.Users[i].PulseTier != "eternal" {
				acc.Users[i].PulseTier = ""
				acc.Users[i].UpdatedAt = time.Now().UnixMilli()
				saveAccountsLocked()
				log.Printf("[stripe] revoked Pulse for %s (subscription deleted)", acc.Users[i].Username)
			}
			return
		}
	}
}

// --- HTTP handlers -----------------------------------------------------------

// billingCheckout starts a Stripe Checkout Session for the logged-in user and
// redirects them to Stripe's hosted payment page.
func billingCheckout(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	item := strings.TrimSpace(r.FormValue("item"))
	p, ok := stripeProducts[item]
	if !ok {
		http.Error(w, "unknown item", http.StatusBadRequest)
		return
	}
	if u.IsFounderAccount() {
		http.Redirect(w, r, "/u/"+url.PathEscape(u.Username)+"?tab=pulse", http.StatusSeeOther)
		return
	}
	cfg, ok := stripeCfg()
	if !ok {
		http.Error(w, "payments are not configured on this server yet", http.StatusServiceUnavailable)
		return
	}
	checkoutURL, err := stripeCreateCheckoutSession(cfg, u, p)
	if err != nil {
		log.Printf("[stripe] checkout session failed for %s (%s): %v", u.Username, p.Item, err)
		http.Error(w, "could not start checkout: "+err.Error(), http.StatusBadGateway)
		return
	}
	log.Printf("[stripe] checkout started for %s (%s, %s mode)", u.Username, p.Item, stripeMode(cfg))
	http.Redirect(w, r, checkoutURL, http.StatusSeeOther)
}

// billingSuccess is where Stripe sends the buyer after paying. It verifies
// the session directly with Stripe and grants immediately (the webhook is
// the durable path; this just makes the confirmation instant).
func billingSuccess(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	verified := false
	itemName := ""
	if cfg, ok := stripeCfg(); ok && sessionID != "" {
		if sess, err := stripeRetrieveSession(cfg, sessionID); err == nil && sess.PaymentStatus == "paid" {
			verified = true
			grantStripePurchase(sess.ID, sess.Customer, sess.Metadata)
			if p, ok := stripeProducts[sess.Metadata["item"]]; ok {
				itemName = p.Name
			}
		} else if err != nil {
			log.Printf("[stripe] success-page verification failed for %s: %v", sessionID, err)
		}
	}
	renderPage(w, r, "billing.tmpl", map[string]interface{}{
		"Title":    "Payment successful - SIXM",
		"OK":       verified,
		"ItemName": itemName,
	})
}

// billingCancel is where Stripe sends the buyer if they abandon checkout.
func billingCancel(w http.ResponseWriter, r *http.Request) {
	renderPage(w, r, "billing.tmpl", map[string]interface{}{
		"Title":    "Checkout cancelled - SIXM",
		"OK":       false,
		"ItemName": "",
	})
}

// stripeWebhook receives signed Stripe events. The signature is the only
// authentication — Stripe calls this directly, no browser session involved.
func stripeWebhook(w http.ResponseWriter, r *http.Request) {
	cfg, ok := stripeCfg()
	if !ok || cfg.webhook == "" {
		http.Error(w, "webhook not configured", http.StatusServiceUnavailable)
		return
	}
	payload, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !stripeVerifyWebhook(cfg, payload, r.Header.Get("Stripe-Signature")) {
		http.Error(w, "invalid signature", http.StatusBadRequest)
		return
	}
	var evt struct {
		Type string          `json:"type"`
		Data struct {
			Object json.RawMessage `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &evt); err != nil {
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	switch evt.Type {
	case "checkout.session.completed":
		var sess stripeSession
		if err := json.Unmarshal(evt.Data.Object, &sess); err == nil {
			grantStripePurchase(sess.ID, sess.Customer, sess.Metadata)
		}
	case "customer.subscription.deleted":
		var sub struct {
			Customer string `json:"customer"`
		}
		if err := json.Unmarshal(evt.Data.Object, &sub); err == nil {
			revokeStripeSubscription(sub.Customer)
		}
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}
