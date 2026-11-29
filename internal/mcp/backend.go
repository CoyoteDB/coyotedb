package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/pg"
)

// Backend is what the MCP server needs from this computer's CoyoteDB: the
// running agent (over the local control channel) and, for creating users
// only, this computer's own PostgreSQL when it is the main node.
type Backend interface {
	// Status is GET /v1/status.
	Status(ctx context.Context) (agent.Status, error)
	// ConnInfo is GET /v1/conninfo: the application role's connection.
	ConnInfo(ctx context.Context) (agent.ConnInfo, error)
	// ReaderInfo is GET /v1/conninfo/reader: the connection of the
	// read-only role every read-only tool uses (pg.ReaderUser, D77).
	// ErrOldAgent when the running agent predates it.
	ReaderInfo(ctx context.Context) (agent.ConnInfo, error)
	// BackupNow is POST /v1/backups.
	BackupNow(ctx context.Context) (agent.BackupNowResult, error)
	// Admin opens the superuser on this computer's own PostgreSQL
	// (127.0.0.1, never the network), only while this computer is the
	// main node; else ErrNotMain (with the main node's name) or
	// ErrNoLocalDB.
	Admin(ctx context.Context, database string) (*pgx.Conn, error)
}

// Errors a Backend returns; the tools turn them into plain words.
var (
	// ErrNotMember: this computer's data folder is not in a cluster.
	ErrNotMember = errors.New("not a cluster member")
	// ErrNoLocalDB: this computer keeps no database (a witness).
	ErrNoLocalDB = errors.New("no database on this computer")
	// ErrOldAgent: the running agent is an older release than this
	// program and lacks a route it needs.
	ErrOldAgent = errors.New("the running agent is an older release")
)

// NotMainError says which computer is the main node now.
type NotMainError struct{ Main string }

func (e *NotMainError) Error() string {
	if e.Main == "" {
		return "no computer is the main one right now"
	}
	return "this computer is not the main computer (" + e.Main + " is)"
}

// LocalBackend is the Backend of a data folder on this computer.
type LocalBackend struct {
	Node        pg.Node
	ControlPort int // 0: from control.json
	// ServiceInstalled: the background service runs this folder (for the
	// "start it" sentence).
	ServiceInstalled bool
}

func (b *LocalBackend) member() bool {
	has, err := cluster.HasState(filepath.Join(b.Node.StateDir, "cluster"))
	return err == nil && has
}

func (b *LocalBackend) do(ctx context.Context, method, path string, in, out any) error {
	if !b.member() {
		return ErrNotMember
	}
	// A new client per call: the agent may have restarted on another port.
	c, err := control.NewClient(b.Node.StateDir, b.ControlPort)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return c.Do(ctx, method, path, in, out)
}

// Status implements Backend.
func (b *LocalBackend) Status(ctx context.Context) (agent.Status, error) {
	var s agent.Status
	err := b.do(ctx, http.MethodGet, "/status", nil, &s)
	return s, err
}

// ConnInfo implements Backend.
func (b *LocalBackend) ConnInfo(ctx context.Context) (agent.ConnInfo, error) {
	var ci agent.ConnInfo
	err := b.do(ctx, http.MethodGet, "/conninfo", nil, &ci)
	return ci, err
}

// ReaderInfo implements Backend.
func (b *LocalBackend) ReaderInfo(ctx context.Context) (agent.ConnInfo, error) {
	var ci agent.ConnInfo
	err := b.do(ctx, http.MethodGet, "/conninfo/reader", nil, &ci)
	var ae *control.APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return ci, ErrOldAgent
	}
	return ci, err
}

// BackupNow implements Backend.
func (b *LocalBackend) BackupNow(ctx context.Context) (agent.BackupNowResult, error) {
	var r agent.BackupNowResult
	err := b.do(ctx, http.MethodPost, "/backups", struct{}{}, &r)
	return r, err
}

// Admin implements Backend. Like `coyote migrate` (D47), the superuser
// logs in only on this computer's own PostgreSQL over 127.0.0.1 (rule
// 11), and only while the cluster names this computer the main node and
// its PostgreSQL runs read-write.
func (b *LocalBackend) Admin(ctx context.Context, database string) (*pgx.Conn, error) {
	st, err := b.Status(ctx)
	if err != nil {
		return nil, err
	}
	if st.Cluster.PrimaryID == "" {
		return nil, &NotMainError{}
	}
	if st.Cluster.PrimaryID != st.Self {
		return nil, &NotMainError{Main: st.Cluster.PrimaryName}
	}
	if _, err := b.Node.ReadInfo(); err != nil {
		return nil, ErrNoLocalDB
	}
	conn, err := b.Node.ConnectDB(ctx, database)
	if err != nil {
		return nil, fmt.Errorf("log in to this computer's PostgreSQL: %w", err)
	}
	var standby bool
	if err := conn.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&standby); err != nil || standby {
		_ = conn.Close(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		return nil, &NotMainError{Main: st.Cluster.PrimaryName}
	}
	return conn, nil
}

// startHint is the command that starts this computer's node.
func (b *LocalBackend) startHint() string {
	if b.ServiceInstalled {
		return brand.Command + " service start"
	}
	return brand.Command + " up --data-dir " + quote(b.Node.StateDir)
}

func quote(s string) string {
	for _, r := range s {
		if r == ' ' || r == '\t' {
			return `"` + s + `"`
		}
	}
	return s
}

// appConfig parses a connection string from the agent (the application
// role's or the reader's) for database db.
func appConfig(ci agent.ConnInfo, db string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(ci.URL)
	if err != nil {
		return nil, fmt.Errorf("read the connection string: %w", err)
	}
	if db != "" {
		cfg.Database = db // the fallback hosts share it
	}
	cfg.RuntimeParams["application_name"] = brand.Command + "-mcp"
	return cfg, nil
}

// urlFor returns u with user, password and database replaced (empty keeps
// them).
func urlFor(raw, user, password, db string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if user != "" {
		u.User = url.UserPassword(user, password)
	}
	if db != "" {
		u.Path = "/" + db
	}
	return u.String(), nil
}

// singleHost returns u with only its first host and no
// target_session_attrs (for drivers that take one host).
func singleHost(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	u.Host, _, _ = strings.Cut(u.Host, ",")
	u.RawQuery = removeParam(u.RawQuery, "target_session_attrs")
	return u.String(), nil
}

// removeParam drops key from a raw query, keeping the others' encoding
// (libpq needs %20, never '+').
func removeParam(raw, key string) string {
	out := ""
	for raw != "" {
		var part string
		part, raw, _ = strings.Cut(raw, "&")
		if part == key || len(part) > len(key) && part[:len(key)+1] == key+"=" {
			continue
		}
		if out != "" {
			out += "&"
		}
		out += part
	}
	return out
}
