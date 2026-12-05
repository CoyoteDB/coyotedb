package agent

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/pg"
)

// world builds a DashStatus: computers a (main, this), b (copy) and, when
// witness, w.
func world(witness bool) DashStatus {
	s := DashStatus{Self: "id-a"}
	s.Cluster.PrimaryID, s.Cluster.PrimaryName, s.Cluster.LeaderID = "id-a", "node-a", "id-a"
	s.Cluster.StandbyEligible = true
	s.Cluster.SyncK = 1
	s.Nodes = []DashMember{
		{MemberView: MemberView{ID: "id-a", Name: "node-a", Role: string(cluster.RoleData), Suffrage: string(cluster.Voter), Primary: true, This: true, Reachable: true,
			Report: &NodeReport{State: "primary"}}},
		{MemberView: MemberView{ID: "id-b", Name: "node-b", Role: string(cluster.RoleData), Suffrage: string(cluster.Voter), Reachable: true, InSyncSet: true,
			Replication: "streaming (sync)", Report: &NodeReport{State: "standby"}}},
	}
	if witness {
		s.Nodes = append(s.Nodes, DashMember{MemberView: MemberView{ID: "id-w", Name: "owl", Role: string(cluster.RoleWitness), Suffrage: string(cluster.Voter), Reachable: true}})
	}
	return s
}

// Each verdict of `coyote status` (audit #2), and which one is Down
// (exit code 1, D76).
func TestStatusVerdicts(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		make  func() DashStatus
		tone  string
		words []string
	}{
		{"two and a witness, healthy", func() DashStatus { return world(true) }, ToneOK, []string{"owl keeps watch", "takes over by itself"}},
		{"two, no witness", func() DashStatus { return world(false) }, ToneOK, []string{"with a copy on the second computer", "Add a witness"}},
		{"one copy", func() DashStatus {
			s := world(true)
			s.Health.OneCopy = true
			s.Health.OneCopySince = now.Add(-10 * time.Minute)
			s.Nodes[1].Reachable = false
			return s
		}, ToneOneCopy, []string{"only on node-a right now since " + now.Add(-10*time.Minute).Local().Format("15:04"), "Writes still work"}},
		{"main stopped, two computers", func() DashStatus {
			s := world(false)
			s.Self = "id-b"
			s.Nodes[0].This, s.Nodes[0].Reachable = false, false
			s.Nodes[1].This = true
			s.Health.FailoverCode = "two_nodes"
			return s
		}, ToneDown, []string{"node-a, the main computer, is not responding", "Start node-a again", "witness"}},
		{"main stopped, copy takes over", func() DashStatus {
			s := world(true)
			s.Self = "id-b"
			s.Nodes[0].This, s.Nodes[0].Reachable = false, false
			s.Nodes[1].This = true
			s.Health.FailoverCode = "waiting_lease"
			return s
		}, ToneSwitching, []string{"stopped responding", "takes over by itself"}},
		{"no leader", func() DashStatus {
			s := world(true)
			s.Cluster.LeaderID = ""
			s.Nodes[1].Reachable, s.Nodes[2].Reachable = false, false
			return s
		}, ToneDown, []string{"Not enough computers", "Start node-b or owl again"}},
		{"no main", func() DashStatus {
			s := world(true)
			s.Cluster.PrimaryID, s.Cluster.PrimaryName = "", ""
			s.Nodes[0].Primary = false
			return s
		}, ToneDown, []string{"No computer is the main one"}},
		{"witness down", func() DashStatus {
			s := world(true)
			s.Nodes[2].Reachable = false
			return s
		}, ToneAttention, []string{"The witness owl is not responding", "no copy takes over by itself"}},
		{"backups", func() DashStatus {
			s := world(true)
			s.Backup = &BackupView{Enabled: true, Problem: "The last backup failed."}
			return s
		}, ToneAttention, []string{"Backups need attention", "database itself is fine"}},
		{"waiting to reach the others", func() DashStatus {
			s := world(true)
			s.Waiting = &WaitingView{}
			return s
		}, ToneAttention, []string{"has not reached the other computers"}},
	}
	for _, c := range cases {
		v := StatusVerdict(c.make(), now)
		text := v.Sentence + " " + v.Next
		if v.Tone != c.tone || v.Label != toneLabel[c.tone] {
			t.Errorf("%s: tone %q label %q, want %q: %s", c.name, v.Tone, v.Label, c.tone, text)
		}
		if v.Down() != (c.tone == ToneDown) {
			t.Errorf("%s: Down() = %v", c.name, v.Down())
		}
		for _, w := range c.words {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q lacks %q", c.name, text, w)
			}
		}
		if strings.Contains(text, " node ") || strings.Contains(text, "cluster") {
			t.Errorf("%s: not in D74 words: %q", c.name, text)
		}
	}
}

func TestComputerRows(t *testing.T) {
	s := world(true)
	s.Nodes[1].Reachable = false
	rows := ComputerRows(s)
	if len(rows) != 3 || rows[0].Role != "main" || !rows[0].This || rows[1].Role != "copy" || rows[2].Role != "witness" {
		t.Fatalf("rows: %+v", rows)
	}
	if !strings.Contains(rows[1].State, "not responding") {
		t.Fatalf("a copy that does not answer: %+v", rows[1])
	}
}

// The ready banner (audit #3): how to connect an app, and what closing the
// window does, with the one way to keep it running.
func TestReadyBanner(t *testing.T) {
	base := bannerInput{Name: "node-a", Main: true, LogDir: "/srv/coyote/logs", DataDir: "/srv/coyote", ServiceOK: true}
	text := strings.Join(readyBanner(base), "\n")
	for _, w := range []string{"Your database is running (node-a, the main computer).", "coyote conninfo --data-dir /srv/coyote",
		"Keep this window open: closing it (or Ctrl-C) stops the database", "coyote service install --data-dir /srv/coyote"} {
		if !strings.Contains(text, w) {
			t.Errorf("native, outside home: lacks %q:\n%s", w, text)
		}
	}
	if strings.Contains(text, "--admin") || strings.Contains(text, "postgres://") {
		t.Errorf("banner shows the administrator string:\n%s", text)
	}

	home := base
	home.ServiceOK, home.DefaultDir = false, true
	text = strings.Join(readyBanner(home), "\n")
	if !strings.Contains(text, "cannot use a folder inside your home folder") || strings.Contains(text, "service install") ||
		!strings.Contains(text, "coyote conninfo ") {
		t.Errorf("home folder:\n%s", text)
	}

	svc := base
	svc.Service = true
	text = strings.Join(readyBanner(svc), "\n")
	if !strings.Contains(text, "starts again when the computer restarts") || strings.Contains(text, "Keep this window open") {
		t.Errorf("service:\n%s", text)
	}

	dock := base
	dock.Container = "docker"
	text = strings.Join(readyBanner(dock), "\n")
	if !strings.Contains(text, "docker exec CONTAINER coyote conninfo") || !strings.Contains(text, "--restart unless-stopped") {
		t.Errorf("docker:\n%s", text)
	}
	dock.ContainerID = "3f2a1b9c8d7e" // D89: the ID when it is known
	if text = strings.Join(readyBanner(dock), "\n"); !strings.Contains(text, "docker exec 3f2a1b9c8d7e coyote dashboard") || strings.Contains(text, "CONTAINER") {
		t.Errorf("docker with its ID:\n%s", text)
	}

	copyOf := bannerInput{Name: "node-b", MainOf: "node-a", DataDir: "/srv/coyote", DefaultDir: true, ServiceOK: true}
	text = strings.Join(readyBanner(copyOf), "\n")
	if !strings.Contains(text, "node-b, a copy of node-a, following live") {
		t.Errorf("copy:\n%s", text)
	}

	wit := bannerInput{Name: "owl", Witness: true, DataDir: "/srv/coyote", DefaultDir: true, ServiceOK: true}
	text = strings.Join(readyBanner(wit), "\n")
	if !strings.Contains(text, "it holds no data; it only helps the others agree") || strings.Contains(text, "Connect your app") {
		t.Errorf("witness:\n%s", text)
	}
}

// The main computer being gone comes first; "no other computer answers"
// is the address explanation only with address evidence (audit #1).
func TestOrderProblems(t *testing.T) {
	ps := []Problem{
		{Code: codeOneCopy, Severity: sevWarning},
		{Code: codePeersUnreachable, Severity: sevProblem},
		{Code: codeNodeUnreachable, Severity: sevProblem},
		{Code: codeTwoNodes, Severity: sevProblem},
	}
	got := orderProblems(ps)
	codes := func(ps []Problem) []string {
		var c []string
		for _, p := range ps {
			c = append(c, p.Code)
		}
		return c
	}
	if want := []string{codeTwoNodes, codeNodeUnreachable, codeOneCopy, codePeersUnreachable}; !slices.Equal(codes(got), want) {
		t.Fatalf("order %v, want %v", codes(got), want)
	}
	withAddr := append(slices.Clone(ps), Problem{Code: codeAddressGone, Severity: sevProblem})
	if c := codes(orderProblems(withAddr)); c[len(c)-1] == codePeersUnreachable {
		t.Fatalf("with address evidence, peers_unreachable is still last: %v", c)
	}
}

// The suggested client port is free on 127.0.0.1 and on every address,
// and is not one of this computer's own ports (audit B2).
func TestNextFreePortSkipsLoopbackOnlyListener(t *testing.T) {
	var ln net.Listener
	for ln == nil || ln.Addr().(*net.TCPAddr).Port >= 65530 { // room above it
		if ln != nil {
			ln.Close()
		}
		var err error
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port
	if p := nextFreePort(busy, 1, nil); p != 0 {
		t.Fatalf("port %d is taken on 127.0.0.1 only, but was suggested", p)
	}
	p := nextFreePort(busy, 6, []int{busy + 1})
	if p == busy || p == busy+1 || p == 0 {
		t.Fatalf("suggested %d (busy %d, own %d)", p, busy, busy+1)
	}
	msg := portInUseMessage(busy, busy+1)
	if strings.Contains(msg, "--client-port "+strconv.Itoa(busy+1)+" ") {
		t.Fatalf("suggests this computer's own port: %s", msg)
	}
}

// --pg-cache is remembered in agent.json and used by the next start
// without the flag (audit B10); the flag and the environment still win.
func TestPGCacheRemembered(t *testing.T) {
	dir := t.TempDir()
	st, err := loadStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, "pgcache")
	a := &Agent{cfg: Config{Cache: cache}, node: pg.Node{StateDir: dir}, st: st}
	if err := a.rememberCache(); err != nil {
		t.Fatal(err)
	}
	st2, err := loadStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COYOTE_PG_CACHE", "")
	os.Unsetenv("COYOTE_PG_CACHE")
	b := &Agent{node: pg.Node{StateDir: dir}, st: st2}
	if got := b.cacheDir(); got != cache {
		t.Fatalf("next start uses %q, want the remembered %q", got, cache)
	}
	t.Setenv("COYOTE_PG_CACHE", "/elsewhere")
	if got := b.cacheDir(); got != "/elsewhere" {
		t.Fatalf("environment ignored: %q", got)
	}
	none := &Agent{node: pg.Node{StateDir: dir}, st: &stateStore{}}
	os.Unsetenv("COYOTE_PG_CACHE")
	if got := none.cacheDir(); got != filepath.Join(dir, "cache") {
		t.Fatalf("default: %q", got)
	}
}
