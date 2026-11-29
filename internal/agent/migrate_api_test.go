package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/migrate"
)

// The job manager of "Move a database in" (D72), driven with a scripted
// engine in place of internal/migrate: the one-job rule, cancel and
// cleanup, the state machine, the refusals, and that the source password
// never leaves a job. The engine itself is tested for real in
// test/integration (migrate_dash_test.go).

const testPW = "Sup3r-S3cret-pw"

var testSource = "postgresql://postgres:" + testPW + "@db.example.com:5432/shop"

type fakeEngine struct {
	mu        sync.Mutex
	check     *migrate.CheckReport
	checkErr  error
	runGate   chan struct{} // Run waits on it (or ctx)
	runErr    error
	runRes    *migrate.Result
	live      *migrate.LiveView
	cleanups  []migrate.Options
	cleanLeft string
	lockBusy  string
	locked    int
	runs      int
	cutovers  int
	cutErr    error
	unfinish  bool
	liveErr   error
	liveCalls int
}

func (f *fakeEngine) Check(ctx context.Context, o migrate.Options) (*migrate.CheckReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	c := *f.check
	return &c, nil
}

func (f *fakeEngine) Run(ctx context.Context, o migrate.Options) (*migrate.Result, error) {
	f.mu.Lock()
	f.runs++
	gate := f.runGate
	f.mu.Unlock()
	if !o.Locked {
		return nil, fmt.Errorf("run without the lock")
	}
	o.Progress(migrate.Progress{Phase: migrate.PhaseCopyOut, TablesDone: 1, TablesTotal: 4, BytesDone: 10, BytesTotal: 40})
	fmt.Fprintf(o.Out, "Checking the source database…\nconnecting to %s\n", o.Source)
	fmt.Fprintf(o.Log, "pg_dump: password=%s dbname=shop\n", testPW)
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			if o.Live {
				return nil, nil // the live start stops watching quietly
			}
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runErr != nil {
		return nil, f.runErr
	}
	return f.runRes, nil
}

func (f *fakeEngine) Cutover(ctx context.Context, o migrate.Options) (*migrate.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cutovers++
	if o.Confirm == nil || !o.Confirm("stopped?", "yes") {
		return nil, migrate.ErrBlocked
	}
	if f.cutErr != nil {
		return nil, f.cutErr
	}
	return &migrate.Result{Database: o.Target.Database, Tables: 6, Rows: 100}, nil
}

func (f *fakeEngine) Cleanup(ctx context.Context, o migrate.Options) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, o)
	return f.cleanLeft, nil
}

func (f *fakeEngine) FindLive(ctx context.Context, o migrate.Options) (*migrate.LiveView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.liveCalls++
	if f.liveErr != nil {
		return nil, f.liveErr
	}
	if f.live == nil {
		return nil, nil
	}
	l := *f.live
	return &l, nil
}

func (f *fakeEngine) Unfinished(ctx context.Context, o migrate.Options) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unfinish, nil
}

func (f *fakeEngine) Lock(ctx context.Context, t migrate.Target, who string) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lockBusy != "" {
		return nil, &migrate.BusyError{By: f.lockBusy}
	}
	if f.locked > 0 { // one holder at a time, as the advisory lock
		return nil, &migrate.BusyError{By: "the previous job"}
	}
	f.locked++
	return func() {
		f.mu.Lock()
		f.locked--
		f.mu.Unlock()
	}, nil
}

func (f *fakeEngine) LockHolder(ctx context.Context, t migrate.Target) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lockBusy, nil
}

// held is how many times the cluster lock is held now.
func (f *fakeEngine) held() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.locked
}

func okReport() *migrate.CheckReport {
	return &migrate.CheckReport{OK: true, Blockers: []migrate.Blocker{},
		Source:     migrate.SourceInfo{Describe: "db.example.com:5432, database shop", Version: "16.4", Tables: 4},
		LeftOut:    []string{"extension pg_stat_statements (query statistics only, holds none of your data)"},
		NotCarried: []string{migrate.NotCarried},
		Live:       migrate.LiveCheck{Possible: true, Here: true, MainNode: "node-a", Blockers: []migrate.Blocker{}},
	}
}

type harness struct {
	t      *testing.T
	m      *migrateMgr
	eng    *fakeEngine
	srv    *httptest.Server
	mu     sync.Mutex
	events []Event
	logDir string
	envErr *httpErr
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, eng: &fakeEngine{check: okReport(), runRes: &migrate.Result{Database: "app", Tables: 4, Rows: 1000, Sequences: 2}}, logDir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h.m = &migrateMgr{
		eng: h.eng,
		env: func() (migrateEnv, *httpErr) {
			if h.envErr != nil {
				return migrateEnv{}, h.envErr
			}
			return migrateEnv{LogDir: h.logDir, ThisNode: "node-a", MainNode: "node-a"}, nil
		},
		jobCtx: func() context.Context { return ctx },
		event: func(e Event) {
			h.mu.Lock()
			h.events = append(h.events, e)
			h.mu.Unlock()
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		now: time.Now,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/migrate/check", h.m.apiCheck)
	mux.HandleFunc("POST /v1/migrate", h.m.apiStart)
	mux.HandleFunc("GET /v1/migrate", h.m.apiView)
	mux.HandleFunc("POST /v1/migrate/cutover", h.m.apiCutover)
	mux.HandleFunc("POST /v1/migrate/cancel", h.m.apiCancel)
	h.srv = httptest.NewServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *harness) do(method, path, body string) (int, map[string]any, string) {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	return resp.StatusCode, v, string(b)
}

func (h *harness) view() MigrateView {
	h.t.Helper()
	_, _, raw := h.do("GET", "/v1/migrate", "")
	var v MigrateView
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		h.t.Fatal(err)
	}
	return v
}

// waitState polls the job until it reaches state.
func (h *harness) waitState(state string) MigrateView {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.m.mu.Lock()
		h.m.cacheAt = time.Time{}
		h.m.mu.Unlock()
		v := h.view()
		if v.Job != nil && v.Job.State == state {
			return v
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("job never reached %s: %+v", state, v.Job)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// noSecret fails if the password is anywhere a person or a log can see.
func (h *harness) noSecret(raws ...string) {
	h.t.Helper()
	for _, r := range raws {
		if strings.Contains(r, testPW) {
			h.t.Fatalf("the source password leaked: %s", r)
		}
	}
	h.mu.Lock()
	b, _ := json.Marshal(h.events)
	h.mu.Unlock()
	if strings.Contains(string(b), testPW) {
		h.t.Fatalf("the password is in the activity log: %s", b)
	}
	files, _ := filepath.Glob(filepath.Join(h.logDir, "*"))
	for _, f := range files {
		c, _ := os.ReadFile(f)
		if strings.Contains(string(c), testPW) {
			h.t.Fatalf("the password is in %s", f)
		}
	}
}

func startBody(mode string) string {
	b, _ := json.Marshal(map[string]any{"source": testSource, "mode": mode})
	return string(b)
}

func TestMigrateOnceDone(t *testing.T) {
	h := newHarness(t)
	code, v, raw := h.do("POST", "/v1/migrate", startBody("once"))
	if code != http.StatusAccepted || v["state"] != "running" || v["kind"] != "once" {
		t.Fatalf("start: %d %s", code, raw)
	}
	got := h.waitState("done")
	j := got.Job
	if j.Result == nil || j.Result.Tables != 4 || j.Result.AppStep != migrate.AppStep || len(j.Result.LeftOut) != 1 {
		t.Fatalf("result %+v", j.Result)
	}
	if j.Source != "db.example.com:5432, database shop" || j.Phase != migrate.PhaseCopyOut || j.TablesTotal != 4 {
		t.Fatalf("job %+v", j)
	}
	_, _, all := h.do("GET", "/v1/migrate", "")
	h.noSecret(all, raw)
	if !strings.Contains(strings.Join(j.Lines, "\n"), "connecting to db.example.com:5432, database shop") {
		t.Fatalf("lines %q", j.Lines)
	}
	if n := h.eng.held(); n != 0 {
		t.Fatalf("the lock is still held %d times after the job reads done", n)
	}
	kinds := []string{}
	for _, e := range h.events {
		kinds = append(kinds, e.Kind)
	}
	if strings.Join(kinds, ",") != "migrate_started,migrate_done" {
		t.Fatalf("events %v", kinds)
	}
}

func TestMigrateOneJobAndCancel(t *testing.T) {
	h := newHarness(t)
	h.eng.runGate = make(chan struct{})
	if code, _, raw := h.do("POST", "/v1/migrate", startBody("once")); code != http.StatusAccepted {
		t.Fatalf("start: %d %s", code, raw)
	}
	// A second start, or a cutover, while one runs: refused.
	code, v, _ := h.do("POST", "/v1/migrate", startBody("once"))
	if code != http.StatusConflict || v["code"] != "migrate_running" {
		t.Fatalf("second start: %d %v", code, v)
	}
	h.eng.live = &migrate.LiveView{Database: "app", State: "following", Here: true, Tables: 1, TablesCopied: 1}
	if code, v, _ := h.do("POST", "/v1/migrate/cutover", `{"app_stopped":true}`); code != http.StatusConflict || v["code"] != "migrate_running" {
		t.Fatalf("cutover while running: %d %v", code, v)
	}
	h.eng.live = nil
	// Cancel: the job stops and removes what it made, with the source
	// (a live copy's start may have made a publication there).
	code, v, raw := h.do("POST", "/v1/migrate/cancel", `{}`)
	if code != http.StatusAccepted || v["cancelling"] != true {
		t.Fatalf("cancel: %d %s", code, raw)
	}
	got := h.waitState("cancelled")
	if got.Job.LeftBehind != migrate.LeftNothing || len(h.eng.cleanups) != 1 || h.eng.cleanups[0].Source != testSource || !h.eng.cleanups[0].Locked {
		t.Fatalf("after cancel: %+v cleanups %d", got.Job, len(h.eng.cleanups))
	}
	// Free again.
	h.eng.runGate = nil
	if code, _, raw := h.do("POST", "/v1/migrate", startBody("once")); code != http.StatusAccepted {
		t.Fatalf("start after cancel: %d %s", code, raw)
	}
	h.waitState("done")
	_, _, all := h.do("GET", "/v1/migrate", "")
	h.noSecret(all)
}

func TestMigrateLiveCancelDuringFirstCopy(t *testing.T) {
	h := newHarness(t)
	h.eng.runGate = make(chan struct{})
	if code, _, raw := h.do("POST", "/v1/migrate", startBody("live")); code != http.StatusAccepted {
		t.Fatalf("start: %d %s", code, raw)
	}
	h.do("POST", "/v1/migrate/cancel", `{}`)
	got := h.waitState("cancelled")
	if got.Job.LeftBehind != migrate.LeftNothingLive || len(h.eng.cleanups) != 1 {
		t.Fatalf("%+v", got.Job)
	}
}

func TestMigrateRefusals(t *testing.T) {
	h := newHarness(t)
	// Bad password: the check's code, no job, nothing locked.
	h.eng.check = &migrate.CheckReport{Problem: &migrate.Problem{Code: "source_auth_failed", Message: "The old database refused the user name or password."}}
	code, v, raw := h.do("POST", "/v1/migrate", startBody("once"))
	if code != http.StatusBadRequest || v["code"] != "source_auth_failed" {
		t.Fatalf("bad password: %d %s", code, raw)
	}
	// A blocker: its code, all blockers in details.
	rep := okReport()
	rep.OK = false
	rep.Blockers = []migrate.Blocker{{Code: "source_too_new", Message: "newer"}, {Code: "extension_missing", Message: "x", Extension: "postgis"}}
	h.eng.check = rep
	code, v, _ = h.do("POST", "/v1/migrate", startBody("once"))
	if code != http.StatusBadRequest || v["code"] != "source_too_new" || len(v["details"].(map[string]any)["blockers"].([]any)) != 2 {
		t.Fatalf("blocker: %d %v", code, v)
	}
	// Live on a computer that is not the main node: where to go.
	rep = okReport()
	rep.Live = migrate.LiveCheck{MainNode: "node-b", Blockers: []migrate.Blocker{{Code: "live_not_main", Message: "…"}}}
	h.eng.check = rep
	code, v, _ = h.do("POST", "/v1/migrate", startBody("live"))
	if code != http.StatusConflict || v["code"] != "live_not_main" || v["details"].(map[string]any)["main_node"] != "node-b" ||
		v["error"] != migrate.NotMainLine("node-b") {
		t.Fatalf("live elsewhere: %d %v", code, v)
	}
	// Someone else holds the cluster's lock.
	h.eng.check = okReport()
	h.eng.lockBusy = "coyote migrate on node-b"
	code, v, _ = h.do("POST", "/v1/migrate", startBody("once"))
	if code != http.StatusConflict || v["code"] != "migrate_running" || v["details"].(map[string]any)["by"] != "coyote migrate on node-b" {
		t.Fatalf("busy: %d %v", code, v)
	}
	if b := h.view().Busy; b == nil || b.By != "coyote migrate on node-b" {
		t.Fatalf("busy in the view: %+v", b)
	}
	h.eng.lockBusy = ""
	// Strict body, mode, replace confirmation.
	for _, body := range []string{`{"source":"x","mode":"fast"}`, `{"source":"x","mode":"once","extra":1}`, `{"mode":"once"}`,
		`{"source":"x","mode":"once","replace":true,"confirm_database":"nope"}`} {
		if code, v, _ := h.do("POST", "/v1/migrate", body); code != http.StatusBadRequest || v["code"] != "bad_request" {
			t.Fatalf("%s: %d %v", body, code, v)
		}
	}
	// A witness.
	h.envErr = &httpErr{http.StatusConflict, "not_data_node", "This computer holds no data.", nil}
	if code, v, _ := h.do("GET", "/v1/migrate", ""); code != http.StatusConflict || v["code"] != "not_data_node" {
		t.Fatalf("witness: %d %v", code, v)
	}
	h.envErr = nil
	if h.view().Job != nil || h.eng.runs != 0 || h.eng.locked != 0 {
		t.Fatal("a refused start left a job, a run or the lock")
	}
}

func TestMigrateErrorsSayWhatToDo(t *testing.T) {
	h := newHarness(t)
	h.eng.runErr = fmt.Errorf("could not connect with password=%s: %w", testPW, migrate.ErrMainChanged)
	h.do("POST", "/v1/migrate", startBody("once"))
	got := h.waitState("failed")
	if got.Job.Error.Code != "main_changed" || got.Job.Error.Next != migrate.NextMainChanged || got.Job.LeftBehind != migrate.LeftNothing {
		t.Fatalf("%+v %+v", got.Job, got.Job.Error)
	}
	// The unfinished copy is cleared once the cluster has a main node (no
	// source: a one-time move made nothing there).
	if len(h.eng.cleanups) == 0 || h.eng.cleanups[0].Source != "" {
		t.Fatalf("cleanups %+v", h.eng.cleanups)
	}
	h.eng.runErr = fmt.Errorf("pg_dump said %s: %w", testSource, migrate.ErrNotSwitched)
	h.do("POST", "/v1/migrate", startBody("once"))
	got = h.waitState("failed")
	if got.Job.Error.Code != "not_matched" || got.Job.Error.Next != migrate.NextNotMatched {
		t.Fatalf("%+v", got.Job.Error)
	}
	h.eng.runErr = fmt.Errorf("something odd with %s", testSource)
	h.do("POST", "/v1/migrate", startBody("once"))
	got = h.waitState("failed")
	if got.Job.Error.Code != "failed" || strings.Contains(got.Job.Error.Message, testPW) || !strings.Contains(got.Job.Error.Message, "db.example.com") {
		t.Fatalf("%+v", got.Job.Error)
	}
	_, _, all := h.do("GET", "/v1/migrate", "")
	h.noSecret(all)
}

// A live start that loses its main node during the first copy is not a
// failure when the live copy carries on from the new main node.
func TestMigrateLiveSurvivesMainChange(t *testing.T) {
	h := newHarness(t)
	h.eng.runErr = migrate.ErrMainChanged
	h.eng.live = &migrate.LiveView{Database: "app", State: "copying", MainNode: "node-b"}
	h.do("POST", "/v1/migrate", startBody("live"))
	got := h.waitState("done")
	if !strings.Contains(got.Job.Note, "carries on from node-b") {
		t.Fatalf("%+v", got.Job)
	}
}

func TestMigrateCutover(t *testing.T) {
	h := newHarness(t)
	if code, v, _ := h.do("POST", "/v1/migrate/cutover", `{"app_stopped":false}`); code != http.StatusBadRequest || v["code"] != "bad_request" {
		t.Fatalf("not stopped: %d %v", code, v)
	}
	if code, v, _ := h.do("POST", "/v1/migrate/cutover", `{"app_stopped":true}`); code != http.StatusConflict || v["code"] != "no_live_copy" {
		t.Fatalf("no live copy: %d %v", code, v)
	}
	h.eng.live = &migrate.LiveView{Database: "app", State: "copying", Here: true, Tables: 6, TablesCopied: 2, MainNode: "node-a"}
	if code, v, _ := h.do("POST", "/v1/migrate/cutover", `{"app_stopped":true}`); code != http.StatusConflict || v["code"] != "live_copying" {
		t.Fatalf("copying: %d %v", code, v)
	}
	h.eng.live = &migrate.LiveView{Database: "app", State: "following", Here: false, Tables: 6, TablesCopied: 6, MainNode: "node-b"}
	if code, v, _ := h.do("POST", "/v1/migrate/cutover", `{"app_stopped":true}`); code != http.StatusConflict || v["code"] != "live_not_main" {
		t.Fatalf("elsewhere: %d %v", code, v)
	}
	h.eng.live = &migrate.LiveView{Database: "app", State: "following", Here: true, Tables: 6, TablesCopied: 6, MainNode: "node-a"}
	code, v, raw := h.do("POST", "/v1/migrate/cutover", `{"app_stopped":true}`)
	if code != http.StatusAccepted || v["kind"] != "cutover" {
		t.Fatalf("cutover: %d %s", code, raw)
	}
	got := h.waitState("done")
	if got.Job.Result == nil || got.Job.Result.Tables != 6 {
		t.Fatalf("%+v", got.Job)
	}
	h.eng.cutErr = migrate.ErrNotSwitched
	h.do("POST", "/v1/migrate/cutover", `{"app_stopped":true}`)
	got = h.waitState("failed")
	if got.Job.Error.Code != "not_matched" || got.Job.Error.Next != migrate.NextNotMatchedCut {
		t.Fatalf("%+v", got.Job.Error)
	}
}

func TestMigrateCancelNothingAndLive(t *testing.T) {
	h := newHarness(t)
	if code, v, _ := h.do("POST", "/v1/migrate/cancel", `{}`); code != http.StatusConflict || v["code"] != "nothing_to_cancel" {
		t.Fatalf("nothing: %d %v", code, v)
	}
	h.eng.live = &migrate.LiveView{Database: "app", State: "following", Here: false, MainNode: "node-b"}
	if code, v, _ := h.do("POST", "/v1/migrate/cancel", `{}`); code != http.StatusConflict || v["code"] != "live_not_main" {
		t.Fatalf("elsewhere: %d %v", code, v)
	}
	h.eng.live.Here = true
	code, v, raw := h.do("POST", "/v1/migrate/cancel", `{}`)
	if code != http.StatusAccepted || v["kind"] != "cancel" {
		t.Fatalf("cancel live: %d %s", code, raw)
	}
	got := h.waitState("done")
	if got.Job.LeftBehind != migrate.LeftNothingLive {
		t.Fatalf("%+v", got.Job)
	}
	// What the source still holds is said plainly.
	h.eng.cleanLeft = "Publication coyote_migrate_app could not be removed from the old database."
	h.do("POST", "/v1/migrate/cancel", `{}`)
	got = h.waitState("done")
	if got.Job.LeftBehind != h.eng.cleanLeft {
		t.Fatalf("%+v", got.Job)
	}
}

func TestJobLinesBounded(t *testing.T) {
	m := &migrateMgr{}
	j := &MigrateJob{Lines: []string{}}
	w := &jobLines{m: m, j: j, red: migrate.Redactor(testSource)}
	for i := range 1000 {
		fmt.Fprintf(w, "line %d %s\n", i, testPW)
	}
	if len(j.Lines) > maxJobLines || j.Lines[0] != "line 0 "+migrate.Hidden || !strings.HasSuffix(j.Lines[len(j.Lines)-1], "line 999 "+migrate.Hidden) {
		t.Fatalf("%d lines, first %q last %q", len(j.Lines), j.Lines[0], j.Lines[len(j.Lines)-1])
	}
}

// A failed look at the cluster is not kept for the next poll (the shared
// 2 s answer holds only good ones), and a closed tab does not cancel it.
func TestMigrateViewErrorNotCached(t *testing.T) {
	h := newHarness(t)
	h.eng.mu.Lock()
	h.eng.liveErr = context.Canceled
	h.eng.mu.Unlock()
	if v := h.view(); v.LiveError == "" {
		t.Fatalf("no live_error: %+v", v)
	}
	h.eng.mu.Lock()
	h.eng.liveErr = nil
	h.eng.live = &migrate.LiveView{Database: "app", State: "following", Here: true, MainNode: "node-a"}
	h.eng.mu.Unlock()
	v := h.view()
	if v.LiveError != "" || v.Live == nil || v.Live.State != "following" {
		t.Fatalf("the error was served again: %+v", v)
	}
	// The good answer is shared for 2 s.
	h.view()
	h.eng.mu.Lock()
	calls := h.eng.liveCalls
	h.eng.mu.Unlock()
	if calls != 2 {
		t.Fatalf("FindLive called %d times, want 2", calls)
	}
}

// A job that reads as ended has let go of the cluster lock: the next move
// starts at once, after every kind of end (done, failed, cancelled, a
// cutover, a cancel job).
func TestMigrateNextMoveRightAfterEnd(t *testing.T) {
	h := newHarness(t)
	start := func() {
		t.Helper()
		if code, _, raw := h.do("POST", "/v1/migrate", `{"source":"`+testSource+`","mode":"once"}`); code != http.StatusAccepted {
			t.Fatalf("start: %d %s", code, raw)
		}
	}
	ended := func(state string) {
		t.Helper()
		h.waitState(state)
		if n := h.eng.held(); n != 0 {
			t.Fatalf("job %s but the lock is held %d times", state, n)
		}
	}
	start()
	ended("done")
	start() // right after "done": no "another move is running"
	ended("done")

	h.eng.mu.Lock()
	h.eng.runErr = errors.New("boom")
	h.eng.mu.Unlock()
	start()
	ended("failed")
	h.eng.mu.Lock()
	h.eng.runErr = nil
	h.eng.runGate = make(chan struct{})
	h.eng.mu.Unlock()
	start()
	if code, _, raw := h.do("POST", "/v1/migrate/cancel", `{}`); code != http.StatusAccepted {
		t.Fatalf("cancel: %d %s", code, raw)
	}
	ended("cancelled")
	h.eng.mu.Lock()
	h.eng.runGate = nil
	h.eng.live = &migrate.LiveView{Database: "app", State: "following", Here: true, MainNode: "node-a", Tables: 2, TablesCopied: 2}
	h.eng.mu.Unlock()
	if code, _, raw := h.do("POST", "/v1/migrate/cutover", `{"app_stopped":true}`); code != http.StatusAccepted {
		t.Fatalf("cutover: %d %s", code, raw)
	}
	ended("done")
	if code, _, raw := h.do("POST", "/v1/migrate/cancel", `{}`); code != http.StatusAccepted {
		t.Fatalf("cancel of the live copy: %d %s", code, raw)
	}
	ended("done") // a cancel job ends done when everything was removed
	h.eng.mu.Lock()
	h.eng.live = nil
	h.eng.mu.Unlock()
	start()
	ended("done")
}
