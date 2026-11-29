//go:build integration && unix

// "Move a database in" from the dashboard (D72): the real agents, a real
// source PostgreSQL, through the real HTTP API with a dashboard session
// (cookie, CSRF, Origin), exactly as the page calls it. Nothing is mocked.
// The source password must never show in an answer, a log, the activity
// log or the list of running programs.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	coyoteagent "coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/migrate"
)

// seen collects every answer the dashboard got, to look for the password.
type seen struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *seen) add(b []byte) {
	s.mu.Lock()
	s.b.Write(b)
	s.b.WriteByte('\n')
	s.mu.Unlock()
}

func (s *seen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func migBody(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// migPost posts to the migrate API and keeps the answer.
func migPost(t *testing.T, d *dash, sn *seen, path string, body map[string]any) dashResp {
	t.Helper()
	r := d.post(path, migBody(body))
	sn.add(r.body)
	return r
}

func migView(t *testing.T, d *dash, sn *seen) coyoteagent.MigrateView {
	t.Helper()
	var v coyoteagent.MigrateView
	r := d.get("/v1/migrate", &v)
	sn.add(r.body)
	return v
}

// waitJob polls GET /v1/migrate until the job reaches one of states.
func waitJob(t *testing.T, d *dash, sn *seen, within time.Duration, states ...string) coyoteagent.MigrateView {
	t.Helper()
	var v coyoteagent.MigrateView
	waitFor(t, within, "the move's job to be "+strings.Join(states, " or "), func() bool {
		v = migView(t, d, sn)
		if v.Job == nil {
			return false
		}
		for _, s := range states {
			if v.Job.State == s {
				return true
			}
		}
		return false
	})
	return v
}

// noSourcePassword fails if the source password is in anything a person,
// a log or another program can see: the dashboard's answers, every file
// in each node's logs folder (agent log, activity log, the moves' logs,
// PostgreSQL's logs), the agents' output, and the source's server log.
func noSourcePassword(t *testing.T, sn *seen, src *srcPG, nodes ...*cnode) {
	t.Helper()
	if strings.Contains(sn.String(), srcPassword) {
		t.Fatal("the source password is in a dashboard answer")
	}
	check := func(path string) {
		b, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(b), srcPassword) {
			t.Fatalf("the source password is in %s", path)
		}
	}
	for _, n := range nodes {
		_ = filepath.WalkDir(filepath.Join(n.dir, "logs"), func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				check(p)
			}
			return nil
		})
		if n.a != nil && strings.Contains(n.a.out.String(), srcPassword) {
			t.Fatalf("the source password is in %s's output", n.name)
		}
	}
	check(filepath.Join(filepath.Dir(src.data), "log"))
	noPasswordInPS(t)
}

func (s *srcPG) urlWith(db, password string) string {
	return fmt.Sprintf("postgresql://postgres:%s@127.0.0.1:%d/%s?sslmode=disable", password, s.port, db)
}

func stagingLeft(t *testing.T, n *cnode) int {
	t.Helper()
	return queryInt(t, nodeDB(t, n, "postgres"), `SELECT count(*) FROM pg_database WHERE datname LIKE '%\_\_migrating' OR datname LIKE '%\_\_replaced'`)
}

// The check's refusals (bad password, no answer, a newer PostgreSQL, a
// missing extension), a cancel in the middle of a copy (nothing left),
// the one-move-per-cluster rule across computers, and a one-time move from
// a copy's control panel: same rows on both data nodes, the report, and
// the app's connection string.
func TestMigrateDashOnce(t *testing.T) {
	src := startSource(t)
	src.loadShop(1000)
	sc := src.conn("shop")
	want := map[string]string{}
	for _, tbl := range shopTables {
		want[tbl] = fingerprint(t, sc, tbl)
	}
	// A big database to cancel in the middle of its copy.
	mustExec(t, src.conn("postgres"), "CREATE DATABASE big")
	mustExec(t, src.conn("big"), `CREATE TABLE blob (id bigint PRIMARY KEY, body text NOT NULL)`)
	mustExec(t, src.conn("big"), `INSERT INTO blob SELECT g, repeat(md5(g::text), 24) FROM generate_series(1, 600000) g`)
	// A source that says it runs PostgreSQL 19: a real server whose
	// current_setting() the login finds in public first (pg_catalog is
	// named later in its search_path).
	mustExec(t, src.conn("postgres"), "CREATE DATABASE fakenew")
	mustExec(t, src.conn("fakenew"), `CREATE FUNCTION public.current_setting(text) RETURNS text LANGUAGE sql STABLE AS
	  $$SELECT CASE $1 WHEN 'server_version_num' THEN '190001' WHEN 'server_version' THEN '19.1' ELSE pg_catalog.current_setting($1) END$$`)
	mustExec(t, src.conn("postgres"), "ALTER ROLE postgres IN DATABASE fakenew SET search_path = public, pg_catalog")
	mustExec(t, src.conn("postgres"), "CREATE DATABASE absent")
	mustExec(t, src.conn("absent"), "CREATE EXTENSION coyote_absent")
	mustExec(t, src.conn("absent"), "CREATE TABLE t (id int PRIMARY KEY)")

	root := t.TempDir()
	a, b := newCNode(t, root, "node-a"), newCNode(t, root, "node-b")
	w := newWitness(t, root, "wit")
	defer stopAll(a, b, w)
	a.bootstrap()
	b.join(a)
	w.join(a)
	syncFull(t, a, b)
	a.connInfo()
	da, dbash, dw := signIn(t, a), signIn(t, b), signIn(t, w)
	sn := &seen{}

	// The witness holds no data.
	if r := migPost(t, dw, sn, "/v1/migrate/check", map[string]any{"source": src.url("shop")}); r.status != 409 || errCode(r.body) != "not_data_node" {
		t.Fatalf("check on the witness: %d %s", r.status, r.body)
	}

	// Refusals, with their codes, from the check and from a start.
	for _, c := range []struct {
		source, code string
	}{
		{src.urlWith("shop", "wrong-password"), "source_auth_failed"},
		{fmt.Sprintf("postgresql://postgres:%s@127.0.0.1:%d/shop?sslmode=disable&connect_timeout=5", srcPassword, freePort(t)), "source_unreachable"},
		{src.urlWith("nosuchdb", srcPassword), "source_db_missing"},
		{"this is not a connection string", "source_bad_string"},
	} {
		r := migPost(t, dbash, sn, "/v1/migrate/check", map[string]any{"source": c.source})
		var rep migrate.CheckReport
		if err := json.Unmarshal(r.body, &rep); err != nil || r.status != 200 || rep.OK || rep.Problem == nil || rep.Problem.Code != c.code {
			t.Fatalf("check %s: %d %s", c.code, r.status, r.body)
		}
		r = migPost(t, dbash, sn, "/v1/migrate", map[string]any{"source": c.source, "mode": "once"})
		if r.status != 400 || errCode(r.body) != c.code {
			t.Fatalf("start %s: %d %s", c.code, r.status, r.body)
		}
	}
	r := migPost(t, dbash, sn, "/v1/migrate/check", map[string]any{"source": src.url("fakenew")})
	var rep migrate.CheckReport
	_ = json.Unmarshal(r.body, &rep)
	if rep.OK || len(rep.Blockers) != 1 || rep.Blockers[0].Code != "source_too_new" || !strings.Contains(rep.Blockers[0].Message, "PostgreSQL 19.1") {
		t.Fatalf("newer source: %s", r.body)
	}
	if r := migPost(t, dbash, sn, "/v1/migrate", map[string]any{"source": src.url("fakenew"), "mode": "once"}); r.status != 400 || errCode(r.body) != "source_too_new" {
		t.Fatalf("start newer source: %d %s", r.status, r.body)
	}
	// A missing extension: named, and leaving it out clears it.
	r = migPost(t, dbash, sn, "/v1/migrate/check", map[string]any{"source": src.url("absent")})
	rep = migrate.CheckReport{}
	_ = json.Unmarshal(r.body, &rep)
	if rep.OK || len(rep.Blockers) != 1 || rep.Blockers[0].Code != "extension_missing" || rep.Blockers[0].Extension != "coyote_absent" ||
		!strings.Contains(rep.Blockers[0].Message, "tick “Leave out coyote_absent”") {
		t.Fatalf("missing extension: %s", r.body)
	}
	r = migPost(t, dbash, sn, "/v1/migrate/check", map[string]any{"source": src.url("absent"), "skip_extensions": []string{"coyote_absent"}})
	rep = migrate.CheckReport{}
	_ = json.Unmarshal(r.body, &rep)
	if !rep.OK {
		t.Fatalf("with the extension left out: %s", r.body)
	}
	if n := stagingLeft(t, a); n != 0 || userTables(t, a, "app") != 0 {
		t.Fatal("a check wrote to the cluster")
	}

	// The check of the real one: plain words, a recommendation, and the
	// live copy's own needs (the partitions have no primary key).
	r = migPost(t, dbash, sn, "/v1/migrate/check", map[string]any{"source": src.url("shop")})
	rep = migrate.CheckReport{}
	_ = json.Unmarshal(r.body, &rep)
	if !rep.OK || rep.Recommended != "once" || rep.Source.Tables != 5 || rep.Into.MainNode != "node-a" || rep.Live.Here || rep.Live.Possible ||
		len(rep.NotCarried) != 1 || rep.Source.Describe != fmt.Sprintf("127.0.0.1:%d, database shop", src.port) {
		t.Fatalf("check shop: %s", r.body)
	}
	codes := []string{}
	for _, bl := range rep.Live.Blockers {
		codes = append(codes, bl.Code)
	}
	if strings.Join(codes, ",") != "live_no_identity,live_not_main" {
		t.Fatalf("live blockers: %v", codes)
	}

	// Cancel in the middle of a copy, from node-a's control panel.
	r = migPost(t, da, sn, "/v1/migrate", map[string]any{"source": src.url("big"), "mode": "once"})
	if r.status != 202 {
		t.Fatalf("start big: %d %s", r.status, r.body)
	}
	waitFor(t, 3*time.Minute, "the big copy to be copying in", func() bool {
		v := migView(t, da, sn)
		return v.Job != nil && (v.Job.Phase == migrate.PhaseCopyIn || v.Job.State != "running")
	})
	noPasswordInPS(t) // pg_dump / pg_restore run now
	// One move per cluster: node-b's control panel is refused while it runs.
	if r := migPost(t, dbash, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "once"}); r.status != 409 || errCode(r.body) != "migrate_running" ||
		!strings.Contains(string(r.body), "the control panel on node-a") {
		t.Fatalf("second move from node-b: %d %s", r.status, r.body)
	}
	if v := migView(t, dbash, sn); v.Busy == nil || v.Busy.By != "the control panel on node-a" {
		t.Fatalf("busy on node-b: %+v", v.Busy)
	}
	if r := migPost(t, da, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "once"}); r.status != 409 || errCode(r.body) != "migrate_running" {
		t.Fatalf("second move from node-a: %d %s", r.status, r.body)
	}
	if v := migView(t, da, sn); v.Job.State != "running" {
		t.Fatalf("the big copy ended before it could be cancelled (%s); make it bigger", v.Job.State)
	}
	if r := migPost(t, da, sn, "/v1/migrate/cancel", map[string]any{}); r.status != 202 {
		t.Fatalf("cancel: %d %s", r.status, r.body)
	}
	v := waitJob(t, da, sn, 3*time.Minute, "cancelled", "failed", "done")
	if v.Job.State != "cancelled" || v.Job.LeftBehind != migrate.LeftNothing {
		t.Fatalf("after cancel: %+v", v.Job)
	}
	if n := stagingLeft(t, a); n != 0 {
		t.Fatalf("%d staging databases left after the cancel", n)
	}
	if n := userTables(t, a, "app"); n != 0 {
		t.Fatalf("the cancel left %d tables in app", n)
	}

	// The move, from the copy's control panel (it goes to the main node
	// through the client port).
	r = migPost(t, dbash, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "once"})
	if r.status != 202 {
		t.Fatalf("start: %d %s", r.status, r.body)
	}
	v = waitJob(t, dbash, sn, 5*time.Minute, "done", "failed", "cancelled")
	if v.Job.State != "done" || v.Job.Result == nil {
		t.Fatalf("move: %+v\n%s", v.Job, strings.Join(v.Job.Lines, "\n"))
	}
	t.Logf("job lines:\n%s", strings.Join(v.Job.Lines, "\n"))
	res := v.Job.Result
	if res.Tables != 5 || res.Rows == 0 || res.Sequences == 0 || res.AppStep != migrate.AppStep || len(res.NotCarried) != 1 || len(res.NotCopied) != 0 {
		t.Fatalf("result %+v", res)
	}
	if !strings.Contains(strings.Join(v.Job.Lines, "\n"), "5 tables match the source") {
		t.Fatalf("lines: %v", v.Job.Lines)
	}
	sameAsSource(t, a, want)
	sameAsSource(t, b, want)
	if n := stagingLeft(t, a); n != 0 {
		t.Fatalf("%d staging databases left", n)
	}
	// The app's new connection string works: the one the Connect page
	// shows (the password by its reveal).
	app, err := tryConnect(b.connInfo().URL)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())
	if id := queryInt(t, app, "INSERT INTO orders (customer_id, sku, qty, placed) VALUES (1, 'sku-1', 1, current_date) RETURNING id"); id <= 80000 {
		t.Fatalf("new order id %d collides with copied rows", id)
	}
	// Not empty now: refused with its code until replace is confirmed.
	r = migPost(t, dbash, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "once"})
	if r.status != 400 || errCode(r.body) != "target_not_empty" {
		t.Fatalf("second move: %d %s", r.status, r.body)
	}
	r = migPost(t, dbash, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "once", "replace": true, "confirm_database": "nope"})
	if r.status != 400 || errCode(r.body) != "bad_request" {
		t.Fatalf("replace without the name: %d %s", r.status, r.body)
	}
	// Activity log: the move is there, in plain words.
	var evs struct {
		Events []coyoteagent.Event `json:"events"`
	}
	er := dbash.get("/v1/events?limit=50", &evs)
	sn.add(er.body)
	kinds := map[string]bool{}
	for _, e := range evs.Events {
		kinds[e.Kind] = true
	}
	if !kinds["migrate_started"] || !kinds["migrate_done"] {
		t.Fatalf("activity on node-b: %s", er.body)
	}
	noSourcePassword(t, sn, src, a, b, w)
}

// A live copy from the dashboard: refused on a copy's computer with where
// to go and nothing started; a cancel removes everything; then the real
// one keeps up with an app that writes, survives the main node being
// killed, and is switched in from the new main node's control panel.
func TestMigrateDashLive(t *testing.T) {
	src := startSource(t)
	src.loadShop(200)
	sc := src.conn("shop")
	mustExec(t, sc, `CREATE TABLE ticks (id bigserial PRIMARY KEY, n int NOT NULL, at timestamptz NOT NULL)`)
	mustExec(t, sc, `ALTER TABLE events_2025 REPLICA IDENTITY FULL`)
	mustExec(t, sc, `ALTER TABLE events_2026 REPLICA IDENTITY FULL`)

	root := t.TempDir()
	a, b := newCNode(t, root, "node-a"), newCNode(t, root, "node-b")
	w := newWitness(t, root, "wit")
	defer stopAll(a, b, w)
	a.bootstrap()
	b.join(a)
	w.join(a)
	syncFull(t, a, b)
	a.connInfo()
	da, dbash := signIn(t, a), signIn(t, b)
	sn := &seen{}
	pubs := func() int { return queryInt(t, sc, "SELECT count(*) FROM pg_publication") }
	slots := func() int { return queryInt(t, sc, "SELECT count(*) FROM pg_replication_slots") }

	// On a copy's computer: the check says where to go, a start is
	// refused with the main node's name, and nothing was started.
	r := migPost(t, dbash, sn, "/v1/migrate/check", map[string]any{"source": src.url("shop")})
	var rep migrate.CheckReport
	_ = json.Unmarshal(r.body, &rep)
	if !rep.OK || rep.Live.Possible || len(rep.Live.Blockers) != 1 || rep.Live.Blockers[0].Code != "live_not_main" ||
		!strings.Contains(rep.Live.Blockers[0].Message, migrate.NotMainLine("node-a")) {
		t.Fatalf("live check on node-b: %s", r.body)
	}
	r = migPost(t, dbash, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "live"})
	var refusal struct {
		Details struct {
			MainNode string `json:"main_node"`
		} `json:"details"`
	}
	_ = json.Unmarshal(r.body, &refusal)
	if r.status != 409 || errCode(r.body) != "live_not_main" || refusal.Details.MainNode != "node-a" {
		t.Fatalf("live start on node-b: %d %s", r.status, r.body)
	}
	if pubs() != 0 || slots() != 0 || stagingLeft(t, a) != 0 {
		t.Fatal("a refused live start left something behind")
	}

	// Start on the main node, then cancel: nothing left on either side.
	r = migPost(t, da, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "live"})
	if r.status != 202 {
		t.Fatalf("live start: %d %s", r.status, r.body)
	}
	waitFor(t, 2*time.Minute, "the subscription to exist", func() bool {
		v := migView(t, da, sn)
		return v.Job != nil && (v.Job.Phase == migrate.PhaseInitialCopy || v.Job.State != "running")
	})
	if r := migPost(t, da, sn, "/v1/migrate/cancel", map[string]any{}); r.status != 202 {
		t.Fatalf("cancel: %d %s", r.status, r.body)
	}
	v := waitJob(t, da, sn, 3*time.Minute, "cancelled", "failed")
	if v.Job.State != "cancelled" || v.Job.LeftBehind != migrate.LeftNothingLive {
		t.Fatalf("live cancel: %+v", v.Job)
	}
	if v.Live != nil {
		t.Fatalf("a live copy still shows: %+v", v.Live)
	}
	if pubs() != 0 || slots() != 0 || stagingLeft(t, a) != 0 ||
		queryInt(t, nodeDB(t, a, "postgres"), "SELECT count(*) FROM pg_subscription") != 0 {
		t.Fatal("the cancel left a publication, slot, subscription or staging database")
	}

	// The real one, while the app writes to the old database.
	wr := startWriter(t, src)
	r = migPost(t, da, sn, "/v1/migrate", map[string]any{"source": src.url("shop"), "mode": "live"})
	if r.status != 202 {
		t.Fatalf("live start: %d %s", r.status, r.body)
	}
	v = waitJob(t, da, sn, 5*time.Minute, "done", "failed", "cancelled")
	if v.Job.State != "done" {
		t.Fatalf("live start: %+v\n%s", v.Job, strings.Join(v.Job.Lines, "\n"))
	}
	waitFor(t, time.Minute, "the live copy following on node-a", func() bool {
		v = migView(t, da, sn)
		return v.Live != nil && v.Live.State == "following" && v.Live.Here && v.Live.BehindBytes != nil
	})
	if v.Live.Tables != 6 || v.Live.TablesCopied != 6 || v.Live.Source == "" || v.Live.Message != migrate.LiveFollowing {
		t.Fatalf("live on node-a: %+v", v.Live)
	}
	// node-b's control panel sees it and says where to go.
	vb := migView(t, dbash, sn)
	if vb.Live == nil || vb.Live.Here || vb.Live.State != "following" || vb.Live.Message != migrate.LiveElsewhere("node-a") {
		t.Fatalf("live on node-b: %+v", vb.Live)
	}
	if r := migPost(t, dbash, sn, "/v1/migrate/cutover", map[string]any{"app_stopped": true}); r.status != 409 || errCode(r.body) != "live_not_main" {
		t.Fatalf("cutover on node-b: %d %s", r.status, r.body)
	}
	waitFor(t, 60*time.Second, "new rows reaching the cluster", func() bool {
		n, ok := countOn(a, "app__migrating", "SELECT count(*) FROM ticks")
		return ok && n > 20
	})

	// Kill the main node while the app keeps writing.
	before := wr.commits.Load()
	a.killAgent()
	waitFor(t, 90*time.Second, "node-b to become the main node", func() bool {
		return b.isPrimary() && b.clusterStatus().Cluster.PrimaryName == b.name
	})
	// The new main node's control panel shows the live copy, here.
	waitFor(t, 3*time.Minute, "the live copy following on node-b with changes after the kill", func() bool {
		vb = migView(t, dbash, sn)
		n, ok := countOn(b, "app__migrating", "SELECT count(*) FROM ticks")
		return vb.Live != nil && vb.Live.Here && vb.Live.State == "following" && vb.Live.Connected != nil && *vb.Live.Connected &&
			ok && wr.commits.Load() > before+50 && n > before+50
	})

	// Switch: needs the app stopped.
	if r := migPost(t, dbash, sn, "/v1/migrate/cutover", map[string]any{"app_stopped": false}); r.status != 400 {
		t.Fatalf("cutover without app_stopped: %d %s", r.status, r.body)
	}
	wr.halt(t)
	r = migPost(t, dbash, sn, "/v1/migrate/cutover", map[string]any{"app_stopped": true})
	if r.status != 202 {
		t.Fatalf("cutover: %d %s", r.status, r.body)
	}
	vb = waitJob(t, dbash, sn, 10*time.Minute, "done", "failed", "cancelled")
	if vb.Job.State != "done" || vb.Job.Result == nil || vb.Job.Result.Tables != 6 {
		t.Fatalf("cutover: %+v\n%s", vb.Job, strings.Join(vb.Job.Lines, "\n"))
	}
	t.Logf("cutover lines:\n%s", strings.Join(vb.Job.Lines, "\n"))
	want := map[string]string{}
	for _, tbl := range append([]string{"ticks"}, shopTables...) {
		want[tbl] = fingerprint(t, sc, tbl)
	}
	sameAsSource(t, b, want)
	app, err := tryConnect(b.connInfo().URL)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())
	if id := queryInt(t, app, "INSERT INTO ticks (n, at) VALUES (0, now()) RETURNING id"); id <= queryInt(t, sc, "SELECT max(id) FROM ticks") {
		t.Fatalf("new ticks id %d is not past the source's", id)
	}
	if pubs() != 0 || slots() != 0 || stagingLeft(t, b) != 0 {
		t.Fatal("the cutover left a publication, slot or staging database")
	}
	if v := migView(t, dbash, sn); v.Live != nil {
		t.Fatalf("a live copy still shows after the cutover: %+v", v.Live)
	}
	noSourcePassword(t, sn, src, a, b, w)
}
