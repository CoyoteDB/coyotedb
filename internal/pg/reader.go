package pg

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ReaderUser is the login `coyote mcp` uses for everything that only
// reads (D77): it may read every table of every database (member of
// pg_read_all_data, CONNECT on every database) and nothing else. It is
// not a member of the application role, so it cannot end or cancel the
// app's sessions; its sessions are read-only by default and bounded by
// the settings in ReaderSettings and ReaderConnLimit. Clients reach it
// like the app role: over TLS through the client port (RenderHBA).
const ReaderUser = "coyote_reader"

// ReaderConnLimit caps the reader's sessions: one coding tool opens one
// connection per call, so this is many tools at once, and never enough to
// use up the database's connections (max_connections 100).
const ReaderConnLimit = 10

// ReaderSettings are the reader role's own settings (ALTER ROLE ... SET),
// as PostgreSQL stores them. They are a second fence: `coyote mcp` runs
// every statement in a READ ONLY transaction with its own, tighter
// limits, and the role cannot outlast them by itself (idle sessions end).
var ReaderSettings = []string{
	"default_transaction_read_only=on",
	"statement_timeout=130000",                   // ms; coyote mcp allows at most 120 s
	"lock_timeout=5000",                          // ms
	"idle_in_transaction_session_timeout=140000", // ms
	"idle_session_timeout=600000",                // ms; coyote mcp opens one connection per call
}

// readerAttrs are the role's attributes (CREATE/ALTER ROLE). VALID
// UNTIL 'infinity': a password that never expires.
var readerAttrs = "LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS INHERIT CONNECTION LIMIT " +
	strconv.Itoa(ReaderConnLimit) + " VALID UNTIL 'infinity'"

// readerMember is the only role the reader is a member of.
const readerMember = "pg_read_all_data"

// ReaderPassword derives the reader role's password from the superuser
// password (HMAC-SHA256, one way), as HealthPassword does: every member
// can compute it, nothing new is stored or sent, and knowing it reveals
// nothing about the superuser password.
func ReaderPassword(superuser string) string {
	m := hmac.New(sha256.New, []byte(superuser))
	m.Write([]byte("coyote mcp reader role v1"))
	return hex.EncodeToString(m.Sum(nil))
}

// ReaderState is what CheckReaderRole found wrong (empty: nothing).
type ReaderState struct {
	Missing  bool     // the role does not exist
	Problems []string // what differs, in short words (never the password)
	// NoConnect lists the databases the reader may not connect to.
	NoConnect []string
}

// OK reports whether the role is exactly as it should be.
func (r ReaderState) OK() bool { return !r.Missing && len(r.Problems) == 0 && len(r.NoConnect) == 0 }

// CheckReaderRole compares the reader role on a primary (or a copy: it
// only reads) with what it should be, the password included (its stored
// SCRAM verifier is checked against password). It changes nothing.
func CheckReaderRole(ctx context.Context, c *pgx.Conn, password string) (ReaderState, error) {
	var st ReaderState
	var (
		super, inherit, createRole, createDB, login, repl, bypass bool
		connLimit                                                 int
		validUntil                                                *string
		verifier                                                  *string
		settings                                                  []string
		perDB                                                     int
	)
	err := c.QueryRow(ctx, `SELECT a.rolsuper, a.rolinherit, a.rolcreaterole, a.rolcreatedb, a.rolcanlogin, a.rolreplication, a.rolbypassrls,
			a.rolconnlimit, a.rolvaliduntil::text, a.rolpassword,
			coalesce((SELECT s.setconfig FROM pg_db_role_setting s WHERE s.setrole = a.oid AND s.setdatabase = 0), '{}'),
			(SELECT count(*) FROM pg_db_role_setting s WHERE s.setrole = a.oid AND s.setdatabase <> 0)
		FROM pg_authid a WHERE a.rolname = $1`, ReaderUser).Scan(
		&super, &inherit, &createRole, &createDB, &login, &repl, &bypass, &connLimit, &validUntil, &verifier, &settings, &perDB)
	if errors.Is(err, pgx.ErrNoRows) {
		st.Missing = true
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("read role %s: %w", ReaderUser, err)
	}
	if super || !inherit || createRole || createDB || !login || repl || bypass {
		st.Problems = append(st.Problems, "attributes")
	}
	if connLimit != ReaderConnLimit {
		st.Problems = append(st.Problems, "connection limit")
	}
	if validUntil != nil && *validUntil != "infinity" {
		st.Problems = append(st.Problems, "valid until")
	}
	if verifier == nil || !scramMatches(*verifier, password) {
		st.Problems = append(st.Problems, "password")
	}
	want := slices.Clone(ReaderSettings)
	slices.Sort(want)
	slices.Sort(settings)
	if !slices.Equal(want, settings) {
		st.Problems = append(st.Problems, "settings")
	}
	if perDB > 0 {
		st.Problems = append(st.Problems, "per-database settings")
	}
	var memberships []string
	rows, err := c.Query(ctx, `SELECT r.rolname::text, m.admin_option, m.inherit_option, m.set_option
		FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid
		WHERE m.member = (SELECT oid FROM pg_roles WHERE rolname = $1)`, ReaderUser)
	if err != nil {
		return st, fmt.Errorf("read memberships of %s: %w", ReaderUser, err)
	}
	var name string
	var adm, inh, set bool
	if _, err := pgx.ForEachRow(rows, []any{&name, &adm, &inh, &set}, func() error {
		memberships = append(memberships, fmt.Sprintf("%s:%t:%t:%t", name, adm, inh, set))
		return nil
	}); err != nil {
		return st, fmt.Errorf("read memberships of %s: %w", ReaderUser, err)
	}
	if !slices.Equal(memberships, []string{readerMember + ":false:true:false"}) {
		st.Problems = append(st.Problems, "memberships")
	}
	nc, err := readerNoConnect(ctx, c)
	if err != nil {
		return st, err
	}
	st.NoConnect = nc
	return st, nil
}

// readerNoConnect lists the databases (not templates, open to
// connections) the reader may not connect to.
func readerNoConnect(ctx context.Context, c *pgx.Conn) ([]string, error) {
	rows, err := c.Query(ctx, `SELECT datname::text FROM pg_database
		WHERE datallowconn AND NOT datistemplate AND NOT has_database_privilege($1, oid, 'CONNECT') ORDER BY datname`, ReaderUser)
	if err != nil {
		return nil, fmt.Errorf("list databases %s may not connect to: %w", ReaderUser, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list databases %s may not connect to: %w", ReaderUser, err)
	}
	return out, nil
}

// EnsureReaderRole makes the reader role exactly as it should be on the
// primary (creates it, or repairs what CheckReaderRole finds), in one
// transaction. It is idempotent and changes nothing when the role is
// right. The password reaches the server only as a SCRAM verifier, in a
// transaction whose statement logging is off; it reports what it changed
// (nil: nothing).
func EnsureReaderRole(ctx context.Context, c *pgx.Conn, password string) ([]string, error) {
	if len(password) < 32 {
		return nil, errors.New("reader password missing or too short")
	}
	st, err := CheckReaderRole(ctx, c, password)
	if err != nil {
		return nil, err
	}
	if st.OK() {
		return nil, nil
	}
	var inRecovery bool
	if err := c.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&inRecovery); err != nil {
		return nil, err
	}
	if inRecovery {
		return nil, errors.New("roles can only be created on the primary")
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// No password in the server log; no wait for a sync copy that may be
	// down (the next pass re-checks all of this).
	for _, q := range []string{
		"SET LOCAL log_statement = 'none'",
		"SET LOCAL log_min_error_statement = 'panic'",
		"SET LOCAL synchronous_commit = 'local'",
		"SET LOCAL lock_timeout = 10000",
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return nil, fmt.Errorf("%s: %w", q, err)
		}
	}
	r := pgx.Identifier{ReaderUser}.Sanitize()
	var changed []string
	exec := func(what, q string) error {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("role %s: %s: %w", ReaderUser, what, err)
		}
		return nil
	}
	if st.Missing || len(st.Problems) > 0 {
		verb := "ALTER"
		if st.Missing {
			verb = "CREATE"
			changed = append(changed, "created")
		} else {
			changed = append(changed, st.Problems...)
		}
		// The password goes as a SCRAM verifier: even a statement that
		// reached a log would not carry it.
		ver, err := scramVerifier(password)
		if err != nil {
			return nil, err
		}
		if err := exec(strings.ToLower(verb), fmt.Sprintf("%s ROLE %s WITH %s PASSWORD %s", verb, r, readerAttrs, quoteLiteral(ver))); err != nil {
			return nil, err
		}
		if err := exec("settings", "ALTER ROLE "+r+" RESET ALL"); err != nil {
			return nil, err
		}
		for _, s := range ReaderSettings {
			k, v, _ := strings.Cut(s, "=")
			if err := exec("settings", "ALTER ROLE "+r+" SET "+k+" = "+quoteLiteral(v)); err != nil {
				return nil, err
			}
		}
		// Settings for one database only (ALTER ROLE ... IN DATABASE).
		rows, err := tx.Query(ctx, `SELECT d.datname::text FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase
			WHERE s.setrole = (SELECT oid FROM pg_roles WHERE rolname = $1)`, ReaderUser)
		if err != nil {
			return nil, err
		}
		dbs, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		for _, d := range dbs {
			if err := exec("settings", "ALTER ROLE "+r+" IN DATABASE "+pgx.Identifier{d}.Sanitize()+" RESET ALL"); err != nil {
				return nil, err
			}
		}
		// Memberships: exactly pg_read_all_data, inherited, no ADMIN or SET.
		type grant struct{ role, grantor string }
		rows, err = tx.Query(ctx, `SELECT r.rolname::text, g.rolname::text FROM pg_auth_members m
			JOIN pg_roles r ON r.oid = m.roleid JOIN pg_roles g ON g.oid = m.grantor
			WHERE m.member = (SELECT oid FROM pg_roles WHERE rolname = $1)`, ReaderUser)
		if err != nil {
			return nil, err
		}
		var grants []grant
		var gr grant
		if _, err := pgx.ForEachRow(rows, []any{&gr.role, &gr.grantor}, func() error {
			grants = append(grants, gr)
			return nil
		}); err != nil {
			return nil, err
		}
		for _, g := range grants {
			if err := exec("memberships", fmt.Sprintf("REVOKE %s FROM %s GRANTED BY %s CASCADE",
				pgx.Identifier{g.role}.Sanitize(), r, pgx.Identifier{g.grantor}.Sanitize())); err != nil {
				return nil, err
			}
		}
		if err := exec("memberships", "GRANT "+readerMember+" TO "+r+" WITH INHERIT TRUE, SET FALSE, ADMIN FALSE"); err != nil {
			return nil, err
		}
	}
	// CONNECT on every database (one made later, or one whose owner took
	// CONNECT away from PUBLIC). pg_database is shared: one connection
	// reaches them all.
	nc, err := readerNoConnect(ctx, tx.Conn())
	if err != nil {
		return nil, err
	}
	for _, d := range nc {
		if err := exec("connect", "GRANT CONNECT ON DATABASE "+pgx.Identifier{d}.Sanitize()+" TO "+r); err != nil {
			return nil, err
		}
	}
	if len(nc) > 0 {
		changed = append(changed, "connect: "+strconv.Itoa(len(nc))+" database(s)")
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("role %s: %w", ReaderUser, err)
	}
	return changed, nil
}

// scramVerifier returns a new SCRAM-SHA-256 verifier for password, in
// PostgreSQL's format (4096 iterations, 16-byte random salt).
func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("salt: %w", err)
	}
	const iter = 4096
	salted, err := pbkdf2.Key(sha256.New, password, salt, iter, sha256.Size)
	if err != nil {
		return "", err
	}
	stored := sha256.Sum256(hmacSum(salted, "Client Key"))
	enc := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iter, enc(salt), enc(stored[:]), enc(hmacSum(salted, "Server Key"))), nil
}

func hmacSum(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}

// scramMatches reports whether a stored SCRAM-SHA-256 verifier
// ("SCRAM-SHA-256$<iter>:<salt>$<StoredKey>:<ServerKey>",
// src/common/scram-common.c) belongs to password.
func scramMatches(verifier, password string) bool {
	rest, ok := strings.CutPrefix(verifier, "SCRAM-SHA-256$")
	if !ok {
		return false
	}
	iterSalt, keys, ok := strings.Cut(rest, "$")
	if !ok {
		return false
	}
	iterS, saltB64, ok := strings.Cut(iterSalt, ":")
	if !ok {
		return false
	}
	storedB64, serverB64, ok := strings.Cut(keys, ":")
	if !ok {
		return false
	}
	iter, err := strconv.Atoi(iterS)
	if err != nil || iter <= 0 || iter > 1<<20 {
		return false
	}
	salt, err1 := base64.StdEncoding.DecodeString(saltB64)
	stored, err2 := base64.StdEncoding.DecodeString(storedB64)
	server, err3 := base64.StdEncoding.DecodeString(serverB64)
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, iter, sha256.Size)
	if err != nil {
		return false
	}
	sk := sha256.Sum256(hmacSum(salted, "Client Key"))
	return hmac.Equal(sk[:], stored) && hmac.Equal(hmacSum(salted, "Server Key"), server)
}
