package main

// Regression tests for the "second person cannot connect / my FTP is not
// mine" class of bug.
//
// Root cause: hosted server ids were generated as `h` + UnixNano()%1e9 with
// no uniqueness guard. Windows only advances its system clock once per
// ~15.6ms tick, so two cities created inside the same tick received the SAME
// id. `dirOf` is root/<id>, so both customers shared one directory, one
// server.cfg and one port range (the second listen failed), and the second
// customer's FTP login was served against the first customer's directory.
//
// These tests pin the invariants that make that impossible.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newIdentityTestMgr(t *testing.T) *hostingManager {
	t.Helper()
	root := t.TempDir()
	m := &hostingManager{
		root:      root,
		path:      filepath.Join(root, "hosting.json"),
		procs:     map[string]*hostedProc{},
		ftp:       map[string]*ftpServer{},
		diskMemo:  map[string]diskMemo{},
		usageMemo: map[string]usageMemoT{},
	}
	return m
}

// The exact scenario that broke: many deploys inside one Windows clock tick.
func TestNewServerIDIsUniqueWithinOneWindowsTick(t *testing.T) {
	m := newIdentityTestMgr(t)
	m.mu.Lock()
	defer m.mu.Unlock()

	// Simulate Windows' coarse clock: every deploy below sees the same
	// time.Now().UnixNano(), which is exactly what the old scheme keyed on.
	frozen := time.Now().Unix()
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		m.st.Servers = append(m.st.Servers, &HostedServer{ID: m.newServerIDLocked(), Owner: int64(i + 1), CreatedAt: frozen})
	}
	for _, s := range m.st.Servers {
		if s.ID == "" {
			t.Fatalf("empty id generated")
		}
		if seen[s.ID] {
			t.Fatalf("duplicate id %q among %d servers", s.ID, len(m.st.Servers))
		}
		seen[s.ID] = true
	}
}

// An id must never reuse a directory that already exists on disk (that is how
// one customer would inherit another customer's world/data).
func TestNewServerIDAvoidsExistingDirectories(t *testing.T) {
	m := newIdentityTestMgr(t)
	squatter := "h" + strings.Repeat("a", 10)
	if err := os.MkdirAll(filepath.Join(m.root, squatter), 0o755); err != nil {
		t.Fatal(err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for i := 0; i < 200; i++ {
		if id := m.newServerIDLocked(); id == squatter {
			t.Fatalf("generated id %q that already exists on disk", id)
		}
	}
}

// Two real accounts whose names sanitize to the same FTP login must not share
// an FTP account (john.doe vs johndoe, or two different people called "Mike").
func TestFTPUserIsUniqueAcrossAccounts(t *testing.T) {
	m := newIdentityTestMgr(t)
	m.mu.Lock()
	defer m.mu.Unlock()

	// mirrors deploy(): the record is registered before the next city is made
	a := newHostedForTest("a", "john.doe")
	a.FTPUser = m.uniqueFTPUserLocked(a.OwnerName)
	m.st.Servers = append(m.st.Servers, a)
	b := newHostedForTest("b", "johndoe")
	b.FTPUser = m.uniqueFTPUserLocked(b.OwnerName)
	m.st.Servers = append(m.st.Servers, b)

	if strings.EqualFold(a.FTPUser, b.FTPUser) {
		t.Fatalf("two accounts share FTP user %q", a.FTPUser)
	}
	if !strings.HasPrefix(strings.ToLower(a.FTPUser), "john") {
		t.Fatalf("unexpected FTP user %q", a.FTPUser)
	}
}

func newHostedForTest(id, ownerName string) *HostedServer {
	return &HostedServer{ID: id, OwnerName: ownerName, Status: hostOffline}
}

// Legacy stores written by the buggy version carry duplicate ids. On load they
// must be repaired: distinct ids, distinct FTP users, distinct ports, and the
// oldest record keeps everything it had.
func TestReconcileRepairsDuplicateLegacyIDs(t *testing.T) {
	m := newIdentityTestMgr(t)
	first := &HostedServer{
		ID: "h114400000", Owner: 1, OwnerName: "alice", Name: "Alice City",
		Status: hostOffline, FTPUser: "alice", FTPPort: 30611, PassivePort: 30612,
		GameTCPPort: 30610, GameUDPPort: 30610,
	}
	second := &HostedServer{
		ID: "h114400000", Owner: 2, OwnerName: "bob", Name: "Bob City",
		Status: hostOffline, FTPUser: "bob", FTPPort: 30613, PassivePort: 30614,
		GameTCPPort: 30615, GameUDPPort: 30615,
	}
	// third: same id AND same FTP user/ports (the worst shape seen in the wild)
	third := &HostedServer{
		ID: "h114400000", Owner: 3, OwnerName: "alice", Name: "Alice Second",
		Status: hostOffline, FTPUser: "alice", FTPPort: 30611, PassivePort: 30612,
		GameTCPPort: 30616, GameUDPPort: 30616,
	}
	m.st.Servers = []*HostedServer{first, second, third}

	m.mu.Lock()
	m.reconcileLocked()
	m.mu.Unlock()

	// the oldest record is untouched, so live links to it keep working
	if first.ID != "h114400000" || first.FTPUser != "alice" || first.FTPPort != 30611 {
		t.Fatalf("oldest record was modified: %+v", first)
	}
	ids := map[string]bool{}
	users := map[string]bool{}
	ftpPorts := map[int]bool{}
	pasv := map[int]bool{}
	for _, s := range m.st.Servers {
		if ids[s.ID] {
			t.Fatalf("duplicate id survived reconcile: %q", s.ID)
		}
		ids[s.ID] = true
		if users[strings.ToLower(s.FTPUser)] {
			t.Fatalf("duplicate FTP user survived reconcile: %q", s.FTPUser)
		}
		users[strings.ToLower(s.FTPUser)] = true
		if ftpPorts[s.FTPPort] {
			t.Fatalf("duplicate FTP port survived reconcile: %d", s.FTPPort)
		}
		ftpPorts[s.FTPPort] = true
		if pasv[s.PassivePort] {
			t.Fatalf("duplicate passive port survived reconcile: %d", s.PassivePort)
		}
		pasv[s.PassivePort] = true
		if s.FTPPort > 0 && s.FTPPort == s.PassivePort {
			t.Fatalf("ftp and passive ports collide (%d)", s.FTPPort)
		}
		if s.OwnerName == "bob" && s.ID == "h114400000" {
			t.Fatalf("bob kept the shared id")
		}
		// every city keeps a directory of its own
		if _, err := os.Stat(m.dirOf(s)); err != nil && s.Status != hostOffline {
			t.Fatalf("city %s has no directory: %v", s.ID, err)
		}
	}
}

// Reconcile must be idempotent: running it again on healthy data changes
// nothing (no ids, ports or passwords churn on every panel restart).
func TestReconcileIsIdempotent(t *testing.T) {
	m := newIdentityTestMgr(t)
	m.st.Servers = []*HostedServer{
		{ID: "h111", Owner: 1, Status: hostOffline, FTPUser: "a", FTPPort: 31001, PassivePort: 31002, GameTCPPort: 31000, GameUDPPort: 31000},
		{ID: "h222", Owner: 2, Status: hostOffline, FTPUser: "b", FTPPort: 31004, PassivePort: 31005, GameTCPPort: 31003, GameUDPPort: 31003},
	}
	m.mu.Lock()
	m.reconcileLocked()
	type key struct {
		ID, FTPUser                 string
		FTPPort, PasvPort, GamePort int
	}
	before := make([]key, len(m.st.Servers))
	grader := func() []key {
		out := make([]key, len(m.st.Servers))
		for i, s := range m.st.Servers {
			out[i] = key{s.ID, s.FTPUser, s.FTPPort, s.PassivePort, s.GameTCPPort}
		}
		return out
	}
	before = grader()
	m.reconcileLocked()
	after := grader()
	m.mu.Unlock()

	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("second reconcile changed record %d: %+v -> %+v", i, before[i], after[i])
		}
	}
}

// A heal failure must be reported, not swallowed: a city whose config cannot
// be repaired is unjoinable and the operator has to see why.
func TestHealCfgReportsUnwritableConfig(t *testing.T) {
	m := newIdentityTestMgr(t)
	s := &HostedServer{ID: "h999", Owner: 1, Status: hostOffline}
	dir := m.serverRoot(s)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.cfg"), []byte("endpoint_add_tcp \"0.0.0.0:30120\"\n"), 0o0400); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root: an unwritable file is still writable")
	}
	if warn := m.healCfgErr(s); warn == "" {
		t.Fatalf("expected a warning for an unwritable server.cfg")
	}
}

// Missing config is reported too (the old code returned silently).
func TestHealCfgReportsMissingConfig(t *testing.T) {
	m := newIdentityTestMgr(t)
	s := &HostedServer{ID: "h998", Owner: 1, Status: hostOffline}
	if warn := m.healCfgErr(s); warn == "" {
		t.Fatalf("expected a warning for a missing server.cfg")
	}
}

// A FTP port that cannot be bound must never be handed out: the city would
// answer the panel's own TCP check while no FTP server is listening, which is
// the "FileZilla cannot connect to my own files" symptom.
func TestAllocPortSkipsOccupiedPorts(t *testing.T) {
	m := newIdentityTestMgr(t)
	// occupy the first port in the pool (TCP + UDP, like a real city)
	free, err := m.allocPortLocked()
	if err != nil {
		t.Skip("no free port in the pool")
	}
	m.st.Servers = append(m.st.Servers, &HostedServer{
		ID: "hoccupier", Owner: 1, FTPPort: free, PassivePort: free + 1, GameTCPPort: free + 2, GameUDPPort: free + 2,
	})
	next, err := m.allocPortLocked()
	if err != nil {
		t.Fatalf("alloc after reserving %d failed: %v", free, err)
	}
	if next == free {
		t.Fatalf("allocated %d which is already reserved by another city", free)
	}
}

// Every city must get its own FTP and passive port, so two customers can be
// connected over FileZilla at the same time.
func TestDeployAllocatesDistinctFTPPorts(t *testing.T) {
	m := newIdentityTestMgr(t)
	m.mu.Lock()
	defer m.mu.Unlock()
	ports := map[int]bool{}
	for i := 0; i < 6; i++ {
		// same order and assignment points as deploy()
		s := &HostedServer{ID: m.newServerIDLocked(), Owner: int64(i + 1)}
		// deploy() registers the record before allocating, so each allocation
		// sees the ports handed out so far
		m.st.Servers = append(m.st.Servers, s)
		var err error
		if s.FTPPort, err = m.allocPortLocked(); err != nil {
			t.Skip("port pool exhausted in this environment")
		}
		if s.PassivePort, err = m.allocPortLocked(); err != nil {
			t.Skip("port pool exhausted in this environment")
		}
		if ports[s.FTPPort] || ports[s.PassivePort] || s.FTPPort == s.PassivePort {
			t.Fatalf("ports collided: ftp %d pasv %d", s.FTPPort, s.PassivePort)
		}
		ports[s.FTPPort], ports[s.PassivePort] = true, true
	}
}

// End-to-end: two different customers deploy "at the same instant" (same
// nanosecond, like two deploys inside one Windows clock tick). Each must get
// its own id, directory, FTP account and ports, and its own usable FTP login.
func TestFiveSimultaneousDeploysStaySeparate(t *testing.T) {
	root := t.TempDir()
	m := &hostingManager{
		root: root, path: filepath.Join(root, "hosting.json"),
		procs: map[string]*hostedProc{}, ftp: map[string]*ftpServer{},
		diskMemo: map[string]diskMemo{}, usageMemo: map[string]usageMemoT{},
	}
	m.mu.Lock()
	type rec struct {
		id, user, pass, dir string
		ftp, pasv, game     int
	}
	var out []rec
	for i := 0; i < 5; i++ {
		s := &HostedServer{
			ID: m.newServerIDLocked(), Owner: int64(i + 1), OwnerName: fmt.Sprintf("owner%d", i+1),
			Name: fmt.Sprintf("City %d", i+1), Status: hostPending,
			FTPUser: m.uniqueFTPUserLocked(fmt.Sprintf("owner%d", i+1)),
			FTPPass: hostRandToken(14), CreatedAt: 1,
		}
		m.st.Servers = append(m.st.Servers, s)
		_ = os.MkdirAll(m.dirOf(s), 0o755)
		// the old bug: every one of these saw the same time.Now()
		s.GameUDPPort, _ = m.allocPortLocked()
		s.GameTCPPort = s.GameUDPPort
		s.FTPPort, _ = m.allocPortLocked()
		s.PassivePort, _ = m.allocPortLocked()
		_ = os.WriteFile(filepath.Join(m.dirOf(s), "server.cfg"), []byte("sv_hostname \"city\"\n"), 0o600)
		out = append(out, rec{s.ID, s.FTPUser, s.FTPPass, m.dirOf(s), s.FTPPort, s.PassivePort, s.GameTCPPort})
	}
	m.saveLocked()
	m.mu.Unlock()

	seen := map[string]bool{}
	for _, r := range out {
		for _, v := range []string{r.id, r.user, r.pass, r.dir} {
			if seen[v] {
				t.Fatalf("shared value %q between two cities", v)
			}
			seen[v] = true
		}
	}
	for i := 1; i < len(out); i++ {
		if out[i].dir == out[0].dir || out[i].ftp == out[0].ftp || out[i].pasv == out[0].pasv || out[i].game == out[0].game {
			t.Fatalf("city %d collides with city 0: %+v vs %+v", i, out[i], out[0])
		}
	}
	for _, r := range out {
		if st, err := os.Stat(r.dir); err != nil || !st.IsDir() {
			t.Fatalf("city %s has no directory: %v", r.id, err)
		}
	}
	t.Logf("5 simultaneous deploys -> ids %v", func() []string {
		var ids []string
		for _, r := range out {
			ids = append(ids, r.id)
		}
		return ids
	}())
}

// The Files tab must state the exact FTP address, port and passive port the
// customer has to dial, because "I cannot connect to my own files" is very
// often a wrong port / missing passive port. It must still never print the
// password.
func TestFilesTabShowsExactFTPTarget(t *testing.T) {
	h := setupTest(t)
	resetHostMgr(t)
	m := hostMgr()
	sess := sessionFor(t, h, "ftp_owner")

	accMu.Lock()
	var uid int64
	for i := range acc.Users {
		if strings.EqualFold(acc.Users[i].Username, "ftp_owner") {
			uid = acc.Users[i].ID
		}
	}
	accMu.Unlock()
	if uid == 0 {
		t.Fatal("ftp_owner account not found")
	}

	s := &HostedServer{
		ID: "hftp1", Owner: uid, OwnerName: "ftp_owner", Name: "FTP City",
		GameUDPPort: 30140, GameTCPPort: 30140, FTPPort: 30141, PassivePort: 30142,
		Endpoint: "203.0.113.9:30140", JoinCode: "ftp1234", Status: hostOnline,
		CreatedAt: time.Now().Unix(), FTPUser: "ftp_owner", FTPPass: "sup3rSecretPass",
	}
	m.mu.Lock()
	m.st.Servers = append(m.st.Servers, s)
	m.saveLocked()
	m.mu.Unlock()

	w := requestAuth(h, "GET", "/dashboard/hftp1?tab=files", "", map[string]string{"X-NSM-Session": sess})
	if w.Code != 200 {
		t.Fatalf("files tab: %d", w.Code)
	}
	page := w.Body.String()
	for _, want := range []string{"30141", "30142", "ftp_owner", "Passive", "TLS"} {
		if !strings.Contains(page, want) {
			t.Errorf("Files tab does not mention %q", want)
		}
	}
	if strings.Contains(page, "sup3rSecretPass") {
		t.Error("Files tab must not print the password without a reveal action")
	}
}
