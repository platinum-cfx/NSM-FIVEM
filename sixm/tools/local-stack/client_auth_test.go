package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func clientAuthTestRequest(h http.Handler, method, path, body string, cookie *http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:12345"
	if body != "" {
		contentType := "application/x-www-form-urlencoded"
		if strings.HasPrefix(strings.TrimSpace(body), "{") {
			contentType = "application/json"
		}
		r.Header.Set("Content-Type", contentType)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func registerClientAuthTestAccount(t *testing.T, h http.Handler, username, password string) *http.Cookie {
	t.Helper()
	form := url.Values{
		"username": {username},
		"email":    {username + "@example.test"},
		"password": {password},
	}
	r := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(form.Encode()))
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("website registration for %s failed: %d %s", username, w.Code, w.Body.String())
	}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == "sixm_session" && cookie.Value != "" {
			return cookie
		}
	}
	t.Fatalf("website registration for %s did not retain an sixm_session cookie", username)
	return nil
}

func clientAuthTestKeyPair(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}))
	return privateKey, publicPEM
}

func decryptClientAuthPayload(t *testing.T, privateKey *rsa.PrivateKey, encoded string) (string, string) {
	t.Helper()
	ciphertext, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := rsa.DecryptPKCS1v15(rand.Reader, privateKey, ciphertext)
	if err != nil {
		t.Fatalf("decrypt client auth payload: %v", err)
	}
	var payload struct {
		Key   string `json:"key"`
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		t.Fatalf("decode client auth payload %q: %v", plaintext, err)
	}
	if payload.Key == "" || payload.Nonce == "" {
		t.Fatalf("incomplete client auth payload: %s", plaintext)
	}
	return payload.Key, payload.Nonce
}

func sessionCookieFromRecorder(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == "sixm_session" && cookie.Value != "" {
			return cookie
		}
	}
	t.Fatal("response did not set an sixm_session cookie")
	return nil
}

func assertClientAuthIdentity(t *testing.T, h http.Handler, apiKey, wantUsername string, cookie *http.Cookie, clientID string) {
	t.Helper()
	headers := map[string]string{
		"User-Api-Key":       apiKey,
		"User-Api-Client-Id": clientID,
	}
	wSession := clientAuthTestRequest(h, http.MethodGet, "/session/current.json", "", cookie, headers)
	if wSession.Code != http.StatusOK || !strings.Contains(wSession.Body.String(), `"username":"`+wantUsername+`"`) {
		t.Fatalf("session identity for key %s: expected %q, got %d %s", apiKey, wantUsername, wSession.Code, wSession.Body.String())
	}
	wValidate := clientAuthTestRequest(h, http.MethodPost, "/l/api/validate/discourse", "", cookie, headers)
	if wValidate.Code != http.StatusOK || !strings.Contains(wValidate.Body.String(), `"username":"`+wantUsername+`"`) {
		t.Fatalf("validate identity for key %s: expected %q, got %d %s", apiKey, wantUsername, wValidate.Code, wValidate.Body.String())
	}
}

func TestClientAuthKeepsWebsiteAccountBindingAndRejectsFallbacks(t *testing.T) {
	h := setupTest(t)
	aliceCookie := registerClientAuthTestAccount(t, h, "web_alice", "alicePassword!2026")
	bobCookie := registerClientAuthTestAccount(t, h, "web_bob", "bobPassword!2026")
	for _, tc := range []struct {
		cookie   *http.Cookie
		username string
	}{{aliceCookie, "web_alice"}, {bobCookie, "web_bob"}} {
		w := clientAuthTestRequest(h, http.MethodGet, "/session/current.json", "", tc.cookie, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"username":"`+tc.username+`"`) {
			t.Fatalf("website-created account %s did not retain its session: %d %s", tc.username, w.Code, w.Body.String())
		}
	}

	const clientID = "client-account-binding-regression"
	// Issue directly from Alice's website-registration session before any other
	// account logs in, proving the created account cookie is retained as-is.
	alicePrivateKey, alicePublicKey := clientAuthTestKeyPair(t)
	const aliceNonce = "ffeeddccbbaa99887766554433221100"
	aliceFields := url.Values{
		"client_id":        {clientID},
		"nonce":            {aliceNonce},
		"public_key":       {alicePublicKey},
		"application_name": {"SIXM Client"},
	}
	wAliceKey := clientAuthTestRequest(h, http.MethodPost, "/user-api-key", aliceFields.Encode(), aliceCookie, nil)
	if wAliceKey.Code != http.StatusFound {
		t.Fatalf("Alice's website-created session could not issue a client key: %d %s", wAliceKey.Code, wAliceKey.Body.String())
	}
	aliceLocation, err := url.Parse(wAliceKey.Header().Get("Location"))
	if err != nil || aliceLocation.Query().Get("payload") == "" {
		t.Fatalf("Alice's key response omitted encrypted payload: %s", wAliceKey.Header().Get("Location"))
	}
	aliceAPIKey, aliceKeyNonce := decryptClientAuthPayload(t, alicePrivateKey, aliceLocation.Query().Get("payload"))
	if aliceKeyNonce != aliceNonce {
		t.Fatalf("Alice's payload nonce = %q, want %q", aliceKeyNonce, aliceNonce)
	}

	const nonce = "102030405060708090a0b0c0d0e0f001"
	bobPrivateKey, bobPublicKey := clientAuthTestKeyPair(t)
	clientFields := url.Values{
		"client_id":        {clientID},
		"nonce":            {nonce},
		"public_key":       {bobPublicKey},
		"application_name": {"SIXM Client"},
		"auth_redirect":    {"sixm://accept-auth"},
		"scopes":           {"session_info,read,write"},
	}

	// Opening an unbound sign-in page establishes only the client request. The
	// latest website registration or a cookie on the poll request is not consent.
	wAuthPage := clientAuthTestRequest(h, http.MethodGet, "/user-api-key/new?"+clientFields.Encode(), "", nil, nil)
	if wAuthPage.Code != http.StatusOK || !strings.Contains(wAuthPage.Body.String(), "Sign in with your SIXM account") {
		t.Fatalf("unbound client auth page failed: %d %s", wAuthPage.Code, wAuthPage.Body.String())
	}
	// A generic /user-api-key/new visit has no nonce-to-client association and
	// must not silently adopt the globally latest pending request.
	wGenericPage := clientAuthTestRequest(h, http.MethodGet, "/user-api-key/new", "", aliceCookie, nil)
	if wGenericPage.Code != http.StatusOK || strings.Contains(wGenericPage.Body.String(), "Signed in to SIXM as") {
		t.Fatalf("generic client auth GET adopted the latest pending request: %d %s", wGenericPage.Code, wGenericPage.Body.String())
	}
	wSessionAuthPage := clientAuthTestRequest(h, http.MethodGet, "/user-api-key/new?"+clientFields.Encode(), "", aliceCookie, nil)
	if wSessionAuthPage.Code != http.StatusOK || strings.Contains(wSessionAuthPage.Body.String(), "Signed in to SIXM as") {
		t.Fatalf("a browser session must not silently authorize a client request on GET: %d %s", wSessionAuthPage.Code, wSessionAuthPage.Body.String())
	}
	pollBody, _ := json.Marshal(map[string]string{"nonce": nonce, "clientId": clientID, "publicKey": bobPublicKey})
	pollPath := "/api/auth/client-poll"
	wUnboundPoll := clientAuthTestRequest(h, http.MethodPost, pollPath, string(pollBody), aliceCookie, nil)
	if wUnboundPoll.Code != http.StatusOK || !strings.Contains(wUnboundPoll.Body.String(), `"waiting":true`) {
		t.Fatalf("poll must not authorize from a website cookie alone: %d %s", wUnboundPoll.Code, wUnboundPoll.Body.String())
	}

	// A failed explicit Bob login must not fall back to Alice's still-valid
	// browser cookie or authorize Alice's account for Bob's client request.
	badLogin := url.Values{
		"action":           {"login"},
		"username":         {"web_bob"},
		"password":         {"incorrect-password"},
		"client_id":        {clientID},
		"nonce":            {nonce},
		"public_key":       {bobPublicKey},
		"application_name": {"SIXM Client"},
		"auth_redirect":    {"sixm://accept-auth"},
	}
	wBadLogin := clientAuthTestRequest(h, http.MethodPost, "/user-api-key/new", badLogin.Encode(), aliceCookie, nil)
	if wBadLogin.Code != http.StatusOK || !strings.Contains(wBadLogin.Body.String(), "Wrong username or password.") || strings.Contains(wBadLogin.Body.String(), "Signed in to SIXM as") {
		t.Fatalf("invalid explicit credentials fell back to the old session: %d %s", wBadLogin.Code, wBadLogin.Body.String())
	}
	wStillUnbound := clientAuthTestRequest(h, http.MethodPost, pollPath, string(pollBody), aliceCookie, nil)
	if wStillUnbound.Code != http.StatusOK || !strings.Contains(wStillUnbound.Body.String(), `"waiting":true`) {
		t.Fatalf("failed login authorized a different account: %d %s", wStillUnbound.Code, wStillUnbound.Body.String())
	}
	wStaleSessionKeyIssue := clientAuthTestRequest(h, http.MethodPost, "/user-api-key", clientFields.Encode(), aliceCookie, nil)
	if wStaleSessionKeyIssue.Code != http.StatusForbidden {
		t.Fatalf("failed explicit login left the prior session able to issue a client key: %d %s", wStaleSessionKeyIssue.Code, wStaleSessionKeyIssue.Body.String())
	}

	// Successful login credentials take precedence over the old Alice session.
	goodLogin := url.Values{}
	for key, values := range badLogin {
		goodLogin[key] = append([]string(nil), values...)
	}
	goodLogin.Set("password", "bobPassword!2026")
	wBobLogin := clientAuthTestRequest(h, http.MethodPost, "/user-api-key/new", goodLogin.Encode(), aliceCookie, nil)
	if wBobLogin.Code != http.StatusOK || !strings.Contains(wBobLogin.Body.String(), "@web_bob") || strings.Contains(wBobLogin.Body.String(), "@web_alice") {
		t.Fatalf("client login did not select the explicitly requested account: %d %s", wBobLogin.Code, wBobLogin.Body.String())
	}
	bobClientCookie := sessionCookieFromRecorder(t, wBobLogin)
	wBobBrowserSession := clientAuthTestRequest(h, http.MethodGet, "/session/current.json", "", bobClientCookie, nil)
	if wBobBrowserSession.Code != http.StatusOK || !strings.Contains(wBobBrowserSession.Body.String(), `"username":"web_bob"`) {
		t.Fatalf("successful client login did not retain Bob's session cookie: %d %s", wBobBrowserSession.Code, wBobBrowserSession.Body.String())
	}

	wBobPoll := clientAuthTestRequest(h, http.MethodPost, pollPath, string(pollBody), nil, nil)
	var pollResponse struct {
		OK      bool   `json:"ok"`
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(wBobPoll.Body.Bytes(), &pollResponse); err != nil || wBobPoll.Code != http.StatusOK || !pollResponse.OK || pollResponse.Payload == "" {
		t.Fatalf("authorized client poll failed: %d %s (%v)", wBobPoll.Code, wBobPoll.Body.String(), err)
	}
	bobAPIKey, gotNonce := decryptClientAuthPayload(t, bobPrivateKey, pollResponse.Payload)
	if gotNonce != nonce {
		t.Fatalf("Bob's payload nonce = %q, want %q", gotNonce, nonce)
	}

	// The failed explicit sign-in expired Alice's old browser session. Sign her
	// back in and confirm the fresh website session is bound to Alice again.
	aliceLogin := url.Values{"username": {"web_alice"}, "password": {"alicePassword!2026"}}
	wAliceLogin := clientAuthTestRequest(h, http.MethodPost, "/login", aliceLogin.Encode(), nil, nil)
	if wAliceLogin.Code != http.StatusSeeOther {
		t.Fatalf("Alice's follow-up website login failed: %d %s", wAliceLogin.Code, wAliceLogin.Body.String())
	}
	aliceCookie = sessionCookieFromRecorder(t, wAliceLogin)
	wAliceSession := clientAuthTestRequest(h, http.MethodGet, "/session/current.json", "", aliceCookie, nil)
	if wAliceSession.Code != http.StatusOK || !strings.Contains(wAliceSession.Body.String(), `"username":"web_alice"`) {
		t.Fatalf("Alice's fresh website session was not retained: %d %s", wAliceSession.Code, wAliceSession.Body.String())
	}

	// Both accounts can independently issue keys for the same physical client
	// ID, and each API key must remain associated with its issuing account.
	if aliceAPIKey == bobAPIKey {
		t.Fatalf("Alice and Bob received the same client credential: %q", aliceAPIKey)
	}
	assertClientAuthIdentity(t, h, bobAPIKey, "web_bob", aliceCookie, clientID)
	assertClientAuthIdentity(t, h, aliceAPIKey, "web_alice", bobClientCookie, clientID)

	// The explicit “Authorize Waiting SIXM Client” action still binds exactly
	// the signed-in account to the pending client request.
	connectPrivateKey, connectPublicKey := clientAuthTestKeyPair(t)
	const connectNonce = "1234567890abcdef1234567890abcdef"
	connectBody, _ := json.Marshal(map[string]string{
		"nonce":     connectNonce,
		"clientId":  clientID,
		"publicKey": connectPublicKey,
	})
	wConnectWaiting := clientAuthTestRequest(h, http.MethodPost, pollPath, string(connectBody), nil, nil)
	if wConnectWaiting.Code != http.StatusOK || !strings.Contains(wConnectWaiting.Body.String(), `"waiting":true`) {
		t.Fatalf("new explicit-link request should wait: %d %s", wConnectWaiting.Code, wConnectWaiting.Body.String())
	}
	wConnect := clientAuthTestRequest(h, http.MethodPost, "/account/connect-client", "", bobClientCookie, nil)
	if wConnect.Code != http.StatusOK || !strings.Contains(wConnect.Body.String(), "SIXM Client sign-in authorized!") {
		t.Fatalf("explicit account-to-client authorization failed: %d %s", wConnect.Code, wConnect.Body.String())
	}
	wConnectedPoll := clientAuthTestRequest(h, http.MethodPost, pollPath, string(connectBody), nil, nil)
	var connectResponse struct {
		OK      bool   `json:"ok"`
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(wConnectedPoll.Body.Bytes(), &connectResponse); err != nil || wConnectedPoll.Code != http.StatusOK || !connectResponse.OK || connectResponse.Payload == "" {
		t.Fatalf("explicitly authorized poll failed: %d %s (%v)", wConnectedPoll.Code, wConnectedPoll.Body.String(), err)
	}
	connectAPIKey, connectedNonce := decryptClientAuthPayload(t, connectPrivateKey, connectResponse.Payload)
	if connectedNonce != connectNonce {
		t.Fatalf("explicit client connection returned nonce %q, want %q", connectedNonce, connectNonce)
	}
	assertClientAuthIdentity(t, h, connectAPIKey, "web_bob", aliceCookie, clientID)

	// A client ID is metadata, not an account credential. Missing credentials,
	// invalid API keys, and invalid keys paired with a valid cookie all fail
	// closed instead of resolving to a recent/first/other account.
	clientIDOnly := map[string]string{"User-Api-Client-Id": clientID}
	for _, endpoint := range []struct {
		method string
		path   string
	}{{http.MethodGet, "/session/current.json"}, {http.MethodPost, "/l/api/validate/discourse"}} {
		w := clientAuthTestRequest(h, endpoint.method, endpoint.path, "", nil, clientIDOnly)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s accepted a client ID without credentials: %d %s", endpoint.method, endpoint.path, w.Code, w.Body.String())
		}
		for _, cookie := range []*http.Cookie{nil, aliceCookie} {
			headers := map[string]string{"User-Api-Key": "sixm_uapi_invalid", "User-Api-Client-Id": clientID}
			wInvalid := clientAuthTestRequest(h, endpoint.method, endpoint.path, "", cookie, headers)
			if wInvalid.Code != http.StatusForbidden {
				t.Fatalf("%s %s accepted an invalid API key (cookie=%v): %d %s", endpoint.method, endpoint.path, cookie != nil, wInvalid.Code, wInvalid.Body.String())
			}
		}
	}

	// The key-creation endpoint must require the actual website session even
	// after other accounts have recently registered or linked this client.
	noSessionFields := url.Values{
		"client_id":  {clientID},
		"nonce":      {"no-session-key-issuance"},
		"public_key": {alicePublicKey},
	}
	for _, cookie := range []*http.Cookie{nil, &http.Cookie{Name: "sixm_session", Value: "not-a-session"}} {
		w := clientAuthTestRequest(h, http.MethodPost, "/user-api-key", noSessionFields.Encode(), cookie, nil)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "not_logged_in") {
			t.Fatalf("key creation without a valid browser session should fail closed: %d %s", w.Code, w.Body.String())
		}
	}

	// The local upvote API also used to fall back to any stored client token or
	// the owner account when no valid user credential was present.
	upvoteBody := `{"address":"127.0.0.1:30120"}`
	for _, tc := range []struct {
		cookie  *http.Cookie
		headers map[string]string
	}{
		{nil, nil},
		{nil, map[string]string{"User-Api-Key": "sixm_uapi_invalid"}},
		{aliceCookie, map[string]string{"User-Api-Key": "sixm_uapi_invalid"}},
	} {
		w := clientAuthTestRequest(h, http.MethodPost, "/api/upvote/", upvoteBody, tc.cookie, tc.headers)
		if w.Code != http.StatusForbidden {
			t.Fatalf("upvote accepted a missing/invalid account credential: %d %s", w.Code, w.Body.String())
		}
	}

	// A failed explicit /session login invalidates the old browser session too,
	// preventing a follow-up /user-api-key request from reusing that prior user.
	wrongSessionLogin := url.Values{"login": {"web_bob"}, "password": {"incorrect-password"}}
	wWrongSession := clientAuthTestRequest(h, http.MethodPost, "/session", wrongSessionLogin.Encode(), aliceCookie, nil)
	if wWrongSession.Code != http.StatusOK || !strings.Contains(wWrongSession.Body.String(), "Wrong username/email or password.") {
		t.Fatalf("invalid in-app login was not rejected: %d %s", wWrongSession.Code, wWrongSession.Body.String())
	}
	wAfterWrongSession := clientAuthTestRequest(h, http.MethodPost, "/user-api-key", noSessionFields.Encode(), aliceCookie, nil)
	if wAfterWrongSession.Code != http.StatusForbidden || !strings.Contains(wAfterWrongSession.Body.String(), "not_logged_in") {
		t.Fatalf("credential issuance fell back to the prior session after failed login: %d %s", wAfterWrongSession.Code, wAfterWrongSession.Body.String())
	}
}
