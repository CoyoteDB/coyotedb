package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"coyotedb.com/coyote/internal/pg"
)

// Limits for read-only SQL. A caller may ask for less, never for more.
const (
	DefaultMaxRows   = 200
	MaxRowsCap       = 2000
	DefaultMaxBytes  = 64 << 10
	MaxBytesCap      = 512 << 10
	DefaultTimeout   = 15 * time.Second
	MaxTimeout       = 120 * time.Second
	maxCell          = 4 << 10 // one value longer than this is shortened
	migrationTimeout = 10 * time.Minute
	migrationLock    = 15 * time.Second
)

// QueryLimits bound one read-only statement.
type QueryLimits struct {
	MaxRows  int
	MaxBytes int
	Timeout  time.Duration
}

func (l QueryLimits) clamp() QueryLimits {
	if l.MaxRows <= 0 {
		l.MaxRows = DefaultMaxRows
	}
	l.MaxRows = min(l.MaxRows, MaxRowsCap)
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultMaxBytes
	}
	l.MaxBytes = min(l.MaxBytes, MaxBytesCap)
	if l.Timeout <= 0 {
		l.Timeout = DefaultTimeout
	}
	l.Timeout = min(l.Timeout, MaxTimeout)
	return l
}

// QueryResult is what one read-only statement returned.
type QueryResult struct {
	Columns   []string    `json:"columns"`
	Rows      [][]*string `json:"rows"` // text form; null stays null
	RowCount  int         `json:"row_count"`
	Truncated bool        `json:"truncated"`               // stopped at the row or size limit
	Note      string      `json:"note,omitempty"`          // why it stopped, in plain words
	Command   string      `json:"command"`                 // e.g. "SELECT 3"
	Database  string      `json:"database"`                //
	TookMS    int64       `json:"took_ms"`                 //
	Shortened int         `json:"shortened_values"`        // values cut at 4 kB
	Hidden    int         `json:"hidden_values,omitempty"` // values that look like secrets (secretguard.go)
}

// openApp connects as the application role through the client port, over
// TLS checked against the cluster CA (the connection string from the
// agent says so: sslmode=verify-full).
func openApp(ctx context.Context, cfg *pgx.ConnConfig) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return pgx.ConnectConfig(ctx, cfg)
}

// runReadOnly runs one statement in a READ ONLY transaction. The database
// enforces it: the transaction is read-only and has taken its snapshot
// before the statement runs (so the statement cannot switch it to read
// write), the statement goes over the extended protocol (one statement
// only: "a; b" is refused by the server), and the transaction is always
// rolled back. Timeouts are set in the transaction and held on this side
// too. Rows are read until the row or size limit, then the statement is
// cancelled and the connection dropped.
func runReadOnly(ctx context.Context, conn *pgx.Conn, sql string, lim QueryLimits) (*QueryResult, error) {
	lim = lim.clamp()
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, lim.Timeout+10*time.Second)
	defer cancel()
	pc := conn.PgConn()
	ms := lim.Timeout.Milliseconds()
	setup := fmt.Sprintf("BEGIN ISOLATION LEVEL REPEATABLE READ, READ ONLY; "+
		"SET LOCAL statement_timeout = %d; SET LOCAL lock_timeout = %d; SET LOCAL idle_in_transaction_session_timeout = %d; "+
		"SELECT 1", ms, min(ms, 5000), ms+10000)
	// The SELECT takes the transaction's snapshot: from then on Postgres
	// refuses SET TRANSACTION READ WRITE ("must be set before any query").
	if _, err := pc.Exec(ctx, setup).ReadAll(); err != nil {
		return nil, err
	}
	defer func() {
		// Never commit. A connection that was cut short is closed instead.
		if !pc.IsClosed() {
			_, _ = pc.Exec(context.WithoutCancel(ctx), "ROLLBACK").ReadAll()
		}
	}()

	// The server's statement_timeout stops it first; this side holds a
	// little later in case the server does not answer at all.
	qctx, qcancel := context.WithTimeout(ctx, lim.Timeout+3*time.Second)
	defer qcancel()
	rr := pc.ExecParams(qctx, sql, nil, nil, nil, []int16{pgx.TextFormatCode})
	res := &QueryResult{Database: conn.Config().Database}
	for _, fd := range rr.FieldDescriptions() {
		res.Columns = append(res.Columns, fd.Name)
	}
	size := 0
	for rr.NextRow() {
		if res.RowCount >= lim.MaxRows || size >= lim.MaxBytes {
			res.Truncated = true
			if res.RowCount >= lim.MaxRows {
				res.Note = fmt.Sprintf("Only the first %d rows are shown. Add a LIMIT, or ask for fewer columns.", lim.MaxRows)
			} else {
				res.Note = fmt.Sprintf("Only the first %d rows are shown (the answer reached %d kB). Ask for fewer columns or rows.", res.RowCount, lim.MaxBytes>>10)
			}
			break
		}
		row := make([]*string, len(rr.Values()))
		for i, v := range rr.Values() {
			if v == nil {
				continue
			}
			if i < len(res.Columns) && secretValue(res.Columns[i], string(v)) {
				res.Hidden++
				h := hiddenValue
				size += len(h)
				row[i] = &h
				continue
			}
			s, cut := textValue(v)
			if cut {
				res.Shortened++
			}
			size += len(s)
			row[i] = &s
		}
		res.Rows = append(res.Rows, row)
		res.RowCount++
	}
	if res.Truncated {
		// Stop the statement on the server and drop the connection
		// rather than read the rest.
		qcancel()
		_ = pc.Close(context.WithoutCancel(ctx))
		res.Command = "stopped early"
		res.TookMS = time.Since(start).Milliseconds()
		res.noteHidden()
		return res, nil
	}
	tag, err := rr.Close()
	if err != nil {
		if qctx.Err() != nil && ctx.Err() == nil {
			return nil, fail("The statement took too long (more than %s) and was stopped. Next: add a WHERE or LIMIT, or pass a larger timeout_seconds (at most 120).", lim.Timeout)
		}
		return nil, err
	}
	res.Command = tag.String()
	res.TookMS = time.Since(start).Milliseconds()
	res.noteHidden()
	return res, nil
}

// noteHidden adds the note for hidden values.
func (r *QueryResult) noteHidden() {
	if r.Hidden == 0 {
		return
	}
	n := fmt.Sprintf(hiddenNote, r.Hidden)
	if r.Note != "" {
		n = r.Note + " " + n
	}
	r.Note = n
}

// textValue returns a value as text, shortened past maxCell; bytes that
// are not UTF-8 are shown in hex.
func textValue(v []byte) (string, bool) {
	cut := false
	if len(v) > maxCell {
		v, cut = v[:maxCell], true
		for len(v) > 0 && !utf8.Valid(v) && (v[len(v)-1]&0xC0) == 0x80 {
			v = v[:len(v)-1]
		}
	}
	s := string(v)
	if !utf8.ValidString(s) {
		s = fmt.Sprintf("\\x%x", v)
	}
	if cut {
		s += "…"
	}
	return s, cut
}

// queryRows runs a catalog query inside a read-only transaction and scans
// every row with fn.
func readOnlyTx(ctx context.Context, conn *pgx.Conn, fn func(pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = 20000"); err != nil {
		return err
	}
	return fn(tx)
}

// ---- names ----

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// reservedNames are names the tools never create or hand out: the
// system's, and every role CoyoteDB makes itself (names starting with
// coyote_ are refused as a whole, see checkName).
var reservedNames = map[string]bool{
	"postgres": true, "template0": true, "template1": true, "public": true,
	"coyote": true, "replicator": true, "rewinder": true,
	pg.ReplUser: true, pg.RewindUser: true, pg.HealthUser: true, pg.ReaderUser: true,
	pg.AppUser: true, "pg_database_owner": true, "none": true, "all": true,
}

// checkName checks a database or user name: lower case letters, digits
// and _, starting with a letter, at most 63 characters, not a name the
// system or CoyoteDB uses.
func checkName(kind, s string) error {
	if !nameRe.MatchString(s) {
		return fmt.Errorf("%q cannot be a %s name: use lower-case letters, digits and _, starting with a letter, at most 63 characters (for example my_app)", s, kind)
	}
	if strings.HasPrefix(s, "pg_") || strings.HasPrefix(s, "coyote_") || reservedNames[s] {
		return fmt.Errorf("%q is a name the system uses; pick another %s name (for example %s_db)", s, kind, s)
	}
	return nil
}

// ---- passwords ----

// scramVerifier returns the SCRAM-SHA-256 verifier PostgreSQL stores for
// password, so CREATE ROLE ... PASSWORD never carries the password itself.
// The format is PostgreSQL's (src/common/scram-common.c).
func scramVerifier(password string) (string, error) {
	const iter = 4096
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	return scramVerifierSalt(password, salt, iter)
}

func scramVerifierSalt(password string, salt []byte, iter int) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iter, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	clientKey := mac(salted, "Client Key")
	stored := sha256.Sum256(clientKey)
	server := mac(salted, "Server Key")
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iter, b64(salt), b64(stored[:]), b64(server)), nil
}

// generatePassword returns 32 random letters and digits (no character a
// connection string or an env file needs to escape).
func generatePassword() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	const limit = 256 - 256%len(alphabet) // no bias towards the first letters
	out := make([]byte, 0, 32)
	buf := make([]byte, 64)
	for len(out) < cap(out) {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, c := range buf {
			if int(c) < limit && len(out) < cap(out) {
				out = append(out, alphabet[int(c)%len(alphabet)])
			}
		}
	}
	return string(out), nil
}

// ---- errors ----

// sqlState returns the SQLSTATE of a database error ("" if none).
func sqlState(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// dbMessage is the database's own message with its hint, if any.
func dbMessage(err error) string {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return err.Error()
	}
	m := pe.Message
	if pe.Detail != "" {
		m += " (" + pe.Detail + ")"
	}
	if pe.Hint != "" {
		m += " Hint: " + pe.Hint
	}
	if pe.Position > 0 {
		m += fmt.Sprintf(" [at character %d]", pe.Position)
	}
	return m
}
