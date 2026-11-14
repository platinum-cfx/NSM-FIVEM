// hosting_readiness.go — real connection readiness for hosted cities.
//
// A hosted server is NOT "online" because a process exists. It is online only
// when its runtime answers its own HTTP endpoint, because that is the exact
// document a connecting FiveM client reads (and acts on) before it can build a
// session:
//
//	GET http://<ip>:<gameport>/info.json
//	  -> {"enhancedHostSupport": bool, "onesync": bool, "onesync_big": bool,
//	      "maxClients": int, "protocol": int, "resources": [...]}
//
// The handshake fields in that document decide whether the session-provider
// exchange can succeed at all, so the probe records them verbatim and the
// panel reports them. Nothing here fabricates a value: if /info.json does not
// answer, the server is reported as unreachable.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// hostReadyTimeout bounds how long a starting city may take to answer
	// /info.json before it is reported as unreachable rather than online.
	hostReadyTimeout = 180 * time.Second
	// hostReadyInterval is the delay between readiness probes.
	hostReadyInterval = 3 * time.Second
	// hostProbeTimeout bounds a single /info.json request.
	hostProbeTimeout = 5 * time.Second
)

// fetchHostHandshake reads /info.json from a hosted server's own game port and
// extracts the handshake fields a connecting client uses.
func fetchHostHandshake(port int) (*hostHandshake, error) {
	if port <= 0 {
		return nil, fmt.Errorf("no game port allocated")
	}
	client := &http.Client{Timeout: hostProbeTimeout}
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/info.json"

	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("/info.json returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return parseHostHandshake(body)
}

// parseHostHandshake converts the raw /info.json document into the diagnostic
// handshake record. Unknown/missing fields are reported as zero values rather
// than guessed.
func parseHostHandshake(body []byte) (*hostHandshake, error) {
	var doc struct {
		Server              string          `json:"server"`
		EnhancedHostSupport json.RawMessage `json:"enhancedHostSupport"`
		OneSync             json.RawMessage `json:"onesync"`
		OneSyncBig          json.RawMessage `json:"onesync_big"`
		MaxClients          json.RawMessage `json:"maxClients"`
		Protocol            json.RawMessage `json:"protocol"`
		Resources           []string        `json:"resources"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("/info.json is not valid JSON: %w", err)
	}

	h := &hostHandshake{
		Server:     doc.Server,
		Resources:  len(doc.Resources),
		CheckedAt:  time.Now().Unix(),
		MaxClients: jsonInt(doc.MaxClients),
		Protocol:   jsonInt(doc.Protocol),
	}
	h.EnhancedHostSupport = jsonBool(doc.EnhancedHostSupport)
	h.OneSync = jsonBool(doc.OneSync)
	h.OneSyncBig = jsonBool(doc.OneSyncBig)
	for _, name := range doc.Resources {
		if strings.EqualFold(name, "sessionmanager") {
			h.SessionManager = true
			break
		}
	}
	return h, nil
}

// jsonBool accepts the several ways the server serialises a flag (real JSON
// booleans, the strings "true"/"1", or numeric 0/1).
func jsonBool(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.ToLower(strings.TrimSpace(s))
		return s == "true" || s == "1" || s == "yes" || s == "on"
	}
	return jsonInt(raw) != 0
}

func jsonInt(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, _ := strconv.Atoi(strings.TrimSpace(s))
		return v
	}
	return 0
}

// endpointReachable reports whether a TCP connect to the public endpoint
// succeeds from this machine. It is a network-path check, not a game check.
func endpointReachable(host string, port int, timeout time.Duration) (bool, string) {
	if host == "" || port <= 0 {
		return false, "no endpoint allocated"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), timeout)
	if err != nil {
		return false, err.Error()
	}
	_ = conn.Close()
	return true, ""
}

// handshakeSummary is the one-line health statement shown to customers.
func handshakeSummary(s *HostedServer) string {
	if s == nil {
		return ""
	}
	if s.Handshake == nil {
		if s.Status == hostOnline {
			return "Online — handshake not sampled yet"
		}
		return ""
	}
	h := s.Handshake
	if !h.EnhancedHostSupport && !h.OneSync {
		return "Running, but clients cannot open a session (no session provider)"
	}
	if !h.SessionManager {
		return "Running, but sessionmanager is not started"
	}
	return fmt.Sprintf("Ready — clients can connect (%d slots)", h.MaxClients)
}
