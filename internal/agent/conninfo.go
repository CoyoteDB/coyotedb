package agent

import (
	"context"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/pg"
	"coyotedb.com/coyote/internal/proxy"
)

// ConnInfo is how applications connect: the application role, over TLS,
// through any data node's client port (the proxy sends them to the main
// node). It holds a password: the control API is local and token-protected,
// and the CLI prints it only on request.
type ConnInfo struct {
	URL      string   `json:"url"`            // postgresql://app:…@h1:5432,h2:5432/app?…
	Hosts    []string `json:"hosts"`          // host:port, this node first
	User     string   `json:"user"`           // pg.AppUser
	Database string   `json:"database"`       // pg.AppDatabase
	Password string   `json:"password"`       //
	CAFile   string   `json:"ca_file"`        // the cluster CA certificate (PEM) on this machine
	Note     string   `json:"note,omitempty"` // e.g. "the application role is being set up"
	// CANote: a plain warning about CAFile's path (Windows, a folder name
	// psql/libpq cannot open there; D50).
	CANote  string `json:"ca_note,omitempty"`
	Pending bool   `json:"pending,omitempty"` // no password yet
}

// caFile is the cluster CA certificate, written so clients on this machine
// can verify the servers (sslrootcert). It is public.
func (a *Agent) caFile() string { return filepath.Join(a.node.StateDir, "ca.crt") }

func (a *Agent) writeCAFile(st cluster.State) error {
	if len(st.CA.CertDER) == 0 {
		return nil
	}
	want := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: st.CA.CertDER})
	if b, err := os.ReadFile(a.caFile()); err == nil && string(b) == string(want) {
		return nil
	}
	return pg.WriteFileDurable(a.caFile(), want, 0o644)
}

// clientHosts lists every data node's addresses with its client port, this
// node first (nearest), then by name.
func clientHosts(st cluster.State, self string) []string {
	ids := make([]string, 0, len(st.Members))
	for id, m := range st.Members {
		if m.Role == cluster.RoleData && m.ClientPort > 0 {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(x, y string) int {
		switch {
		case x == self:
			return -1
		case y == self:
			return 1
		}
		return strings.Compare(st.Members[x].Name, st.Members[y].Name)
	})
	var out []string
	for _, id := range ids {
		m := st.Members[id]
		for _, ad := range m.Addresses {
			if h, _, err := net.SplitHostPort(ad); err == nil && h != "" {
				hp := net.JoinHostPort(h, strconv.Itoa(m.ClientPort))
				if !slices.Contains(out, hp) {
					out = append(out, hp)
				}
			}
		}
	}
	return out
}

// AppURL builds the libpq URL: every host, TLS with the server verified
// against the cluster CA, and target_session_attrs=read-write so a client
// whose first host is unreachable moves on to the next. lease is the
// cluster's main-node lease (0: the default); the timeouts follow it
// (appConnectTimeout, AppTCPUserTimeout; D75).
func AppURL(hosts []string, password, caFile string, lease time.Duration) string {
	return clientURL(pg.AppUser, password, "read-write", hosts, caFile, lease)
}

// ReaderURL is AppURL for the coding agents' read-only role
// (pg.ReaderUser, D77). Its sessions are read-only by default
// (default_transaction_read_only), which target_session_attrs=read-write
// would take for a copy, so it asks for the primary instead.
func ReaderURL(hosts []string, password, caFile string, lease time.Duration) string {
	return clientURL(pg.ReaderUser, password, "primary", hosts, caFile, lease)
}

// WithHostsAndCA is u, a URL AppURL made, with other hosts and another
// sslrootcert; every other part (user, password, database, the timeouts
// the agent chose, D75) stays exactly as it is. `coyote conninfo` in a
// container uses it for an app outside the container (D87).
func WithHostsAndCA(u string, hosts []string, caFile string) (string, error) {
	const scheme = "postgresql://"
	rest, ok := strings.CutPrefix(u, scheme)
	at := strings.Index(rest, "@") // the password is escaped: no '@' or '/' in it
	if !ok || at < 0 {
		return "", fmt.Errorf("not a connection string of this program")
	}
	slash := strings.Index(rest[at:], "/")
	q := strings.Index(rest, "?")
	if slash < 0 || q < 0 {
		return "", fmt.Errorf("not a connection string of this program")
	}
	query := strings.Split(rest[q+1:], "&")
	found := false
	for i, kv := range query {
		if strings.HasPrefix(kv, "sslrootcert=") {
			query[i], found = "sslrootcert="+readableQueryValue(caFile), true
		}
	}
	if !found {
		return "", fmt.Errorf("the connection string names no certificate")
	}
	return scheme + rest[:at+1] + strings.Join(hosts, ",") + rest[at+slash:q] + "?" + strings.Join(query, "&"), nil
}

// queryEscape escapes a value for a libpq URL: libpq decodes only %XX in
// a URI, never '+', so spaces (a data folder under "Application Support")
// must be %20.
func queryEscape(v string) string { return strings.ReplaceAll(url.QueryEscape(v), "+", "%20") }

// readableQueryValue is queryEscape with '/' and ':' left as they are, as
// the control panel writes the certificate path (dashboard
// src/lib/snippets.ts queryValue), so `coyote conninfo` in a container and
// the panel's Connect page print the same string (D89). Both are legal in
// a URI query; libpq and pgx read them as written.
func readableQueryValue(v string) string {
	return strings.NewReplacer("%2F", "/", "%2f", "/", "%3A", ":", "%3a", ":").Replace(queryEscape(v))
}

func clientURL(user, password, target string, hosts []string, caFile string, lease time.Duration) string {
	u := url.URL{Scheme: "postgresql", User: url.UserPassword(user, password), Path: "/" + pg.AppDatabase}
	u.Host = strings.Join(hosts, ",")
	u.RawQuery = "sslmode=verify-full&sslrootcert=" + queryEscape(caFile) + "&target_session_attrs=" + target +
		"&connect_timeout=" + strconv.Itoa(appConnectTimeout(lease)) +
		"&tcp_user_timeout=" + strconv.FormatInt(AppTCPUserTimeout.Milliseconds(), 10)
	return u.String()
}

// appConnectTimeout is the URL's connect_timeout in seconds: as long as a
// client port holds a new connection while there is no main node
// (proxy.HoldLeases leases, D64), so a client on one live host waits
// through a failover instead of giving up first. libpq and pgx apply it to
// each host in turn, over the whole attempt (TCP, TLS, sign-in), so a host
// that never answers costs at most this long before the next is tried.
func appConnectTimeout(lease time.Duration) int {
	if lease <= 0 {
		lease = proxy.DefaultLease
	}
	hold := proxy.HoldLeases * lease
	return int((hold + time.Second - 1) / time.Second)
}

// AppTCPUserTimeout is the URL's tcp_user_timeout: libpq closes a
// connection whose sent data has gone unacknowledged this long (the node
// it is connected to lost power or its network), instead of waiting for
// the system's own limit (about 15 minutes on Linux); on Linux it also
// bounds the wait for an unanswered connection attempt. Where the system
// lacks the option (macOS, Windows), libpq ignores it. Drivers that do not
// know it (pgx) pass it to the server as the session setting of the same
// name, which only applies to the server's own local socket (a macOS or
// Windows server logs that it is not supported): harmless. A connection
// held by a client port is not cut by it (its bytes are acknowledged);
// connect_timeout bounds that wait. keepalives_* are not in the URL: no server setting has those names, so
// such a driver would make the server refuse the connection.
const AppTCPUserTimeout = 10 * time.Second

func (a *Agent) connInfo() ConnInfo {
	st := a.cn.State()
	ci := ConnInfo{Hosts: clientHosts(st, a.cn.ID()), User: pg.AppUser, Database: pg.AppDatabase, CAFile: a.caFile()}
	ci.CANote = caPathNote(runtime.GOOS, ci.CAFile)
	if st.PGSecrets == nil || st.PGSecrets.App == "" {
		ci.Pending = true
		ci.Note = "the app's user is not set up yet; it is made once the main computer is running"
		return ci
	}
	ci.Password = st.PGSecrets.App
	ci.URL = AppURL(ci.Hosts, ci.Password, ci.CAFile, st.Settings.LeaseDuration)
	return ci
}

// caPathNote: on Windows, psql and other programs built on libpq open the
// sslrootcert file with the system's narrow (code page) file functions, so
// a path with letters outside plain ASCII may not open there ("root
// certificate file ... does not exist", seen on Windows). Programs not
// built on libpq (Node, Java, .NET, Go) read it fine. The URL keeps the
// true path (rewriting it would break those); the person is told what to
// do instead.
func caPathNote(goos, caFile string) string {
	if goos != "windows" {
		return ""
	}
	for _, r := range caFile {
		if r > 0x7e {
			return fmt.Sprintf("The certificate's folder name has letters that psql and other libpq-based programs on Windows may not open. "+
				"If they say the root certificate file does not exist, copy %s to a folder with a plain name (for example C:\\coyote\\ca.crt) and set sslrootcert to that path.", caFile)
		}
	}
	return ""
}

func (a *Agent) apiConnInfo(w http.ResponseWriter, r *http.Request) {
	control.WriteJSON(w, http.StatusOK, a.connInfo())
}

// readerInfo is connInfo for the coding agents' read-only role (D77). Its
// password is derived from the superuser password (pg.ReaderPassword), so
// every member can give it without asking the main computer; whether the
// role exists there yet (a main computer still on an older release) shows
// only when the login is tried.
func (a *Agent) readerInfo() ConnInfo {
	st := a.cn.State()
	ci := ConnInfo{Hosts: clientHosts(st, a.cn.ID()), User: pg.ReaderUser, Database: pg.AppDatabase, CAFile: a.caFile()}
	ci.CANote = caPathNote(runtime.GOOS, ci.CAFile)
	if st.PGSecrets == nil || st.PGSecrets.Superuser == "" {
		ci.Pending = true
		ci.Note = "the database is not set up yet; it is made once the main computer is running"
		return ci
	}
	ci.Password = pg.ReaderPassword(st.PGSecrets.Superuser)
	ci.URL = ReaderURL(ci.Hosts, ci.Password, ci.CAFile, st.Settings.LeaseDuration)
	return ci
}

// apiReaderInfo is GET /v1/conninfo/reader: the connection `coyote mcp`
// uses for everything that only reads. Bearer token only.
func (a *Agent) apiReaderInfo(w http.ResponseWriter, r *http.Request) {
	control.WriteJSON(w, http.StatusOK, a.readerInfo())
}

// apiNewAppPassword gives the application role a new random password. The
// main node applies it within a few seconds; existing sessions stay up.
func (a *Agent) apiNewAppPassword(w http.ResponseWriter, r *http.Request) {
	if st := a.cn.State(); st.PGSecrets == nil {
		control.WriteError(w, http.StatusConflict, "not_ready", "there is no database yet")
		return
	}
	pw, err := pg.GeneratePassword()
	if err != nil {
		apiErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if _, err := a.cn.Apply(ctx, &cluster.SetAppPassword{Password: pw}); err != nil {
		apiErr(w, fmt.Errorf("could not change the password (the computers must be able to agree: is the main computer running?): %w", err))
		return
	}
	// Committed; this node's copy of the state may lag by a moment.
	ci := a.connInfo()
	ci.Pending, ci.Note, ci.Password = false, "", pw
	ci.CANote = caPathNote(runtime.GOOS, ci.CAFile)
	ci.URL = AppURL(ci.Hosts, pw, ci.CAFile, a.cn.State().Settings.LeaseDuration)
	control.WriteJSON(w, http.StatusOK, ci)
}
