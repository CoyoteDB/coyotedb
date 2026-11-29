package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/pg"
)

// roleComment marks the users these tools made: only those may get a new
// password from them.
const roleComment = "made by coyote mcp (create_app_user)"

// ---- create_database ----

type createDBIn struct {
	Name string `json:"name" jsonschema:"the new database's name: lower-case letters, digits and _, starting with a letter"`
}

type createDBOut struct {
	Database string `json:"database"`
	Created  bool   `json:"created"`
	Message  string `json:"message"`
	Next     string `json:"next"`
}

func (s *server) createDatabase(ctx context.Context, in createDBIn) (*mcp.CallToolResult, any, error) {
	if err := s.needWrites("create_database"); err != nil {
		return nil, nil, err
	}
	created, err := s.ensureDatabase(ctx, in.Name)
	if err != nil {
		return nil, nil, err
	}
	o := createDBOut{Database: in.Name, Created: created,
		Next: "Call create_app_user to make a login for the app on it, then put its connection string into the project's env file."}
	o.Message = fmt.Sprintf("Created database %s. Only its owner, the users you create for it and the read-only tools of this server can connect.", in.Name)
	if !created {
		o.Message = fmt.Sprintf("Database %s already exists; nothing was changed.", in.Name)
	}
	return jsonResult(o)
}

// ensureDatabase creates database name as the application role (it may
// create databases; D31) through the client port, and takes CONNECT away
// from PUBLIC so only its owner and the users granted it can connect. It
// reports whether it made it.
func (s *server) ensureDatabase(ctx context.Context, name string) (bool, error) {
	if err := checkName("database", name); err != nil {
		return false, failText(err.Error() + ". Next: call again with such a name.")
	}
	conn, _, err := s.appConn(ctx, "")
	if err != nil {
		return false, err
	}
	defer closeConn(ctx, conn)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	id := pgx.Identifier{name}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+id); err != nil {
		if sqlState(err) == "42P04" { // made at the same moment by someone else
			return false, nil
		}
		return false, err
	}
	if _, err := conn.Exec(ctx, "REVOKE CONNECT, TEMPORARY ON DATABASE "+id+" FROM PUBLIC"); err != nil {
		return true, fmt.Errorf("database %s was created, but limiting who may connect failed: %w", name, err)
	}
	// The read-only tools may open it at once. Missing role (a main
	// computer on an older release): it gets CONNECT when its agent
	// makes the role.
	if _, err := conn.Exec(ctx, "GRANT CONNECT ON DATABASE "+id+" TO "+pgx.Identifier{pg.ReaderUser}.Sanitize()); err != nil && sqlState(err) != "42704" {
		return true, fmt.Errorf("database %s was created, but letting the read-only tools open it failed: %w", name, err)
	}
	return true, nil
}

// ---- create_app_user ----

// Access levels of create_app_user.
const (
	AccessOwner     = "owner"
	AccessReadWrite = "read_write"
	AccessReadOnly  = "read_only"
)

type createUserIn struct {
	Database      string `json:"database" jsonschema:"the database this user is for"`
	User          string `json:"user,omitempty" jsonschema:"the user's name (default: the database name with _app added)"`
	Access        string `json:"access,omitempty" jsonschema:"owner (default: may change tables; right for an ORM that runs migrations), read_write (data only) or read_only"`
	ResetPassword bool   `json:"reset_password,omitempty" jsonschema:"the user exists already: give it a new password (the old one stops working at once; update the env file)"`
	EnvVar        string `json:"env_var,omitempty" jsonschema:"the variable name the project reads (default DATABASE_URL)"`
}

type userOut struct {
	User     string  `json:"user"`
	Database string  `json:"database"`
	Access   string  `json:"access"`
	Created  bool    `json:"created"`
	Rights   string  `json:"rights"`
	Checked  string  `json:"login_checked"`
	Conn     connOut `json:"connection"`
	Message  string  `json:"message"`
}

func (s *server) createAppUser(ctx context.Context, in createUserIn) (*mcp.CallToolResult, any, error) {
	if err := s.needWrites("create_app_user"); err != nil {
		return nil, nil, err
	}
	o, err := s.makeUser(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(o)
}

func defaultUser(db string) string {
	u := db + "_app"
	if len(u) > 63 {
		u = db[:59] + "_app"
	}
	return u
}

func (s *server) makeUser(ctx context.Context, in createUserIn) (userOut, error) {
	var o userOut
	// The shared app database is allowed here (for read_write or
	// read_only users); a new database's name is checked by checkName.
	if in.Database != pg.AppDatabase {
		if err := checkName("database", in.Database); err != nil {
			return o, failText(err.Error() + ". Next: call list_databases for the names.")
		}
	} else if in.Access == "" || in.Access == AccessOwner {
		return o, fail("Database %s is shared by every app on this CoyoteDB, so no app user may own it. Next: call create_database for a database of the project's own, or use access read_write or read_only.", in.Database)
	}
	if in.User == "" {
		in.User = defaultUser(in.Database)
	}
	if err := checkName("user", in.User); err != nil {
		return o, failText(err.Error() + ". Next: call again with such a name.")
	}
	if in.Access == "" {
		in.Access = AccessOwner
	}
	rights, ok := map[string]string{
		AccessOwner:     "owns the database: may create, change and drop its tables and read and write all data in it; nothing in other databases",
		AccessReadWrite: "may read, add, change and delete rows in the tables of schema public (also tables made later); may not change tables; nothing in other databases",
		AccessReadOnly:  "may only read the tables of schema public (also tables made later); nothing in other databases",
	}[in.Access]
	if !ok {
		return o, fail("access must be owner, read_write or read_only, not %q. Next: call again with one of them.", in.Access)
	}
	envVar, err := checkEnvVar(in.EnvVar)
	if err != nil {
		return o, err
	}
	ci, err := s.b.ConnInfo(ctx)
	if err != nil {
		return o, err
	}
	if ci.Pending {
		return o, fail("The database is not ready yet: %s. Next: wait a few seconds and try again.", ci.Note)
	}
	password, err := generatePassword()
	if err != nil {
		return o, err
	}
	verifier, err := scramVerifier(password)
	if err != nil {
		return o, err
	}
	admin, err := s.b.Admin(ctx, in.Database)
	if err != nil {
		if sqlState(err) == "3D000" {
			return o, fail("There is no database named %q. Next: call create_database first.", in.Database)
		}
		return o, err
	}
	defer closeConn(ctx, admin)
	created, err := grantUser(ctx, admin, in.Database, in.User, in.Access, verifier, in.ResetPassword)
	if err != nil {
		return o, err
	}
	u, err := urlFor(ci.URL, in.User, password, in.Database)
	if err != nil {
		return o, err
	}
	o = userOut{User: in.User, Database: in.Database, Access: in.Access, Created: created, Rights: rights,
		Conn: s.connectionOut(u, in.User, in.Database, envVar, ci)}
	o.Message = fmt.Sprintf("Created user %s for database %s. Its password is only in this answer: write env_line into the env file now.", in.User, in.Database)
	if !created {
		o.Message = fmt.Sprintf("User %s got a new password; the old one no longer works. Update the env file with env_line now.", in.User)
	}
	// Log in once with it, the way the app will (client port, TLS).
	o.Checked = "yes: logged in through the client port over TLS"
	if err := checkLogin(ctx, u); err != nil {
		o.Checked = "no: " + s.plain(err)
	}
	return o, nil
}

// checkLogin logs in with u, retrying for a few seconds (a password change
// reaches the main node at once; a just-switched main node may take a
// moment).
func checkLogin(ctx context.Context, u string) error {
	cfg, err := pgx.ParseConfig(u)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		c, err := openApp(ctx, cfg)
		if err == nil {
			closeConn(ctx, c)
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// grantUser creates (or gives a new password to) user on database db with
// the given access, in one transaction, as the superuser on the main
// node's own PostgreSQL (the application role may not create roles). The
// password reaches PostgreSQL only as a SCRAM verifier, and statement
// logging is off for the transaction.
func grantUser(ctx context.Context, admin *pgx.Conn, db, user, access, verifier string, reset bool) (created bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tx, err := admin.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	for _, q := range []string{"SET LOCAL log_statement = 'none'", "SET LOCAL log_min_error_statement = 'panic'", "SET LOCAL lock_timeout = 15000"} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return false, err
		}
	}
	var exists bool
	var comment *string
	if err := tx.QueryRow(ctx, `SELECT true, shobj_description(oid, 'pg_authid') FROM pg_roles WHERE rolname = $1`, user).Scan(&exists, &comment); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var owner string
	if err := tx.QueryRow(ctx, `SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()`).Scan(&owner); err != nil {
		return false, err
	}
	r := pgx.Identifier{user}.Sanitize()
	d := pgx.Identifier{db}.Sanitize()
	app := pgx.Identifier{pg.AppUser}.Sanitize()
	lit := "'" + strings.ReplaceAll(verifier, "'", "''") + "'"
	switch {
	case exists && !reset:
		return false, fail("User %s already exists, and its password is not kept anywhere. Next: if the person agrees that the old password stops working, call again with reset_password: true and update the env file; or pick another user name.", user)
	case exists && (comment == nil || *comment != roleComment):
		return false, fail("User %s was not made by this tool, so its password is left alone. Next: pick another user name.", user)
	case exists:
		if _, err := tx.Exec(ctx, "ALTER ROLE "+r+" WITH PASSWORD "+lit); err != nil {
			return false, err
		}
	default:
		if access == AccessOwner && (db == pg.AppDatabase || db == "postgres") {
			return false, fail("Database %s is shared, so no app user may own it. Next: call create_database for a database of the project's own, or use access read_write.", db)
		}
		if _, err := tx.Exec(ctx, "CREATE ROLE "+r+" WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD "+lit); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, "COMMENT ON ROLE "+r+" IS '"+roleComment+"'"); err != nil {
			return false, err
		}
		qs := []string{"GRANT CONNECT, TEMPORARY ON DATABASE " + d + " TO " + r}
		switch access {
		case AccessOwner:
			// The app role stays able to manage it (it made the database,
			// and apply_migration acts as the owner).
			qs = append(qs,
				"ALTER DATABASE "+d+" OWNER TO "+r,
				"GRANT "+r+" TO "+app,
				"GRANT CONNECT, TEMPORARY ON DATABASE "+d+" TO "+app,
				"GRANT ALL ON ALL TABLES IN SCHEMA public TO "+r,
				"GRANT ALL ON ALL SEQUENCES IN SCHEMA public TO "+r,
				"ALTER DEFAULT PRIVILEGES FOR ROLE "+app+" IN SCHEMA public GRANT ALL ON TABLES TO "+r,
				"ALTER DEFAULT PRIVILEGES FOR ROLE "+app+" IN SCHEMA public GRANT ALL ON SEQUENCES TO "+r)
		case AccessReadWrite, AccessReadOnly:
			tablePriv, seqPriv := "SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT"
			if access == AccessReadOnly {
				tablePriv, seqPriv = "SELECT", "SELECT"
			}
			qs = append(qs,
				"GRANT USAGE ON SCHEMA public TO "+r,
				"GRANT "+tablePriv+" ON ALL TABLES IN SCHEMA public TO "+r,
				"GRANT "+seqPriv+" ON ALL SEQUENCES IN SCHEMA public TO "+r)
			for _, o := range uniq(owner, pg.AppUser) {
				oi := pgx.Identifier{o}.Sanitize()
				qs = append(qs,
					"ALTER DEFAULT PRIVILEGES FOR ROLE "+oi+" IN SCHEMA public GRANT "+tablePriv+" ON TABLES TO "+r,
					"ALTER DEFAULT PRIVILEGES FOR ROLE "+oi+" IN SCHEMA public GRANT "+seqPriv+" ON SEQUENCES TO "+r)
			}
		}
		for _, q := range qs {
			if _, err := tx.Exec(ctx, q); err != nil {
				return false, err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return !exists, nil
}

func uniq(xs ...string) []string {
	var out []string
	for _, x := range xs {
		dup := false
		for _, y := range out {
			dup = dup || x == y
		}
		if !dup {
			out = append(out, x)
		}
	}
	return out
}

// ---- apply_migration ----

type migrationIn struct {
	Database           string `json:"database" jsonschema:"the database to change"`
	SQL                string `json:"sql" jsonschema:"the migration: one or more SQL statements"`
	Description        string `json:"description,omitempty" jsonschema:"what it does, in a few words (for the person)"`
	ConfirmDestructive bool   `json:"confirm_destructive,omitempty" jsonschema:"set to true ONLY after the person said yes to deleting the data the refusal listed"`
	InTransaction      *bool  `json:"in_transaction,omitempty" jsonschema:"default true: all or nothing. false only for statements PostgreSQL cannot run in a transaction (CREATE INDEX CONCURRENTLY, VACUUM); then send one statement"`
}

type migrationOut struct {
	Database   string    `json:"database"`
	Applied    bool      `json:"applied"`
	AsUser     string    `json:"ran_as"`
	Statements []string  `json:"results"`
	Deleted    []Finding `json:"destructive_confirmed,omitempty"`
	Message    string    `json:"message"`
	TookMS     int64     `json:"took_ms"`
}

func (s *server) applyMigration(ctx context.Context, in migrationIn) (*mcp.CallToolResult, any, error) {
	if err := s.needWrites("apply_migration"); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(in.SQL) == "" {
		return nil, nil, fail("No SQL given. Next: pass the migration in sql.")
	}
	if in.Database == "" {
		return nil, nil, fail("No database given. Next: pass database (list_databases shows the names).")
	}
	findings, err := destructive(in.SQL)
	if err != nil {
		return nil, nil, fail("The SQL could not be read: %v. Next: fix it and try again.", err)
	}
	if len(findings) > 0 && !in.ConfirmDestructive {
		var b strings.Builder
		b.WriteString("Nothing was changed: this migration deletes data or does things that cannot be checked first:\n")
		for _, f := range findings {
			fmt.Fprintf(&b, "- %s: %s\n", f.Why, f.Statement)
		}
		b.WriteString("Next: show this list to the person and ask whether that is what they want. Offer make_backup first. Only if they say yes, call apply_migration again with confirm_destructive: true.")
		return nil, nil, failText(b.String())
	}
	inTx := in.InTransaction == nil || *in.InTransaction
	if inTx {
		if t, err := txControl(in.SQL); err == nil && t != "" {
			return nil, nil, fail("Nothing was changed: the SQL contains %s, and this tool runs the whole migration in one transaction itself. Next: remove BEGIN/COMMIT/ROLLBACK and send it again.", t)
		}
	}
	conn, _, err := s.appConn(ctx, in.Database)
	if err != nil {
		return nil, nil, err
	}
	defer closeConn(ctx, conn)
	start := time.Now()
	o := migrationOut{Database: in.Database, AsUser: pg.AppUser, Statements: []string{}}
	if in.ConfirmDestructive {
		o.Deleted = findings
	}
	ctx, cancel := context.WithTimeout(ctx, migrationTimeout+30*time.Second)
	defer cancel()
	// Objects belong to the database's owner: act as the owner when the
	// app role may (a user made with access owner).
	var owner string
	var member bool
	if err := conn.QueryRow(ctx, `SELECT pg_get_userbyid(datdba), pg_has_role(datdba, 'MEMBER') FROM pg_database WHERE datname = current_database()`).Scan(&owner, &member); err != nil {
		return nil, nil, err
	}
	setRole := ""
	if owner != pg.AppUser && member {
		setRole = "SET LOCAL ROLE " + pgx.Identifier{owner}.Sanitize() + "; "
		o.AsUser = owner
	}
	pc := conn.PgConn()
	limits := fmt.Sprintf("SET LOCAL statement_timeout = %d; SET LOCAL lock_timeout = %d; ", migrationTimeout.Milliseconds(), migrationLock.Milliseconds())
	if inTx {
		if _, err := pc.Exec(ctx, "BEGIN; "+limits+setRole).ReadAll(); err != nil {
			return nil, nil, err
		}
		results, err := pc.Exec(ctx, in.SQL).ReadAll()
		if err != nil {
			_, _ = pc.Exec(context.WithoutCancel(ctx), "ROLLBACK").ReadAll()
			return nil, nil, migrationErr(err, true)
		}
		if _, err := pc.Exec(ctx, "COMMIT").ReadAll(); err != nil {
			return nil, nil, migrationErr(err, true)
		}
		for _, r := range results {
			o.Statements = append(o.Statements, r.CommandTag.String())
		}
		o.Message = "Applied, all in one transaction."
	} else {
		pre := strings.ReplaceAll(limits, "LOCAL ", "")
		if setRole != "" {
			pre += "SET ROLE " + pgx.Identifier{owner}.Sanitize() + "; "
		}
		if _, err := pc.Exec(ctx, pre).ReadAll(); err != nil {
			return nil, nil, err
		}
		results, err := pc.Exec(ctx, in.SQL).ReadAll()
		if err != nil {
			return nil, nil, migrationErr(err, false)
		}
		for _, r := range results {
			o.Statements = append(o.Statements, r.CommandTag.String())
		}
		o.Message = "Applied without a surrounding transaction."
	}
	o.Applied = true
	o.TookMS = time.Since(start).Milliseconds()
	o.Message += " The copies receive it by normal replication. Next: call inspect_schema to check the result."
	return jsonResult(o)
}

func migrationErr(err error, inTx bool) error {
	nothing := "Nothing was changed: the whole migration was rolled back."
	if !inTx {
		nothing = "It ran without a transaction, so statements before the failing one may have been applied; call inspect_schema to see what is there now."
	}
	switch sqlState(err) {
	case "25001":
		return fail("%s A statement in it cannot run inside a transaction (%s). Next: send that statement alone with in_transaction: false.", nothing, dbMessage(err))
	case "55P03":
		return fail("%s A table it changes is in use by the app right now, and the lock did not come within %s. Next: try again in a moment, or when the app is quieter.", nothing, migrationLock)
	case "57014":
		return fail("%s It took longer than %s and was stopped. Next: split it into smaller steps.", nothing, migrationTimeout)
	case "42501":
		return fail("%s The app user is not allowed to do this (%s). Next: change only tables of a database the app user or its project user owns.", nothing, dbMessage(err))
	}
	if sqlState(err) != "" {
		return fail("%s The database said: %s Next: fix the SQL and try again.", nothing, dbMessage(err))
	}
	return fail("%s The connection broke (the computers may be switching the main computer). Next: call status, then inspect_schema to see whether it was applied, and try again if not.", nothing)
}

// ---- make_backup ----

type backupIn struct{}

func (s *server) makeBackup(ctx context.Context, _ backupIn) (*mcp.CallToolResult, any, error) {
	if err := s.needWrites("make_backup"); err != nil {
		return nil, nil, err
	}
	r, err := s.b.BackupNow(ctx)
	if err != nil {
		var ae *control.APIError
		if errors.As(err, &ae) && ae.Code == "backups_off" {
			return nil, nil, fail("No backup was made: backups are not set up for this database. Next: the person runs `%s backup on` (it asks where backups go), then try again.", brand.Command)
		}
		return nil, nil, err
	}
	return jsonResult(map[string]any{
		"message": r.Message,
		"nodes":   r.Nodes,
		"next":    fmt.Sprintf("It takes a few minutes for most databases; the database keeps running. `%s backup` shows when it is done.", brand.Command),
	})
}
