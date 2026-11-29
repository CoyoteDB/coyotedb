package migrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// The dashboard's words for each blocker: a stable code, the same facts,
// and a fix that names the page's buttons, never a command-line flag.
func TestPlanBlockerCodesAndDashboardWords(t *testing.T) {
	cases := []struct {
		name string
		edit func(*planInput)
		code string
		ext  string
		dash string // in the dashboard's message
	}{
		{"old version", func(in *planInput) { in.src.versionNum, in.src.version = 110022, "11.22" }, "source_too_old", "", "PostgreSQL 12 or newer"},
		{"newer version", func(in *planInput) { in.src.versionNum, in.src.version = 190001, "19.1" }, "source_too_new", "", "newer than CoyoteDB"},
		{"missing extension", func(in *planInput) {
			in.src.extensions = append(in.src.extensions, extension{"postgis", "3.5.2", "public"})
		}, "extension_missing", "postgis", "tick “Leave out postgis”"},
		{"pinned extension not installed", func(in *planInput) {
			in.src.extensions = append(in.src.extensions, extension{"vector", "0.8.0", "public"})
		}, "extension_not_installed", "vector", "tick “Leave out vector”"},
		{"admin extension elsewhere", func(in *planInput) {
			in.src.extensions = append(in.src.extensions, extension{"postgres_fdw", "1.1", "public"})
		}, "extension_admin_only", "postgres_fdw", "Open the control panel on node-a"},
		{"not empty", func(in *planInput) { in.tgt.contents = []string{"table public.users"} }, "target_not_empty", "", "“Replace what is there”"},
		{"other owner", func(in *planInput) { in.tgt.owner = "postgres" }, "target_not_owned", "", "another database name"},
		{"unreadable", func(in *planInput) { in.src.unreadable = []string{"public.secret"} }, "source_unreadable", "", "cannot read public.secret"},
		{"rls", func(in *planInput) { in.src.rlsBlocked = []string{"public.items"} }, "rls_blocked", "", "Row-level security"},
		{"live running", func(in *planInput) { in.tgt.staging, in.tgt.stagingNote = true, liveComment+" from x" }, "live_running", "", "Move a database in page"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := basePlanInput()
			in.dash = true
			c.edit(&in)
			p := buildPlan(in)
			bl := p.blockerList(0)
			if len(bl) != 1 || bl[0].Code != c.code || bl[0].Extension != c.ext || !strings.Contains(bl[0].Message, c.dash) {
				t.Fatalf("blockers %+v, want %s (%q) with %q", bl, c.code, c.ext, c.dash)
			}
			if strings.Contains(bl[0].Message, "--") || strings.Contains(bl[0].Message, "coyote migrate") {
				t.Fatalf("dashboard words name a command-line flag: %q", bl[0].Message)
			}
			// The command line keeps its words and gets the same code.
			in.dash = false
			cli := buildPlan(in)
			if len(cli.blockCodes) != 1 || cli.blockCodes[0] != c.code {
				t.Fatalf("CLI codes %v", cli.blockCodes)
			}
		})
	}
}

// A live copy's extra blockers come after the one-time move's, so the
// check can tell them apart; on another computer it says where to go.
func TestPlanLiveBlockers(t *testing.T) {
	in := basePlanInput()
	in.dash, in.live = true, true
	in.src.live = liveInfo{walLevel: "replica", replication: false, freeSlots: 0, noIdentity: []string{"public.items"}}
	p := buildPlan(in)
	var codes []string
	for _, b := range p.blockerList(0) {
		codes = append(codes, b.Code)
		if strings.Contains(b.Message, "--") {
			t.Fatalf("dashboard words name a flag: %q", b.Message)
		}
	}
	want := []string{"live_wal_level", "live_no_replication", "live_no_slot", "live_no_identity", "live_not_main"}
	if strings.Join(codes, ",") != strings.Join(want, ",") {
		t.Fatalf("codes %v, want %v", codes, want)
	}
	last := p.blockers[len(p.blockers)-1]
	if !strings.Contains(last, NotMainLine("node-a")) {
		t.Fatalf("not-main words: %q", last)
	}
	once := in
	once.live = false
	if n := len(buildPlan(once).blockers); n != 0 {
		t.Fatalf("one-time move blocked: %d", n)
	}
}

func TestRedactor(t *testing.T) {
	pw := "s3cr/et pa:ss@w0rd'"
	srcURI := "postgresql://postgres:" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(pw, "/", "%2F"), " ", "%20"), ":", "%3A"), "@", "%40"), "'", "%27") + "@db.example.com:5432/shop?sslmode=require"
	p, err := parseConnString(srcURI)
	if err != nil || p.password != pw {
		t.Fatalf("parse: %v %q", err, p.password)
	}
	red := Redactor(srcURI)
	for _, in := range []string{
		"connecting with " + srcURI,
		"raw password " + pw + " here",
		"escaped " + url.QueryEscape(pw) + " and " + url.PathEscape(pw),
		"kv: host=db port=5432 password='" + strings.ReplaceAll(pw, "'", `\'`) + "' dbname=shop",
		"env PGPASSWORD=" + pw,
		"another uri postgres://bob:hunter22@elsewhere/db",
		"password=plainword dbname=x",
	} {
		out := red(in)
		for _, bad := range []string{pw, "hunter22", "plainword", "s3cr", "w0rd"} {
			if strings.Contains(out, bad) {
				t.Errorf("redact(%q) = %q still has %q", in, out, bad)
			}
		}
	}
	if got := red("connecting with " + srcURI); !strings.Contains(got, "db.example.com:5432, database shop") {
		t.Errorf("the whole string becomes its description: %q", got)
	}
	if got := red("Checking the source database…"); got != "Checking the source database…" {
		t.Errorf("ordinary text changed: %q", got)
	}
	// Keyword form, unquoted.
	red2 := Redactor("host=db user=u password=Tr0ub4dor dbname=x")
	if got := red2("failed: Tr0ub4dor rejected"); strings.Contains(got, "Tr0ub4dor") {
		t.Errorf("keyword source: %q", got)
	}
}

func TestRedactWriter(t *testing.T) {
	var buf bytes.Buffer
	w := NewRedactWriter(&buf, Redactor("postgresql://u:VeryS3cret@h/db"))
	// The secret split across writes is still caught (whole lines).
	for _, part := range []string{"line one Very", "S3cret end\nline two ", "VeryS3cret"} {
		if _, err := w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "VeryS3cret") || !strings.Contains(buf.String(), "line one "+Hidden+" end\nline two "+Hidden) {
		t.Fatalf("got %q", buf.String())
	}
}

func TestSourceCode(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{fmt.Errorf("could not connect: %w", &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}), "source_auth_failed"},
		{&pgconn.PgError{Code: "3D000", Message: "database \"x\" does not exist"}, "source_db_missing"},
		{&net.OpError{Op: "dial", Err: errors.New("connection refused")}, "source_unreachable"},
		{&net.DNSError{Err: "no such host", Name: "nowhere.invalid"}, "source_unreachable"},
		{context.DeadlineExceeded, "source_unreachable"},
		{&pgconn.PgError{Code: "42501", Message: "permission denied"}, "source_failed"},
	}
	for _, c := range cases {
		if got := sourceCode(c.err); got != c.code {
			t.Errorf("sourceCode(%v) = %s, want %s", c.err, got, c.code)
		}
	}
	pr := sourceProblem(connParams{keys: []string{"host", "dbname"}, vals: map[string]string{"host": "h", "dbname": "shop"}},
		&pgconn.PgError{Code: "28P01", Message: "password authentication failed for user \"x\""})
	if pr.Code != "source_auth_failed" || !strings.Contains(pr.Message, "Copy the connection string again") {
		t.Fatalf("%+v", pr)
	}
}

// The dashboard keeps the same sentences (dashboard/src/lib/migrate.ts):
// every shared Go sentence must be there word for word.
func TestWordsMatchDashboard(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "dashboard", "src", "lib", "migrate.ts"))
	if err != nil {
		t.Fatalf("read the dashboard's words: %v", err)
	}
	ts := string(b)
	shared := []string{ModeOnceTitle, ModeOnceLine, ModeLiveTitle, ModeLiveLine, NotCarried,
		LeftNothing, LeftNothingLive, NextMainChanged, NextNotMatched, NextNotMatchedCut, NextNotCaughtUp, NextRetry,
		AppStep, LiveFollowing, LiveCopying, LiveStopped, LivePending}
	for _, ph := range []string{PhaseCheck, PhaseCopyOut, PhaseCopyIn, PhaseIndexes, PhaseVerify, PhaseSequences, PhaseSwitch,
		PhaseSchema, PhaseSubscribe, PhaseInitialCopy, PhaseCatchUp, PhaseCleanup} {
		shared = append(shared, PhaseText(ph))
	}
	for _, s := range shared {
		if !strings.Contains(ts, jsString(s, '"')) && !strings.Contains(ts, jsString(s, '\'')) {
			t.Errorf("dashboard/src/lib/migrate.ts lacks %s", jsString(s, '"'))
		}
	}
	// The two functions: their fixed parts.
	for _, s := range []string{NotMainLine("NODE"), LiveElsewhere("NODE")} {
		for _, part := range regexp.MustCompile(`NODE`).Split(s, -1) {
			if part != "" && !strings.Contains(ts, part) {
				t.Errorf("dashboard/src/lib/migrate.ts lacks %q", part)
			}
		}
	}
}

// jsString is s as a JavaScript string literal in quote q.
func jsString(s string, q rune) string {
	qs := string(q)
	return qs + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), qs, `\`+qs) + qs
}
