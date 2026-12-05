package migrate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Check is the dashboard's look before a move (D72, dashboard/API.md
// §13a): the same preflight as Run, for a one-time move and for a live
// copy at once, as data. It writes nothing anywhere. A source that cannot
// be read comes back as Problem, not as an error; the error is for the
// cluster side (no main node, the client port not answering).
func Check(ctx context.Context, o Options) (*CheckReport, error) {
	if o.Target.Database == "" {
		o.Target.Database = "app"
	}
	o.Dashboard = true
	r := &CheckReport{}
	p, err := parseConnString(o.Source)
	if err != nil {
		r.Problem = &Problem{Code: "source_bad_string", Message: badStringText}
		return r, nil
	}
	c, err := connectSource(ctx, p)
	if err != nil {
		r.Problem = sourceProblem(p, err)
		return r, nil
	}
	defer func() { _ = c.Close(context.WithoutCancel(ctx)) }()
	s, err := inspectSource(ctx, c, p)
	if err != nil {
		r.Problem = sourceProblem(p, err)
		return r, nil
	}
	excl, _ := excludedSchemas(s, o.ExcludeSchemas)
	if s.versionNum >= minSourceVersion && s.versionNum/10000 <= maxSourceMajor {
		if err := s.inspectObjects(ctx, c, excl); err != nil {
			r.Problem = sourceProblem(p, err)
			return r, nil
		}
		if err := s.inspectLive(ctx, c); err != nil {
			r.Problem = sourceProblem(p, err)
			return r, nil
		}
	}

	main, err := o.Target.Main(ctx)
	if err != nil {
		return nil, fmt.Errorf("ask the cluster for its main node: %w", err)
	}
	adm, err := o.Target.connect(ctx, "postgres")
	if err != nil {
		return nil, err
	}
	defer func() { _ = adm.Close(context.WithoutCancel(ctx)) }()
	ti, err := inspectTarget(ctx, o.Target, adm)
	if err != nil {
		return nil, err
	}
	adminReady := false
	if o.Target.Admin != nil {
		if a, err := o.Target.Admin(ctx, "postgres"); err == nil && a != nil {
			adminReady = true
			_ = a.Close(context.WithoutCancel(ctx))
		}
	}
	workDir := o.WorkDir
	if workDir == "" {
		workDir = os.TempDir()
	}
	free := int64(-1)
	if f, err := freeBytes(workDir); err == nil {
		free = int64(min(f, uint64(1<<62)))
	}
	in := planInput{src: s, tgt: ti, database: o.Target.Database, mainName: main.Name, replace: o.Replace,
		userSkip: o.SkipExtensions, userExcl: o.ExcludeSchemas, adminReady: adminReady,
		freeBytes: free, workDir: workDir, dash: true}
	once := buildPlan(in)
	in.live = true
	live := buildPlan(in)

	var rows float64
	for _, t := range s.tables {
		if t.Rows > 0 {
			rows += t.Rows
		}
	}
	r.Source = SourceInfo{Describe: p.describe(), Version: s.version, Host: s.host, SizeBytes: s.size,
		Tables: len(s.tables), Rows: int64(rows), LargeObjects: s.largeObjs}
	r.Into = IntoInfo{Database: o.Target.Database, MainNode: main.Name, Exists: ti.exists, Empty: len(ti.contents) == 0}
	for _, row := range once.summary {
		r.Summary = append(r.Summary, Row{Label: row[0], Text: row[1]})
	}
	r.LeftOut = once.leftOut
	r.NotCarried = []string{NotCarried}
	r.Notes = once.notes
	r.Blockers = once.blockerList(0)
	r.OK = len(r.Blockers) == 0
	r.Live = LiveCheck{Here: adminReady, MainNode: main.Name, Blockers: live.blockerList(len(once.blockers))}
	if len(live.notes) > len(once.notes) {
		r.Live.Notes = live.notes[len(once.notes):]
	}
	r.Live.Possible = r.OK && len(r.Live.Blockers) == 0
	switch {
	case r.Live.Possible && s.size > liveRecommendedFrom:
		r.Recommended = "live"
		r.RecommendedWhy = fmt.Sprintf("Your database is large (%s): with a live copy your app keeps running while it copies, and the stop at the end takes seconds.", humanBytes(s.size))
	case !r.Live.Possible && s.size > liveRecommendedFrom:
		r.Recommended = "once"
		r.RecommendedWhy = fmt.Sprintf("Your database is large (%s), so a one-time copy takes a while; a live copy is not possible with it yet (see below).", humanBytes(s.size))
	default:
		r.Recommended = "once"
		r.RecommendedWhy = fmt.Sprintf("Your database is small (%s), so a one-time copy needs only a short stop.", humanBytes(s.size))
	}
	return r, nil
}

// liveRecommendedFrom: above this size a live copy is the recommended way.
const liveRecommendedFrom = 1 << 30

// CheckReport is the answer of POST /v1/migrate/check.
type CheckReport struct {
	OK             bool       `json:"ok"`
	Problem        *Problem   `json:"problem,omitempty"`
	Source         SourceInfo `json:"source,omitzero"`
	Into           IntoInfo   `json:"into,omitzero"`
	Summary        []Row      `json:"summary,omitempty"`
	LeftOut        []string   `json:"left_out,omitempty"`
	NotCarried     []string   `json:"not_carried,omitempty"`
	Notes          []string   `json:"notes,omitempty"`
	Blockers       []Blocker  `json:"blockers"`
	Live           LiveCheck  `json:"live,omitzero"`
	Recommended    string     `json:"recommended,omitempty"`
	RecommendedWhy string     `json:"recommended_why,omitempty"`
}

// Problem: the source could not be looked at.
type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// SourceInfo describes the database to move, never with its password.
type SourceInfo struct {
	Describe     string `json:"describe"`
	Version      string `json:"version"`
	Host         string `json:"host,omitempty"`
	SizeBytes    int64  `json:"size_bytes"`
	Tables       int    `json:"tables"`
	Rows         int64  `json:"rows"`
	LargeObjects int64  `json:"large_objects"`
}

// IntoInfo is the cluster side.
type IntoInfo struct {
	Database string `json:"database"`
	MainNode string `json:"main_node"`
	Exists   bool   `json:"exists"`
	Empty    bool   `json:"empty"`
}

// Row is one line of the summary.
type Row struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// Blocker is one reason a move cannot start, with what to do.
type Blocker struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Extension string `json:"extension,omitempty"`
}

// LiveCheck is what a live copy needs beyond a one-time move.
type LiveCheck struct {
	Possible bool      `json:"possible"`
	Here     bool      `json:"here"`
	MainNode string    `json:"main_node"`
	Blockers []Blocker `json:"blockers"`
	Notes    []string  `json:"notes,omitempty"`
}

// blockerList is the plan's blockers from index from on.
func (p plan) blockerList(from int) []Blocker {
	out := []Blocker{}
	for i := from; i < len(p.blockers); i++ {
		out = append(out, Blocker{Code: p.blockCodes[i], Message: p.blockers[i], Extension: p.blockExt[i]})
	}
	return out
}

const badStringText = "That is not a connection string. It looks like postgresql://user:password@host:5432/dbname; copy it again from where your database is hosted."

// SourceError is a source that could not be reached or read, with a
// stable code (dashboard/API.md §13a).
type SourceError struct {
	Code string
	Msg  string
}

func (e *SourceError) Error() string { return e.Msg }

// sourceProblem turns an error from connecting to or reading the source
// into a code and a sentence that says what to do.
func sourceProblem(p connParams, err error) *Problem {
	where := p.describe()
	code := sourceCode(err)
	hint := ""
	if h := (*hinted)(nil); errors.As(err, &h) {
		// The hint goes after the sentence, not inside its brackets.
		hint, err = " "+h.hint, h.err
	}
	var msg string
	switch code {
	case "source_auth_failed":
		msg = fmt.Sprintf("The old database (%s) refused the user name or password: %v. Copy the connection string again, with its password, from where your database is hosted.", where, cleanErr(err))
	case "source_db_missing":
		msg = fmt.Sprintf("There is no database named %q at %s. Check the name at the end of the connection string.", p.get("dbname"), where)
	case "source_unreachable":
		msg = fmt.Sprintf("Could not reach the old database at %s (%v). Check the address and the port, that it accepts connections from this computer (hosted databases often allow only listed addresses), and the internet connection.", where, cleanErr(err))
	default:
		msg = fmt.Sprintf("Could not read the old database at %s: %v. Check the connection string, then try again.", where, cleanErr(err))
	}
	return &Problem{Code: code, Message: msg + hint}
}

// sourceCode classifies an error from the source.
func sourceCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "28P01", "28000":
			return "source_auth_failed"
		case "3D000":
			return "source_db_missing"
		case "57P03", "53300":
			return "source_unreachable" // starting up, too many connections
		}
		return "source_failed"
	}
	var ne net.Error
	var de *net.DNSError
	var oe *net.OpError
	if errors.As(err, &de) || errors.As(err, &oe) || errors.As(err, &ne) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "source_unreachable"
	}
	low := strings.ToLower(err.Error())
	for _, s := range []string{"connection refused", "no such host", "timeout", "timed out", "tls", "certificate", "network is unreachable", "no route to host", "eof", "server refused"} {
		if strings.Contains(low, s) {
			return "source_unreachable"
		}
	}
	if strings.Contains(low, "password") && strings.Contains(low, "authentication") {
		return "source_auth_failed"
	}
	return "source_failed"
}

// ---- what runs on the cluster ----

// LiveView is a live copy found on the cluster (dashboard/API.md §13a).
type LiveView struct {
	Database     string `json:"database"`
	State        string `json:"state"` // copying, following, stopped, cutover_pending, cancel_pending
	Here         bool   `json:"here"`
	MainNode     string `json:"main_node"`
	Source       string `json:"source,omitempty"`
	Tables       int    `json:"tables"`
	TablesCopied int    `json:"tables_copied"`
	BehindBytes  *int64 `json:"behind_bytes,omitempty"`
	Connected    *bool  `json:"connected,omitempty"`
	LastHeardMS  *int64 `json:"last_heard_ms,omitempty"`
	ApplyErrors  int64  `json:"apply_errors"`
	CopyErrors   int64  `json:"copy_errors"`
	Message      string `json:"message"`
	// Replaces is what the switch deletes in Database on the cluster (the
	// first few objects; empty when it is empty): the switch then needs
	// Replace and the database's name typed, as the start did.
	Replaces []string `json:"replaces,omitempty"`
}

// FindLive looks for a live copy on the cluster: into o.Target.Database
// if one runs there, else into any database. It works on every computer
// (it reads through the client port as the app role); the details that
// need the old database (how far behind) only on the main node's computer.
// nil, nil: none.
func FindLive(ctx context.Context, o Options) (*LiveView, error) {
	main, err := o.Target.Main(ctx)
	if err != nil {
		return nil, fmt.Errorf("ask the cluster for its main node: %w", err)
	}
	adm, err := o.Target.connect(ctx, "postgres")
	if err != nil {
		return nil, err
	}
	defer func() { _ = adm.Close(context.WithoutCancel(ctx)) }()
	rows, err := adm.Query(ctx, `SELECT datname::text, coalesce(shobj_description(oid, 'pg_database'), '')
	   FROM pg_database WHERE datname LIKE '%\_\_migrating' ORDER BY datname`)
	if err != nil {
		return nil, fmt.Errorf("list the cluster's databases: %w", cleanErr(err))
	}
	type cand struct{ db, note string }
	var found []cand
	var name, note string
	if _, err := pgx.ForEachRow(rows, []any{&name, &note}, func() error {
		if strings.HasPrefix(note, liveComment) || isCutoverNote(note) {
			found = append(found, cand{strings.TrimSuffix(name, "__migrating"), note})
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list the cluster's databases: %w", cleanErr(err))
	}
	if len(found) == 0 {
		return nil, nil
	}
	pick := found[0]
	for _, f := range found {
		if f.db == o.Target.Database {
			pick = f
		}
	}
	v := &LiveView{Database: pick.db, MainNode: main.Name}
	if isCutoverNote(pick.note) {
		v.State, v.Message = "cutover_pending", LivePending
	}
	// The counts, as the app role (it may read every column of
	// pg_subscription except the connection string).
	sname := liveName(pick.db)
	cp, err := o.Target.connect(ctx, stagingName(pick.db))
	if err != nil {
		return nil, err
	}
	var enabled, hasSlot, hasSub bool
	var subOID uint32
	err = cp.QueryRow(ctx, `SELECT oid, subenabled, subslotname IS NOT NULL FROM pg_subscription WHERE subname = $1`, sname).Scan(&subOID, &enabled, &hasSlot)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		_ = cp.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("read the subscription: %w", cleanErr(err))
	default:
		hasSub = true
		var total, ready int
		err = cp.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE srsubstate = 'r') FROM pg_subscription_rel WHERE srsubid = $1`, subOID).Scan(&total, &ready)
		if err == nil {
			v.Tables, v.TablesCopied = total, ready
		}
		_ = cp.QueryRow(ctx, `SELECT apply_error_count, sync_error_count FROM pg_stat_subscription_stats WHERE subid = $1`, subOID).Scan(&v.ApplyErrors, &v.CopyErrors)
	}
	_ = cp.Close(context.WithoutCancel(ctx))
	// What a switch would replace (the database may not exist yet).
	if tc, err := o.Target.connect(ctx, pick.db); err == nil {
		if objs, more, err := userObjects(ctx, tc); err == nil && len(objs) > 0 {
			if more > 0 {
				objs = append(objs, fmt.Sprintf("and %d more", more))
			}
			v.Replaces = objs
		}
		_ = tc.Close(context.WithoutCancel(ctx))
	}
	if v.State == "" {
		switch {
		case !hasSub || !hasSlot:
			v.State, v.Message = "cancel_pending", "A cancel stopped partway. Cancel again to finish removing the live copy."
		case !enabled:
			v.State, v.Message = "stopped", LiveStopped
		case v.Tables > 0 && v.TablesCopied == v.Tables:
			v.State, v.Message = "following", LiveFollowing
		default:
			v.State, v.Message = "copying", LiveCopying
		}
	}
	// On the main node's computer: where the source is, and how far behind.
	if o.Target.Admin != nil {
		if su, err := o.Target.Admin(ctx, stagingName(pick.db)); err == nil && su != nil {
			v.Here = true
			if hasSub {
				st, err := readLiveState(ctx, su, sname)
				if err == nil && st != nil {
					v.Source = st.sourceParams.describe()
					if st.lastMsg != nil {
						ms := time.Since(*st.lastMsg).Milliseconds()
						v.LastHeardMS = &ms
					}
					sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					if src, err := connectSource(sctx, st.sourceParams); err == nil {
						if active, behind, err := sourceLag(sctx, src, sname); err == nil {
							v.Connected = &active
							if behind != nil {
								b := max(0, *behind)
								v.BehindBytes = &b
							}
						}
						_ = src.Close(context.WithoutCancel(ctx))
					}
					cancel()
				}
			}
			_ = su.Close(context.WithoutCancel(ctx))
		}
	}
	if !v.Here && v.State != "cutover_pending" {
		v.Message = LiveElsewhere(main.Name)
	}
	if !v.Here && v.State == "cutover_pending" {
		v.Message = LivePending + " " + NotMainLine(main.Name)
	}
	return v, nil
}

// Unfinished reports whether the cluster holds something a move left for
// database o.Target.Database (<db>__migrating or <db>__replaced).
func Unfinished(ctx context.Context, o Options) (bool, error) {
	db := o.Target.Database
	if db == "" {
		db = "app"
	}
	adm, err := o.Target.connect(ctx, "postgres")
	if err != nil {
		return false, err
	}
	defer func() { _ = adm.Close(context.WithoutCancel(ctx)) }()
	obs, err := readObs(ctx, adm, db)
	if err != nil {
		return false, err
	}
	movedIn := obs.target && (isCutoverNote(obs.targetNote) || strings.HasPrefix(obs.targetNote, movedComment))
	return obs.staging || (obs.replaced && !movedIn), nil
}
