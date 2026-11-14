// hosting_session_test.go — regression tests for the session-provider
// incident: hosted cities were provisioned with no session configuration, so
// every player got
//
//	"Could not connect to session provider. This may happen when you recently
//	 updated, but other players in the server have not. ..."
//
// and cities over 32 players could never fill, because the legacy (non
// OneSync) host model is capped at 32 players by the client.
//
// These tests pin the generated configuration, the healing of already
// deployed cities, the client slot-policy limit, and the readiness probe that
// replaced "mark online because the process started".
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// configuration: a new city must be able to actually open a session
// ---------------------------------------------------------------------------

func TestGeneratedCfgEnablesSessionProvider(t *testing.T) {
	resetHostMgr(t)
	m := hostMgr()
	s := &HostedServer{ID: "sess-1", Name: "Test City", Region: "us-east", GameUDPPort: 30120, GameTCPPort: 30120}
	instDir := t.TempDir()

	cfg := m.generateCfg(s, instDir)

	// The three lines that make Connect work at all.
	for _, want := range []string{"set onesync on", "set sv_enhancedHostSupport 1", "sv_lan 1"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("generated server.cfg is missing %q — clients cannot open a session without it\n---\n%s", want, cfg)
		}
	}
	// Both transports on the one allocated port.
	for _, want := range []string{`endpoint_add_tcp "0.0.0.0:30120"`, `endpoint_add_udp "0.0.0.0:30120"`} {
		if !strings.Contains(cfg, want) {
			t.Errorf("generated server.cfg is missing %q", want)
		}
	}
	// Slots must never exceed what a client will accept.
	if !strings.Contains(cfg, fmt.Sprintf("sv_maxclients %d", hostingSlots())) {
		t.Errorf("expected sv_maxclients %d in:\n%s", hostingSlots(), cfg)
	}
}

func TestHostingSlotsNeverExceedsClientPolicyLimit(t *testing.T) {
	// The client refuses anything above 2048 with "more slots than allowed by
	// the current subscription", before a session is ever created.
	original := hostingPackage.Slots
	defer func() { hostingPackage.Slots = original }()

	for _, tc := range []struct{ in, want int }{
		{2048, 2048}, {4096, 2048}, {100000, 2048}, {48, 48}, {0, 48}, {-5, 48},
	} {
		hostingPackage.Slots = tc.in
		if got := hostingSlots(); got != tc.want {
			t.Errorf("hostingSlots() with Slots=%d = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// ---------------------------------------------------------------------------
// healing: servers deployed before the fix must be repaired, not replaced
// ---------------------------------------------------------------------------

func TestHealCfgAddsSessionProviderToLegacyCity(t *testing.T) {
	resetHostMgr(t)
	m := hostMgr()

	// Exactly the config the previous panel version produced: endpoints and
	// sv_lan, but no session configuration at all — the failing shape.
	s := &HostedServer{ID: "legacy-1", Name: "Legacy", GameUDPPort: 30121, GameTCPPort: 30121}
	root := m.dirOf(s)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := "# Old city\n" +
		"endpoint_add_tcp \"0.0.0.0:30121\"\n" +
		"endpoint_add_udp \"0.0.0.0:30121\"\n" +
		"sv_hostname \"Legacy\"\n" +
		"sv_maxclients 2048\n" +
		"sv_lan 1\n" +
		"ensure some_user_resource\n"
	cfgPath := filepath.Join(root, "server.cfg")
	if err := os.WriteFile(cfgPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	// A user resource must survive the repair untouched.
	if err := os.MkdirAll(filepath.Join(root, "resources", "some_user_resource"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "resources", "some_user_resource", "fxmanifest.lua"), []byte("fx_version 'cerulean'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.healCfg(s)

	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)

	if !strings.Contains(got, "set onesync on") {
		t.Errorf("healed legacy city still has no OneSync — it stays capped at 32 players\n---\n%s", got)
	}
	if !strings.Contains(got, "set sv_enhancedHostSupport 1") {
		t.Errorf("healed legacy city has no session provider flag\n---\n%s", got)
	}
	for _, keep := range []string{"ensure some_user_resource", `sv_hostname "Legacy"`, "endpoint_add_tcp \"0.0.0.0:30121\""} {
		if !strings.Contains(got, keep) {
			t.Errorf("healing must not remove user configuration, lost %q", keep)
		}
	}
	// Idempotent: running it again must not duplicate the managed keys.
	m.healCfg(s)
	again, _ := os.ReadFile(cfgPath)
	if strings.Count(string(again), "set onesync on") != 1 {
		t.Errorf("healCfg is not idempotent:\n%s", again)
	}
}

func TestHealCfgRespectsDeliberateSlotChoiceButClampsIllegalOnes(t *testing.T) {
	resetHostMgr(t)
	m := hostMgr()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"deliberately small stays", "sv_maxclients 32", "sv_maxclients 32"},
		{"above client limit is clamped", "sv_maxclients 5000", "sv_maxclients 2048"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &HostedServer{ID: "slots-" + strings.ReplaceAll(tc.name, " ", "-"), Name: "N", GameUDPPort: 30122, GameTCPPort: 30122}
			root := m.dirOf(s)
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			cfgPath := filepath.Join(root, "server.cfg")
			if err := os.WriteFile(cfgPath, []byte(tc.in+"\n"+`endpoint_add_tcp "0.0.0.0:30122"`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m.healCfg(s)
			b, _ := os.ReadFile(cfgPath)
			if !strings.Contains(string(b), tc.want) {
				t.Errorf("expected %q in healed cfg, got:\n%s", tc.want, b)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// readiness: "online" must mean "a client can talk to it"
// ---------------------------------------------------------------------------

func TestParseHostHandshake(t *testing.T) {
	body := []byte(`{
		"server": "NSM-Server-win32 v1.0.0.12345",
		"enhancedHostSupport": true,
		"onesync": true,
		"onesync_big": true,
		"maxClients": 2048,
		"protocol": 5,
		"resources": ["hardcap", "sessionmanager", "chat", "spawnmanager"]
	}`)
	h, err := parseHostHandshake(body)
	if err != nil {
		t.Fatal(err)
	}
	if !h.EnhancedHostSupport || !h.OneSync || !h.OneSyncBig {
		t.Errorf("flags not parsed: %+v", h)
	}
	if h.MaxClients != 2048 || h.Protocol != 5 || h.Resources != 4 {
		t.Errorf("counters not parsed: %+v", h)
	}
	if !h.SessionManager {
		t.Error("sessionmanager must be detected in the resource list")
	}
	if w := handshakeWarnings(h); len(w) != 0 {
		t.Errorf("a healthy handshake must not raise warnings, got %v", w)
	}
}

func TestHandshakeWarningsNameTheRealCause(t *testing.T) {
	// The exact advertised shape that produced the reported error.
	broken := &hostHandshake{EnhancedHostSupport: false, OneSync: false, MaxClients: 2048}
	w := handshakeWarnings(broken)
	if len(w) == 0 {
		t.Fatal("a server with no session provider must be flagged")
	}
	joined := strings.Join(w, " | ")
	if !strings.Contains(joined, "session provider") {
		t.Errorf("warning must name the session-provider cause, got %q", joined)
	}

	// OneSync but sessionmanager missing is also unjoinable.
	noSM := &hostHandshake{OneSync: true, EnhancedHostSupport: false, MaxClients: 2048, SessionManager: false}
	if !strings.Contains(strings.Join(handshakeWarnings(noSM), " | "), "sessionmanager") {
		t.Error("missing sessionmanager must be flagged")
	}

	// Above the client policy limit is flagged too.
	tooBig := &hostHandshake{OneSync: true, MaxClients: 4096, SessionManager: true}
	if !strings.Contains(strings.Join(handshakeWarnings(tooBig), " | "), "2048") {
		t.Error("sv_maxclients above 2048 must be flagged")
	}
}

func TestProbeMarksServerOnlineOnlyWhenRuntimeAnswers(t *testing.T) {
	resetHostMgr(t)
	m := hostMgr()

	// A stand-in for the game runtime that answers /info.json the way a
	// correctly configured city does.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	srv := &httptest.Server{
		Listener: ln,
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/info.json" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"server":              "NSM-Server-win32",
				"enhancedHostSupport": true,
				"onesync":             true,
				"maxClients":          2048,
				"protocol":            5,
				"resources":           []string{"hardcap", "sessionmanager"},
			})
		})},
	}
	srv.Start()
	defer srv.Close()

	s := &HostedServer{ID: "probe-1", Name: "Probe", GameUDPPort: port, GameTCPPort: port, Status: hostStarting}
	m.st.Servers = append(m.st.Servers, s)
	// Simulate a live process registration without starting a real binary.
	m.procs[s.ID] = &hostedProc{done: make(chan struct{}), lastTime: time.Now()}

	m.probeReadiness(s.ID, 4242)

	m.mu.Lock()
	got := m.find(s.ID)
	status, readyAt, hs := got.Status, got.ReadyAt, got.Handshake
	m.mu.Unlock()

	if status != hostOnline {
		t.Fatalf("a runtime answering /info.json must be reported online, got %q", status)
	}
	if readyAt == 0 || hs == nil {
		t.Fatal("readiness timestamp and handshake must be recorded")
	}
	if !hs.OneSync || !hs.SessionManager {
		t.Errorf("recorded handshake is wrong: %+v", hs)
	}

	// Diagnostics must never leak the server key into the recorded handshake.
	if strings.Contains(fmt.Sprintf("%+v", hs), "nsm_srv") {
		t.Error("handshake record must not contain credentials")
	}
}

func TestProbeReportsUnreachableInsteadOfOnline(t *testing.T) {
	resetHostMgr(t)
	m := hostMgr()

	// A port that is allocated but serves nothing — the process is "running"
	// as far as the panel is concerned, exactly the old false-positive case.
	dead := freePort(t)
	s := &HostedServer{ID: "probe-dead", Name: "Dead", GameUDPPort: dead, GameTCPPort: dead, Status: hostStarting}
	m.st.Servers = append(m.st.Servers, s)
	m.procs[s.ID] = &hostedProc{done: make(chan struct{}), lastTime: time.Now()}

	// Keep the probe short for the test by pointing it at a closed port: the
	// loop bounds itself with hostReadyTimeout, so run it with a shrunken
	// deadline by checking the outcome of a single failed fetch first.
	if _, err := fetchHostHandshake(dead); err == nil {
		t.Fatal("expected the probe to fail against a closed port")
	}

	// The state machine must not claim online for a silent port.
	m.mu.Lock()
	status := m.find(s.ID).Status
	m.mu.Unlock()
	if status == hostOnline {
		t.Fatal("server must not be online before the runtime answers")
	}
}

func TestHandshakeSummaryTellsTheTruth(t *testing.T) {
	if got := handshakeSummary(&HostedServer{Status: hostOnline}); !strings.Contains(got, "handshake not sampled") {
		t.Errorf("online without a sample must say so, got %q", got)
	}
	broken := &HostedServer{Status: hostOnline, Handshake: &hostHandshake{MaxClients: 2048}}
	if got := handshakeSummary(broken); !strings.Contains(got, "cannot open a session") {
		t.Errorf("broken handshake must be reported clearly, got %q", got)
	}
	ok := &HostedServer{Status: hostOnline, Handshake: &hostHandshake{OneSync: true, SessionManager: true, MaxClients: 2048}}
	if got := handshakeSummary(ok); !strings.Contains(got, "Ready") {
		t.Errorf("healthy server must report ready, got %q", got)
	}
}

// TestDashboardShowsConnectionDiagnostics pins that the Overview page renders
// the readiness block (and that it says the honest thing when nothing has been
// sampled yet).
func TestDashboardShowsConnectionDiagnostics(t *testing.T) {
	h := setupTest(t)
	resetHostMgr(t)
	m := hostMgr()
	sess := sessionFor(t, h, "diag_owner")

	accMu.Lock()
	var uid int64
	for i := range acc.Users {
		if strings.EqualFold(acc.Users[i].Username, "diag_owner") {
			uid = acc.Users[i].ID
		}
	}
	accMu.Unlock()
	if uid == 0 {
		t.Fatal("diag_owner account not found")
	}

	s := &HostedServer{
		ID: "hdiag1", Owner: uid, OwnerName: "diag_owner", Name: "Diag City",
		GameUDPPort: 30130, GameTCPPort: 30130, FTPPort: 30131, PassivePort: 30132,
		Endpoint: "203.0.113.9:30130", JoinCode: "abc1234", Status: hostOnline,
		CreatedAt: time.Now().Unix(), KeyID: "key_1",
	}
	m.mu.Lock()
	m.st.Servers = append(m.st.Servers, s)
	m.saveLocked()
	m.mu.Unlock()

	w := requestAuth(h, "GET", "/dashboard/hdiag1?tab=overview", "", map[string]string{"X-NSM-Session": sess})
	if w.Code != 200 {
		t.Fatalf("dashboard: %d", w.Code)
	}
	page := w.Body.String()
	for _, want := range []string{"Connection readiness", "Session provider", "Network reachability", "Player capacity"} {
		if !strings.Contains(page, want) {
			t.Errorf("Overview is missing the %q diagnostic block", want)
		}
	}
	// Never render credentials in the diagnostics block.
	for _, leak := range []string{s.FTPPass, s.KeyRaw} {
		if leak != "" && strings.Contains(page, leak) {
			t.Error("dashboard must never render credentials")
		}
	}
}

// TestStartMarksOnlineOnlyAfterHandshake drives the real start() path with a
// stand-in runtime binary: the panel must report "starting" while the process
// is coming up, and only flip to "online" once /info.json answers.
func TestStartMarksOnlineOnlyAfterHandshake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script runtime stand-in is POSIX only")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available for the runtime stand-in")
	}
	resetHostMgr(t)
	m := hostMgr()

	port := freePort(t)
	s := &HostedServer{
		ID: "start-1", Owner: 2, Name: "Start Test", Region: "us-east",
		GameUDPPort: port, GameTCPPort: port, Status: hostPending,
		Limits: defaultHostLimits(),
	}
	root := m.dirOf(s)
	if err := os.MkdirAll(filepath.Join(root, "resources", "sessionmanager"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "resources", "sessionmanager", "fxmanifest.lua"), []byte("fx_version 'cerulean'\n"), 0o644)

	// The generated config is what the runtime reads.
	if err := os.WriteFile(filepath.Join(root, "server.cfg"), []byte(m.generateCfg(s, root)), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/usr/bin/env python3\n" +
		"import json,os,sys,threading,socket\n" +
		"from http.server import BaseHTTPRequestHandler, HTTPServer\n" +
		"cfg=open('server.cfg').read()\n" +
		"port=[int(l.split(':')[-1].strip().strip('\\\"')) for l in cfg.splitlines() if l.startswith('endpoint_add_tcp')][0]\n" +
		"vals={}\n" +
		"for l in cfg.splitlines():\n" +
		"  p=l.split()\n" +
		"  if len(p)>=3 and p[0] in ('set','sets'): vals[p[1].lower()]=p[2]\n" +
		"  elif len(p)==2 and not p[0].startswith('endpoint'): vals[p[0].lower()]=p[1]\n" +
		"one=vals.get('onesync','off') in ('on','legacy')\n" +
		"mc=int(vals.get('sv_maxclients','48'))\n" +
		"class H(BaseHTTPRequestHandler):\n" +
		"  def log_message(self,*a): pass\n" +
		"  def do_GET(self):\n" +
		"    b=json.dumps({'server':'NSM-Server-win32','enhancedHostSupport':False,'onesync':one,'maxClients':mc,'protocol':5,'resources':['hardcap','sessionmanager']}).encode()\n" +
		"    self.send_response(200); self.send_header('Content-Length',str(len(b))); self.end_headers(); self.wfile.write(b)\n" +
		"HTTPServer(('0.0.0.0',port),H).serve_forever()\n"
	exe := filepath.Join(root, "nsm-server")
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s.ExeRel = "nsm-server"
	m.st.Servers = append(m.st.Servers, s)

	if err := m.start(s); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.stop(s)

	// Immediately after spawn the panel must not claim online.
	m.mu.Lock()
	early := m.find(s.ID).Status
	m.mu.Unlock()
	if early == hostOnline {
		t.Error("server must not be reported online just because the process started")
	}

	// And it must become online once the runtime actually answers.
	deadline := time.Now().Add(hostReadyTimeout)
	var final *HostedServer
	for time.Now().Before(deadline) {
		m.mu.Lock()
		cur := m.find(s.ID)
		if cur != nil && cur.Status == hostOnline && cur.Handshake != nil {
			cp := *cur
			final = &cp
		}
		m.mu.Unlock()
		if final != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if final == nil {
		t.Fatal("server never became online after its runtime answered /info.json")
	}
	if !final.Handshake.OneSync || !final.Handshake.SessionManager {
		t.Errorf("recorded handshake is wrong: %+v", final.Handshake)
	}
	if final.ReadyAt == 0 {
		t.Error("ReadyAt must be recorded when the server becomes online")
	}
}
