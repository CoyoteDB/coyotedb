package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/migrate"
	"coyotedb.com/coyote/internal/pg"
)

// "Move a database in" from the dashboard (dashboard/API.md §13a, D72).
// The jobs run `internal/migrate` inside this agent exactly as `coyote
// migrate` runs it: staging database, compare before the switch, stop on a
// change of main node. One job at a time on this computer, and one move at
// a time on the cluster (migrate.Lock, held for the whole job).
//
// The source connection string holds a password. It lives in this
// process's memory for the job only: never in a log, the activity log, a
// job, an error message or a command line. Every line and message that
// leaves a job goes through migrate.Redactor first.

// MigrateJob is a move, a live copy's start, a cutover or a cancel run
// from this computer's control panel.
type MigrateJob struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"`  // once | live | cutover | cancel
	State       string         `json:"state"` // running | done | failed | cancelled
	Database    string         `json:"database"`
	Source      string         `json:"source,omitempty"`
	StartedAt   time.Time      `json:"started_at"`
	FinishedAt  *time.Time     `json:"finished_at,omitempty"`
	TookMS      int64          `json:"took_ms,omitempty"`
	Phase       string         `json:"phase,omitempty"`
	PhaseText   string         `json:"phase_text,omitempty"`
	TablesDone  int            `json:"tables_done,omitempty"`
	TablesTotal int            `json:"tables_total,omitempty"`
	BytesDone   int64          `json:"bytes_done,omitempty"`
	BytesTotal  int64          `json:"bytes_total,omitempty"`
	BehindBytes *int64         `json:"behind_bytes,omitempty"`
	Lines       []string       `json:"lines"`
	Error       *MigrateError  `json:"error,omitempty"`
	Result      *MigrateResult `json:"result,omitempty"`
	LeftBehind  string         `json:"left_behind,omitempty"`
	Note        string         `json:"note,omitempty"`
	Cancelling  bool           `json:"cancelling,omitempty"`
}

// MigrateError is why a job failed and what to do.
type MigrateError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Next    string `json:"next"`
}

// MigrateResult is what a finished move or cutover moved.
type MigrateResult struct {
	Database   string   `json:"database"`
	Tables     int      `json:"tables"`
	Rows       int64    `json:"rows"`
	Sequences  int      `json:"sequences"`
	NotCopied  []string `json:"not_copied"`
	LeftOut    []string `json:"left_out"`
	NotCarried []string `json:"not_carried"`
	Notes      []string `json:"notes"`
	AppStep    string   `json:"app_step"`
}

// MigrateView is GET /v1/migrate.
type MigrateView struct {
	Job       *MigrateJob       `json:"job"`
	Live      *migrate.LiveView `json:"live"`
	LiveError string            `json:"live_error,omitempty"`
	Busy      *MigrateBusy      `json:"busy,omitempty"`
	ThisNode  string            `json:"this_node"`
	MainNode  string            `json:"main_node"`
}

// MigrateBusy: someone else's move holds the cluster's lock.
type MigrateBusy struct {
	By string `json:"by"`
}

type migrateCheckReq struct {
	Source         string   `json:"source"`
	Database       string   `json:"database,omitempty"`
	SkipExtensions []string `json:"skip_extensions,omitempty"`
	Replace        bool     `json:"replace,omitempty"`
}

type migrateStartReq struct {
	Source          string   `json:"source"`
	Mode            string   `json:"mode"`
	Database        string   `json:"database,omitempty"`
	SkipExtensions  []string `json:"skip_extensions,omitempty"`
	Replace         bool     `json:"replace,omitempty"`
	ConfirmDatabase string   `json:"confirm_database,omitempty"`
}

type migrateCutoverReq struct {
	AppStopped      bool   `json:"app_stopped"`
	Database        string `json:"database,omitempty"`
	Replace         bool   `json:"replace,omitempty"`
	ConfirmDatabase string `json:"confirm_database,omitempty"`
}

type migrateCancelReq struct {
	Database string `json:"database,omitempty"`
}

// migrateEngine is internal/migrate; the unit tests put a scripted one in
// its place to drive the job manager.
type migrateEngine interface {
	Check(ctx context.Context, o migrate.Options) (*migrate.CheckReport, error)
	Run(ctx context.Context, o migrate.Options) (*migrate.Result, error)
	Cutover(ctx context.Context, o migrate.Options) (*migrate.Result, error)
	Cleanup(ctx context.Context, o migrate.Options) (string, error)
	FindLive(ctx context.Context, o migrate.Options) (*migrate.LiveView, error)
	Unfinished(ctx context.Context, o migrate.Options) (bool, error)
	Lock(ctx context.Context, t migrate.Target, who string) (func(), error)
	LockHolder(ctx context.Context, t migrate.Target) (string, error)
}

type realMigrate struct{}

func (realMigrate) Check(ctx context.Context, o migrate.Options) (*migrate.CheckReport, error) {
	return migrate.Check(ctx, o)
}
func (realMigrate) Run(ctx context.Context, o migrate.Options) (*migrate.Result, error) {
	return migrate.Run(ctx, o)
}
func (realMigrate) Cutover(ctx context.Context, o migrate.Options) (*migrate.Result, error) {
	return migrate.Cutover(ctx, o)
}
func (realMigrate) Cleanup(ctx context.Context, o migrate.Options) (string, error) {
	return migrate.Cleanup(ctx, o)
}
func (realMigrate) FindLive(ctx context.Context, o migrate.Options) (*migrate.LiveView, error) {
	return migrate.FindLive(ctx, o)
}
func (realMigrate) Unfinished(ctx context.Context, o migrate.Options) (bool, error) {
	return migrate.Unfinished(ctx, o)
}
func (realMigrate) Lock(ctx context.Context, t migrate.Target, who string) (func(), error) {
	return migrate.Lock(ctx, t, who)
}
func (realMigrate) LockHolder(ctx context.Context, t migrate.Target) (string, error) {
	return migrate.LockHolder(ctx, t)
}

// migrateEnv is what a job needs from this agent.
type migrateEnv struct {
	Target   migrate.Target
	Install  pg.Install
	LogDir   string
	ThisNode string
	MainNode string
}

// httpErr is a refusal written as the API's error shape.
type httpErr struct {
	status  int
	code    string
	msg     string
	details map[string]any
}

func (e *httpErr) write(w http.ResponseWriter) { writeErr(w, e.status, e.code, e.msg, e.details) }

// migrateMgr runs the jobs. It lives as long as the routes (one agent).
type migrateMgr struct {
	eng    migrateEngine
	env    func() (migrateEnv, *httpErr)
	jobCtx func() context.Context // nil until the agent's jobs may run
	event  func(Event)
	log    *slog.Logger
	now    func() time.Time

	mu        sync.Mutex
	job       *MigrateJob
	cancel    context.CancelFunc
	cancelReq bool
	reserved  bool   // a job runs, or a request is starting one
	release   func() // the running job's hold on the cluster's move lock
	cacheAt   time.Time
	cacheView MigrateView
}

func (d *dashServer) migrateRoutes(mux *http.ServeMux, p string) {
	a := d.a
	m := &migrateMgr{
		eng:    realMigrate{},
		env:    a.migrateEnv,
		jobCtx: a.jobContext,
		event:  func(e Event) { d.events.add(e) },
		log:    a.log.With("component", "migrate"),
		now:    time.Now,
	}
	member := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if a.cn == nil {
				writeErr(w, http.StatusConflict, "not_set_up", "this computer is not set up yet", nil)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST "+p+"/migrate/check", member(m.apiCheck))
	mux.HandleFunc("POST "+p+"/migrate", member(m.apiStart))
	mux.HandleFunc("GET "+p+"/migrate", member(m.apiView))
	mux.HandleFunc("POST "+p+"/migrate/cutover", member(m.apiCutover))
	mux.HandleFunc("POST "+p+"/migrate/cancel", member(m.apiCancel))
}

// migrateEnv builds the cluster side of a move on this computer, the same
// way `coyote migrate` does from the agent's answers.
func (a *Agent) migrateEnv() (migrateEnv, *httpErr) {
	st := a.cn.State()
	if a.role != cluster.RoleData {
		var data []string
		for _, mb := range st.Members {
			if mb.Role == cluster.RoleData {
				data = append(data, mb.Name)
			}
		}
		where := "one of the database computers"
		if len(data) > 0 {
			where += " (" + strings.Join(data, ", ") + ")"
		}
		return migrateEnv{}, &httpErr{http.StatusConflict, "not_data_node", "This computer holds no data, so it cannot move a database in. Open the control panel on " + where + ".", nil}
	}
	if a.inst.Root == "" {
		return migrateEnv{}, &httpErr{http.StatusConflict, "not_ready", "PostgreSQL is not installed on this computer yet. Try again in a minute.", nil}
	}
	ci := a.connInfo()
	if ci.Pending {
		return migrateEnv{}, &httpErr{http.StatusConflict, "not_ready", "CoyoteDB is not ready yet: " + ci.Note + ". Try again in a minute.", nil}
	}
	env := migrateEnv{Install: a.inst, LogDir: a.node.LogDir(), ThisNode: a.name}
	if mb, ok := st.Members[st.PrimaryID]; ok {
		env.MainNode = mb.Name
	}
	env.Target = migrate.Target{
		AppURL: ci.URL, Password: ci.Password, Database: pg.AppDatabase,
		Main: func(context.Context) (migrate.MainNode, error) {
			st := a.cn.State()
			mb, ok := st.Members[st.PrimaryID]
			if st.PrimaryID == "" || !ok {
				return migrate.MainNode{}, errors.New("no computer is the main one right now")
			}
			return migrate.MainNode{Name: mb.Name, Epoch: st.Epoch}, nil
		},
		// The administrator logs in only on this computer's own Postgres,
		// and is used only while it is the main node (rule 11).
		Admin: func(ctx context.Context, db string) (*pgx.Conn, error) {
			conn, err := a.node.ConnectDB(ctx, db)
			if err != nil {
				return nil, nil
			}
			var standby bool
			if err := conn.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&standby); err != nil || standby {
				_ = conn.Close(context.WithoutCancel(ctx))
				return nil, nil
			}
			return conn, nil
		},
	}
	return env, nil
}

// options is the request's move on this computer.
func (env migrateEnv) options(source, db string, skip []string, replace bool) migrate.Options {
	t := env.Target
	t.Database = cmp.Or(db, pg.AppDatabase)
	return migrate.Options{Source: source, Target: t, Install: env.Install, SkipExtensions: skip,
		Replace: replace, Dashboard: true, Who: "the control panel on " + env.ThisNode}
}

// ---- reserving the one job ----

func (m *migrateMgr) reserve() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reserved {
		return false
	}
	m.reserved = true
	return true
}

func (m *migrateMgr) unreserve() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
	m.reserved, m.cancel, m.cacheAt = false, nil, time.Time{}
}

var errJobHere = &httpErr{http.StatusConflict, "migrate_running", "A move is already running from this computer's control panel. Wait for it to finish, or cancel it.",
	map[string]any{"by": "this computer's control panel"}}

// lock takes the cluster's move lock, or says who holds it.
func (m *migrateMgr) lock(ctx context.Context, env migrateEnv, who string) (func(), *httpErr) {
	release, err := m.eng.Lock(ctx, env.Target, who)
	if err == nil {
		return release, nil
	}
	var be *migrate.BusyError
	if errors.As(err, &be) {
		by := cmp.Or(be.By, "another move")
		return nil, &httpErr{http.StatusConflict, "migrate_running", "Another move into CoyoteDB is running (" + by + "). Wait for it to finish, then try again.", map[string]any{"by": by}}
	}
	return nil, clusterUnreachable(err)
}

func clusterUnreachable(err error) *httpErr {
	return &httpErr{http.StatusConflict, "not_ready", "Cannot reach the database right now (" + err.Error() + "). Wait until the Overview shows a healthy main computer, then try again.", nil}
}

// newJob registers a running job (the caller reserved the slot).
func (m *migrateMgr) newJob(ctx context.Context, kind, db, source string) (*MigrateJob, context.Context) {
	now := m.now().UTC()
	j := &MigrateJob{ID: now.Format("20060102T150405Z"), Kind: kind, State: "running", Database: db,
		Source: migrate.Describe(source), StartedAt: now.Truncate(time.Second), Lines: []string{}}
	jctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.job, m.cancel, m.cancelReq, m.cacheAt = j, cancel, false, time.Time{}
	m.mu.Unlock()
	return j, jctx
}

func (m *migrateMgr) update(j *MigrateJob, f func(*MigrateJob)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(j)
}

func (m *migrateMgr) snapshot(j *MigrateJob) *MigrateJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	return j.copy()
}

func (j *MigrateJob) copy() *MigrateJob {
	if j == nil {
		return nil
	}
	c := *j
	c.Lines = append([]string{}, j.Lines...)
	if j.Error != nil {
		e := *j.Error
		c.Error = &e
	}
	if j.Result != nil {
		r := *j.Result
		c.Result = &r
	}
	if j.BehindBytes != nil {
		b := *j.BehindBytes
		c.BehindBytes = &b
	}
	return &c
}

// maxJobLines keeps a job's progress lines bounded.
const maxJobLines = 400

// jobLines is the job's Out: whole lines, scrubbed of the password.
type jobLines struct {
	m   *migrateMgr
	j   *MigrateJob
	red func(string) string
	mu  sync.Mutex
	buf []byte
}

func (w *jobLines) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := strings.IndexByte(string(w.buf), '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.buf = w.buf[i+1:]
		if strings.TrimSpace(line) == "" {
			continue
		}
		line = w.red(line)
		w.m.update(w.j, func(j *MigrateJob) {
			j.Lines = append(j.Lines, line)
			if len(j.Lines) > maxJobLines {
				j.Lines = append([]string{j.Lines[0], "…"}, j.Lines[len(j.Lines)-maxJobLines+2:]...)
			}
		})
	}
	return len(p), nil
}

// prepare fills in what every job's run needs: its lines, its log file,
// progress, the lock already held. close flushes and closes the log.
func (m *migrateMgr) prepare(j *MigrateJob, o *migrate.Options, logDir string) (close func()) {
	red := migrate.Redactor(o.Source)
	o.Out = &jobLines{m: m, j: j, red: red}
	o.Locked = true
	o.Progress = func(p migrate.Progress) {
		m.update(j, func(j *MigrateJob) {
			if p.Phase != j.Phase {
				j.Phase, j.PhaseText = p.Phase, migrate.PhaseText(p.Phase)
				j.TablesDone, j.TablesTotal, j.BytesDone, j.BytesTotal, j.BehindBytes = 0, 0, 0, 0, nil
			}
			if p.TablesTotal > 0 {
				j.TablesDone, j.TablesTotal = p.TablesDone, p.TablesTotal
			}
			if p.BytesTotal > 0 {
				j.BytesDone, j.BytesTotal = p.BytesDone, p.BytesTotal
			}
			if p.BehindBytes != nil {
				b := *p.BehindBytes
				j.BehindBytes = &b
			}
		})
	}
	closeFn := func() {}
	if logDir != "" && os.MkdirAll(logDir, 0o700) == nil {
		path := filepath.Join(logDir, "migrate-"+m.now().Format("20060102-150405")+"-dashboard.log")
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			rw := migrate.NewRedactWriter(f, red)
			o.Log = rw
			closeFn = func() { _ = rw.Close(); _ = f.Close() }
		}
	}
	return closeFn
}

// hold keeps the job's cluster lock until letGo.
func (m *migrateMgr) hold(release func()) {
	m.mu.Lock()
	m.release = release
	m.mu.Unlock()
}

// letGo releases the cluster's move lock (once; later calls do nothing).
func (m *migrateMgr) letGo() {
	m.mu.Lock()
	release := m.release
	m.release = nil
	m.mu.Unlock()
	if release != nil {
		release()
	}
}

// finish ends a job: the cluster's move lock is released first, so a job
// that reads as ended never still blocks the next move; then state and
// time, and the slot is free again.
func (m *migrateMgr) finish(j *MigrateJob, f func(*MigrateJob)) {
	m.letGo()
	m.update(j, func(j *MigrateJob) {
		f(j)
		now := m.now().UTC()
		j.FinishedAt = &now
		j.TookMS = now.Sub(j.StartedAt).Milliseconds()
		j.Cancelling = false
	})
	m.unreserve()
}

func (m *migrateMgr) cancelRequested() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cancelReq
}

// ---- handlers ----

func (m *migrateMgr) apiCheck(w http.ResponseWriter, r *http.Request) {
	var req migrateCheckReq
	if err := control.ReadJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	if strings.TrimSpace(req.Source) == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "Paste the connection string of the database to move.", nil)
		return
	}
	env, herr := m.env()
	if herr != nil {
		herr.write(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	o := env.options(req.Source, req.Database, req.SkipExtensions, req.Replace)
	rep, err := m.eng.Check(ctx, o)
	if err != nil {
		clusterUnreachable(errors.New(migrate.Redactor(req.Source)(err.Error()))).write(w)
		return
	}
	scrubReport(rep, migrate.Redactor(req.Source))
	control.WriteJSON(w, http.StatusOK, rep)
}

// scrubReport passes every sentence of a check through red (a source error
// may quote parts of the connection string).
func scrubReport(rep *migrate.CheckReport, red func(string) string) {
	if rep.Problem != nil {
		rep.Problem.Message = red(rep.Problem.Message)
	}
	for _, xs := range [][]string{rep.LeftOut, rep.Notes, rep.NotCarried, rep.Live.Notes} {
		for i := range xs {
			xs[i] = red(xs[i])
		}
	}
	for i := range rep.Summary {
		rep.Summary[i].Text = red(rep.Summary[i].Text)
	}
	for _, bs := range [][]migrate.Blocker{rep.Blockers, rep.Live.Blockers} {
		for i := range bs {
			bs[i].Message = red(bs[i].Message)
		}
	}
	rep.Source.Describe = red(rep.Source.Describe)
}

func (m *migrateMgr) apiStart(w http.ResponseWriter, r *http.Request) {
	var req migrateStartReq
	if err := control.ReadJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	switch {
	case req.Mode != "once" && req.Mode != "live":
		writeErr(w, http.StatusBadRequest, "bad_request", `Choose the mode: "once" (copy once) or "live" (keep in sync).`, nil)
		return
	case strings.TrimSpace(req.Source) == "":
		writeErr(w, http.StatusBadRequest, "bad_request", "Paste the connection string of the database to move.", nil)
		return
	}
	db := cmp.Or(req.Database, pg.AppDatabase)
	if req.Replace && req.ConfirmDatabase != db {
		writeErr(w, http.StatusBadRequest, "bad_request", "Type the database's name ("+db+") to confirm that its contents are replaced.", nil)
		return
	}
	env, herr := m.env()
	if herr != nil {
		herr.write(w)
		return
	}
	jctx := m.jobCtx()
	if jctx == nil {
		writeErr(w, http.StatusConflict, "not_ready", "This computer is still starting. Try again in a minute.", nil)
		return
	}
	if !m.reserve() {
		errJobHere.write(w)
		return
	}
	started := false
	defer func() {
		if !started {
			m.unreserve()
		}
	}()
	red := migrate.Redactor(req.Source)
	o := env.options(req.Source, db, req.SkipExtensions, req.Replace)
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	rep, err := m.eng.Check(ctx, o)
	if err != nil {
		clusterUnreachable(errors.New(red(err.Error()))).write(w)
		return
	}
	scrubReport(rep, red)
	if herr := startRefusal(req.Mode, rep); herr != nil {
		herr.write(w)
		return
	}
	release, herr := m.lock(ctx, env, o.Who)
	if herr != nil {
		herr.write(w)
		return
	}
	j, runCtx := m.newJob(jctx, req.Mode, db, req.Source)
	started = true
	o.Live = req.Mode == "live"
	o.Confirm = func(_, answer string) bool { return req.Replace && answer == db && req.ConfirmDatabase == db }
	m.hold(release)
	go m.runStart(runCtx, j, o, rep, env)
	control.WriteJSON(w, http.StatusAccepted, m.snapshot(j))
}

// startRefusal turns a check that does not let the move start into the
// answer of POST /v1/migrate (nil: it may start).
func startRefusal(mode string, rep *migrate.CheckReport) *httpErr {
	if rep.Problem != nil {
		return &httpErr{http.StatusBadRequest, rep.Problem.Code, rep.Problem.Message, nil}
	}
	if !rep.OK {
		return &httpErr{http.StatusBadRequest, rep.Blockers[0].Code, rep.Blockers[0].Message, map[string]any{"blockers": rep.Blockers}}
	}
	if mode == "live" && !rep.Live.Possible {
		for _, b := range rep.Live.Blockers {
			if b.Code == "live_not_main" {
				return &httpErr{http.StatusConflict, "live_not_main", migrate.NotMainLine(rep.Live.MainNode), map[string]any{"main_node": rep.Live.MainNode}}
			}
		}
		return &httpErr{http.StatusBadRequest, rep.Live.Blockers[0].Code, rep.Live.Blockers[0].Message, map[string]any{"blockers": rep.Live.Blockers}}
	}
	return nil
}

// runStart runs a one-time move or a live copy's start.
func (m *migrateMgr) runStart(ctx context.Context, j *MigrateJob, o migrate.Options, rep *migrate.CheckReport, env migrateEnv) {
	defer m.letGo() // finish released it already; this covers an early return
	closeLog := m.prepare(j, &o, env.LogDir)
	defer closeLog()
	red := migrate.Redactor(o.Source)
	db, src := o.Target.Database, migrate.Describe(o.Source)
	kind := "A one-time move"
	if o.Live {
		kind = "A live copy"
	}
	m.log.Info("migrate: started", "kind", j.Kind, "source", src, "database", db)
	m.event(Event{Kind: "migrate_started", Severity: "info", Node: env.ThisNode,
		Message: fmt.Sprintf("%s of %s into database %s started from the control panel on %s.", kind, src, db, env.ThisNode)})
	res, err := m.eng.Run(ctx, o)
	switch {
	case m.cancelRequested() && (err != nil || o.Live):
		// (A one-time move that finished is done, even if Cancel came
		// at the last moment: the copy is already switched in.)
		m.cleanupAfter(j, o, "migrate_cancelled", env)
	case err == nil && o.Live:
		m.finish(j, func(j *MigrateJob) { j.State = "done" })
		m.log.Info("migrate: live copy running", "database", db)
		m.event(Event{Kind: "live_copy_started", Severity: "good", Node: env.ThisNode,
			Message: fmt.Sprintf("A live copy of %s into database %s is running; every change reaches CoyoteDB until the switch.", src, db)})
	case err == nil:
		r := &MigrateResult{Database: db, NotCopied: []string{}, LeftOut: rep.LeftOut, NotCarried: rep.NotCarried, Notes: rep.Notes, AppStep: migrate.AppStep}
		if res != nil {
			r.Tables, r.Rows, r.Sequences = res.Tables, res.Rows, res.Sequences
			for _, s := range res.NotCopied {
				r.NotCopied = append(r.NotCopied, red(s))
			}
		}
		m.finish(j, func(j *MigrateJob) { j.State, j.Result = "done", r })
		m.log.Info("migrate: done", "database", db, "tables", r.Tables)
		m.event(Event{Kind: "migrate_done", Severity: "good", Node: env.ThisNode,
			Message: fmt.Sprintf("Database %s now holds the copy of %s (%d tables).", db, src, r.Tables)})
	default:
		if o.Live {
			// The main node may have changed while the first copy ran: the
			// live copy then carries on from the new main node by itself.
			lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			lv, lerr := m.eng.FindLive(lctx, o)
			cancel()
			if lerr == nil && lv != nil && lv.Database == db {
				note := "The main computer changed while the first copy ran. The live copy carries on from " + lv.MainNode + " by itself; it can take up to a minute to reconnect."
				if lv.MainNode == env.ThisNode {
					note = "This page lost sight of the first copy (" + red(err.Error()) + "); the live copy runs on."
				}
				m.finish(j, func(j *MigrateJob) { j.State, j.Note = "done", note })
				m.log.Info("migrate: live copy running after an interruption", "database", db, "main", lv.MainNode)
				return
			}
		}
		me := jobError(j.Kind, db, err, red)
		left := migrate.LeftNothing
		if errors.Is(err, migrate.ErrMainChanged) {
			// The unfinished copy is still under its staging name: remove
			// it once the cluster has a main node again.
			left = m.cleanupLater(ctx, o)
		}
		m.finish(j, func(j *MigrateJob) { j.State, j.Error, j.LeftBehind = "failed", me, left })
		m.log.Warn("migrate: failed", "database", db, "code", me.Code, "err", red(err.Error()))
		m.event(Event{Kind: "migrate_failed", Severity: "warning", Node: env.ThisNode,
			Message: fmt.Sprintf("Moving %s into database %s stopped: %s", src, db, me.Message)})
	}
}

// cleanupAfter removes what a cancelled job made and records the outcome.
func (m *migrateMgr) cleanupAfter(j *MigrateJob, o migrate.Options, kind string, env migrateEnv) {
	m.update(j, func(j *MigrateJob) {
		j.Phase, j.PhaseText = migrate.PhaseCleanup, migrate.PhaseText(migrate.PhaseCleanup)
		j.TablesDone, j.TablesTotal, j.BytesDone, j.BytesTotal, j.BehindBytes = 0, 0, 0, 0, nil
	})
	base := context.Background()
	if c := m.jobCtx(); c != nil {
		base = c
	}
	ctx, cancel := context.WithTimeout(base, 3*time.Minute)
	defer cancel()
	red := migrate.Redactor(o.Source)
	o.Progress = nil
	left, err := m.eng.Cleanup(ctx, o)
	db, src := o.Target.Database, migrate.Describe(o.Source)
	switch {
	case err != nil:
		lb := "The cancel could not finish: " + red(err.Error()) + ". Press Cancel again to finish removing it."
		if errors.Is(err, migrate.ErrNotMain) {
			lb = "The main computer changed while cancelling. " + migrate.NotMainLine(env.MainNode)
		}
		m.finish(j, func(j *MigrateJob) { j.State, j.LeftBehind = "cancelled", lb })
	case left != "":
		m.finish(j, func(j *MigrateJob) { j.State, j.LeftBehind = "cancelled", red(left) })
	default:
		lb := migrate.LeftNothing
		if o.Live || j.Kind == "cutover" {
			lb = migrate.LeftNothingLive
		}
		m.finish(j, func(j *MigrateJob) { j.State, j.LeftBehind = "cancelled", lb })
	}
	m.log.Info("migrate: cancelled", "database", db)
	m.event(Event{Kind: kind, Severity: "info", Node: env.ThisNode,
		Message: fmt.Sprintf("Moving %s into database %s was cancelled; what it made was removed.", src, db)})
}

// cleanupLater removes the staging database a move left when the main
// node changed, once the cluster has a main node again (up to 90 s).
func (m *migrateMgr) cleanupLater(ctx context.Context, o migrate.Options) string {
	base := context.WithoutCancel(ctx)
	deadline := m.now().Add(90 * time.Second)
	o.Source = "" // nothing was made on the source by a one-time move
	o.Progress, o.Out = nil, io.Discard
	for {
		cctx, cancel := context.WithTimeout(base, 30*time.Second)
		left, err := m.eng.Cleanup(cctx, o)
		cancel()
		if err == nil && left == "" {
			return migrate.LeftNothing
		}
		if m.now().After(deadline) {
			return "The unfinished copy (" + o.Target.Database + "__migrating) may still be in CoyoteDB; it is removed when you start the move again. The old database was not changed."
		}
		select {
		case <-time.After(3 * time.Second):
		case <-m.done():
			return "The unfinished copy (" + o.Target.Database + "__migrating) may still be in CoyoteDB; it is removed when you start the move again."
		}
	}
}

// done ends with the agent.
func (m *migrateMgr) done() <-chan struct{} {
	if c := m.jobCtx(); c != nil {
		return c.Done()
	}
	return nil
}

// jobError says why a job stopped and what to do next.
func jobError(kind, db string, err error, red func(string) string) *MigrateError {
	msg := red(upperFirst(err.Error()))
	switch {
	case errors.Is(err, migrate.ErrMainChanged):
		return &MigrateError{"main_changed", "The main computer changed (or was lost) during the copy. Nothing was switched in: database " + db + " is unchanged.", migrate.NextMainChanged}
	case errors.Is(err, migrate.ErrNotSwitched) && kind == "cutover":
		return &MigrateError{"not_matched", "The copy does not match the old database yet (see Details). Nothing was switched in.", migrate.NextNotMatchedCut}
	case errors.Is(err, migrate.ErrNotSwitched):
		return &MigrateError{"not_matched", "The copy did not match the old database, or some parts could not be created (see Details). Nothing was switched in: database " + db + " is unchanged.", migrate.NextNotMatched}
	case errors.Is(err, migrate.ErrBlocked) && kind == "cutover":
		return &MigrateError{"target_not_empty", "Database " + db + " in CoyoteDB is not empty, so the copy was not switched in.", "Choose “Replace what is there” and type the database's name, then switch again."}
	case errors.Is(err, migrate.ErrBlocked):
		return &MigrateError{"blocked", "Something changed since the check that stops the move (see Details). Nothing was copied.", "Check again, then start the move."}
	case errors.Is(err, migrate.ErrNotMain):
		return &MigrateError{"live_not_main", "This computer is no longer the main computer.", "A live copy is switched on the main computer: open its control panel."}
	case strings.Contains(err.Error(), "did not catch up"):
		return &MigrateError{"not_caught_up", msg, migrate.NextNotCaughtUp}
	}
	return &MigrateError{"failed", msg, migrate.NextRetry}
}

func (m *migrateMgr) apiView(w http.ResponseWriter, r *http.Request) {
	env, herr := m.env()
	if herr != nil {
		herr.write(w)
		return
	}
	m.mu.Lock()
	v := MigrateView{Job: m.job.copy(), ThisNode: env.ThisNode, MainNode: env.MainNode}
	fresh := !m.cacheAt.IsZero() && m.now().Sub(m.cacheAt) < 2*time.Second
	cached := m.cacheView
	running := m.reserved
	m.mu.Unlock()
	if fresh {
		v.Live, v.LiveError, v.Busy = cached.Live, cached.LiveError, cached.Busy
	} else {
		// Not cancelled with this request: its answer is shared with the
		// other open pages for 2 s (a tab that closes must not leave them
		// an error).
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
		o := env.options("", "", nil, false)
		lv, err := m.eng.FindLive(ctx, o)
		if err != nil {
			v.LiveError = "Cannot look at the database right now (" + err.Error() + ")."
		}
		v.Live = lv
		if !running {
			if by, err := m.eng.LockHolder(ctx, env.Target); err == nil && by != "" {
				v.Busy = &MigrateBusy{By: by}
			}
		}
		cancel()
		m.mu.Lock()
		if m.reserved == running && v.LiveError == "" { // an error is looked at again on the next poll
			m.cacheAt, m.cacheView = m.now(), v
		}
		m.mu.Unlock()
	}
	if running {
		v.Busy = nil
	}
	control.WriteJSON(w, http.StatusOK, v)
}

func (m *migrateMgr) apiCutover(w http.ResponseWriter, r *http.Request) {
	var req migrateCutoverReq
	if err := control.ReadJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	if !req.AppStopped {
		writeErr(w, http.StatusBadRequest, "bad_request", "Stop your app first (and its workers and cron jobs), then tick “My app is stopped”.", nil)
		return
	}
	env, herr := m.env()
	if herr != nil {
		herr.write(w)
		return
	}
	jctx := m.jobCtx()
	if jctx == nil {
		writeErr(w, http.StatusConflict, "not_ready", "This computer is still starting. Try again in a minute.", nil)
		return
	}
	if !m.reserve() {
		errJobHere.write(w)
		return
	}
	started := false
	defer func() {
		if !started {
			m.unreserve()
		}
	}()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	o := env.options("", req.Database, nil, req.Replace)
	lv, err := m.eng.FindLive(ctx, o)
	switch {
	case err != nil:
		clusterUnreachable(err).write(w)
		return
	case lv == nil || (req.Database != "" && lv.Database != req.Database):
		writeErr(w, http.StatusConflict, "no_live_copy", "No live copy is running, so there is nothing to switch.", nil)
		return
	case !lv.Here:
		writeErr(w, http.StatusConflict, "live_not_main", migrate.NotMainLine(lv.MainNode), map[string]any{"main_node": lv.MainNode})
		return
	case lv.State == "copying":
		writeErr(w, http.StatusConflict, "live_copying", fmt.Sprintf("The first copy is not finished yet (%d of %d tables). Switch once every table is copied.", lv.TablesCopied, lv.Tables), nil)
		return
	case lv.State == "cancel_pending":
		writeErr(w, http.StatusConflict, "no_live_copy", lv.Message, nil)
		return
	}
	db := lv.Database
	if req.Replace && req.ConfirmDatabase != db {
		writeErr(w, http.StatusBadRequest, "bad_request", "Type the database's name ("+db+") to confirm that its contents are replaced.", nil)
		return
	}
	o.Target.Database = db
	release, herr := m.lock(ctx, env, o.Who)
	if herr != nil {
		herr.write(w)
		return
	}
	j, runCtx := m.newJob(jctx, "cutover", db, "")
	m.update(j, func(j *MigrateJob) { j.Source = lv.Source })
	started = true
	o.Confirm = func(_, answer string) bool {
		return answer == "yes" || (req.Replace && answer == db && req.ConfirmDatabase == db)
	}
	m.hold(release)
	go m.runCutover(runCtx, j, o, env)
	control.WriteJSON(w, http.StatusAccepted, m.snapshot(j))
}

func (m *migrateMgr) runCutover(ctx context.Context, j *MigrateJob, o migrate.Options, env migrateEnv) {
	defer m.letGo() // finish released it already; this covers an early return
	closeLog := m.prepare(j, &o, env.LogDir)
	defer closeLog()
	red := migrate.Redactor("")
	db := o.Target.Database
	m.log.Info("migrate: cutover started", "database", db)
	res, err := m.eng.Cutover(ctx, o)
	switch {
	case m.cancelRequested() && err != nil:
		m.cleanupAfter(j, o, "migrate_cancelled", env)
	case err == nil:
		r := &MigrateResult{Database: db, NotCopied: []string{}, LeftOut: []string{}, NotCarried: []string{migrate.NotCarried}, Notes: []string{}, AppStep: migrate.AppStep}
		if res != nil {
			r.Tables, r.Rows, r.Sequences = res.Tables, res.Rows, res.Sequences
		}
		m.finish(j, func(j *MigrateJob) { j.State, j.Result = "done", r })
		m.log.Info("migrate: cutover done", "database", db)
		m.event(Event{Kind: "live_copy_switched", Severity: "good", Node: env.ThisNode,
			Message: fmt.Sprintf("The live copy was switched in: database %s now holds the moved data (%d tables).", db, r.Tables)})
	default:
		me := jobError("cutover", db, err, red)
		m.finish(j, func(j *MigrateJob) { j.State, j.Error = "failed", me })
		m.log.Warn("migrate: cutover failed", "database", db, "code", me.Code, "err", err)
		m.event(Event{Kind: "migrate_failed", Severity: "warning", Node: env.ThisNode,
			Message: fmt.Sprintf("Switching to the live copy in database %s stopped: %s", db, me.Message)})
	}
}

func (m *migrateMgr) apiCancel(w http.ResponseWriter, r *http.Request) {
	var req migrateCancelReq
	if err := control.ReadJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	env, herr := m.env()
	if herr != nil {
		herr.write(w)
		return
	}
	// A job running here: stop it; it removes what it made.
	m.mu.Lock()
	if j := m.job; j != nil && j.State == "running" && m.cancel != nil {
		if j.Kind == "cancel" {
			c := j.copy()
			m.mu.Unlock()
			control.WriteJSON(w, http.StatusAccepted, c)
			return
		}
		m.cancelReq = true
		j.Cancelling = true
		m.cancel()
		c := j.copy()
		m.mu.Unlock()
		m.log.Info("migrate: cancel asked", "database", j.Database)
		control.WriteJSON(w, http.StatusAccepted, c)
		return
	}
	m.mu.Unlock()
	jctx := m.jobCtx()
	if jctx == nil {
		writeErr(w, http.StatusConflict, "not_ready", "This computer is still starting. Try again in a minute.", nil)
		return
	}
	if !m.reserve() {
		errJobHere.write(w)
		return
	}
	started := false
	defer func() {
		if !started {
			m.unreserve()
		}
	}()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	o := env.options("", req.Database, nil, false)
	lv, err := m.eng.FindLive(ctx, o)
	if err != nil {
		clusterUnreachable(err).write(w)
		return
	}
	live := false
	switch {
	case lv != nil && (req.Database == "" || lv.Database == req.Database):
		if !lv.Here {
			writeErr(w, http.StatusConflict, "live_not_main", migrate.NotMainLine(lv.MainNode), map[string]any{"main_node": lv.MainNode})
			return
		}
		o.Target.Database, live = lv.Database, true
	default:
		left, err := m.eng.Unfinished(ctx, o)
		if err != nil {
			clusterUnreachable(err).write(w)
			return
		}
		if !left {
			writeErr(w, http.StatusConflict, "nothing_to_cancel", "There is no move to cancel: nothing is running and nothing was left behind.", nil)
			return
		}
	}
	release, herr := m.lock(ctx, env, o.Who)
	if herr != nil {
		herr.write(w)
		return
	}
	j, runCtx := m.newJob(jctx, "cancel", o.Target.Database, "")
	if lv != nil {
		m.update(j, func(j *MigrateJob) { j.Source = lv.Source })
	}
	started = true
	m.hold(release)
	go func() {
		defer m.letGo() // finish released it already; this covers an early return
		closeLog := m.prepare(j, &o, env.LogDir)
		defer closeLog()
		left, err := m.eng.Cleanup(runCtx, o)
		db := o.Target.Database
		switch {
		case err != nil:
			lb := "The cancel could not finish: " + err.Error() + ". Press Cancel again."
			if errors.Is(err, migrate.ErrNotMain) {
				lb = migrate.NotMainLine(env.MainNode)
			}
			m.finish(j, func(j *MigrateJob) {
				j.State, j.LeftBehind = "failed", lb
				j.Error = &MigrateError{"failed", lb, "Press Cancel again."}
			})
		default:
			lb := migrate.LeftNothing
			if live {
				lb = migrate.LeftNothingLive
			}
			if left != "" {
				lb = left
			}
			m.finish(j, func(j *MigrateJob) { j.State, j.LeftBehind = "done", lb })
			m.event(Event{Kind: "migrate_cancelled", Severity: "info", Node: env.ThisNode,
				Message: fmt.Sprintf("The move into database %s was cancelled; what it made was removed.", db)})
		}
	}()
	control.WriteJSON(w, http.StatusAccepted, m.snapshot(j))
}
