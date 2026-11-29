package agent

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/proxy"
)

func TestClientHostsAndAppURL(t *testing.T) {
	st := cluster.State{Members: map[string]cluster.Member{
		"s": {ID: "s", Name: "zeta", Role: cluster.RoleData, ClientPort: 5432, Addresses: []string{"100.64.0.9:7481", "10.0.0.9:7481"}},
		"x": {ID: "x", Name: "alpha", Role: cluster.RoleData, ClientPort: 6432, Addresses: []string{"[fd7a::1]:7481"}},
		"w": {ID: "w", Name: "wit", Role: cluster.RoleWitness, Addresses: []string{"10.0.0.7:7481"}},
		"n": {ID: "n", Name: "new", Role: cluster.RoleData, Addresses: []string{"10.0.0.8:7481"}}, // no client port yet
	}}
	got := clientHosts(st, "s")
	want := []string{"100.64.0.9:5432", "10.0.0.9:5432", "[fd7a::1]:6432"}
	if !slices.Equal(got, want) {
		t.Fatalf("hosts %v, want %v", got, want)
	}
	u := AppURL(got, "pw/+x", "/Library/Application Support/CoyoteDB/ca.crt", 0)
	if !strings.Contains(u, "sslrootcert=%2FLibrary%2FApplication%20Support%2FCoyoteDB%2Fca.crt") {
		t.Fatalf("space must be %%20 (libpq does not decode '+'): %s", u)
	}
	pu, err := url.Parse(AppURL([]string{"10.0.0.9:5432"}, "pw/+x", "/ca.crt", 0))
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := pu.User.Password(); pw != "pw/+x" || pu.User.Username() != "app" || pu.Path != "/app" {
		t.Fatalf("user %v path %s", pu.User, pu.Path)
	}
	for _, q := range []string{"sslmode=verify-full", "target_session_attrs=read-write"} {
		if !strings.Contains(u, q) {
			t.Fatalf("missing %s: %s", q, u)
		}
	}
}

// The URL's timeouts (D75): connect_timeout as long as the client port
// holds a new connection (3 leases), tcp_user_timeout 10 s, and nothing a
// driver that forwards unknown keys to the server (pgx) would make the
// server refuse.
func TestAppURLTimeouts(t *testing.T) {
	const base = "postgresql://app:pw@10.0.0.1:5432,10.0.0.2:5432/app?sslmode=verify-full&sslrootcert=%2Fca.crt&target_session_attrs=read-write"
	for _, c := range []struct {
		lease time.Duration
		want  string
	}{
		{0, "&connect_timeout=30&tcp_user_timeout=10000"},                       // the default lease, 10 s
		{10 * time.Second, "&connect_timeout=30&tcp_user_timeout=10000"},        // D33
		{20 * time.Second, "&connect_timeout=60&tcp_user_timeout=10000"},        // follows the lease
		{3500 * time.Millisecond, "&connect_timeout=11&tcp_user_timeout=10000"}, // rounded up, never shorter than the hold
	} {
		if got := AppURL([]string{"10.0.0.1:5432", "10.0.0.2:5432"}, "pw", "/ca.crt", c.lease); got != base+c.want {
			t.Errorf("lease %s:\n got %s\nwant %s", c.lease, got, base+c.want)
		}
	}
	if got, hold := appConnectTimeout(0), proxy.HoldLeases*proxy.DefaultLease; time.Duration(got)*time.Second < hold {
		t.Errorf("connect_timeout %d s is shorter than the client port's hold %s", got, hold)
	}
	q, err := url.ParseQuery(strings.SplitN(AppURL([]string{"h:1"}, "pw", "/ca.crt", 0), "?", 2)[1])
	if err != nil {
		t.Fatal(err)
	}
	// Every key is one libpq knows; the ones pgx does not handle itself
	// must be PostgreSQL server settings, or the server refuses the session.
	libpq := map[string]bool{"sslmode": true, "sslrootcert": true, "target_session_attrs": true, "connect_timeout": true, "tcp_user_timeout": true}
	for k := range q {
		if !libpq[k] {
			t.Errorf("URL key %q: not checked against the drivers (libpq and pgx): add it to this list only after both accept it", k)
		}
		if strings.HasPrefix(k, "keepalives") {
			t.Errorf("URL key %q: pgx would send it to the server, which refuses it", k)
		}
	}
}

func TestPortInUseOffersNextFree(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	msg := portInUseMessage(port)
	if !strings.Contains(msg, "Port "+strconv.Itoa(port)+",") || !strings.Contains(msg, "is already in use") || !strings.Contains(msg, "--client-port ") {
		t.Fatalf("message: %s", msg)
	}
}

func TestReadServiceRequest(t *testing.T) {
	dir := t.TempDir()
	if _, err := readServiceRequest(dir); !os.IsNotExist(err) {
		t.Fatalf("no file: %v", err)
	}
	for body, ok := range map[string]bool{
		`{"mode":"join","invite":"coyote-x"}`: true,
		`{"mode":"up"}`:                       true,
		`{"mode":"join"}`:                     false,
		`{"mode":"bootstrap"}`:                false,
		`nonsense`:                            false,
	} {
		if err := os.WriteFile(ServiceRequestPath(dir), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := readServiceRequest(dir)
		if (err == nil) != ok {
			t.Errorf("%s: err %v", body, err)
		}
		if _, err := os.Stat(filepath.Join(dir, ServiceRequestFile)); !os.IsNotExist(err) {
			t.Errorf("%s: the request (it may hold an invite code) was not removed", body)
		}
	}
}

// GET /v1/connection carries the same timeouts as AppURL (D75), so the
// control panel's strings match `coyote conninfo`.
func TestConnectionViewTimeouts(t *testing.T) {
	for _, lease := range []time.Duration{0, 10 * time.Second, 20 * time.Second, 3500 * time.Millisecond} {
		ct, tu := connTimeouts(lease)
		q, err := url.ParseQuery(strings.SplitN(AppURL([]string{"h:1"}, "pw", "/ca.crt", lease), "?", 2)[1])
		if err != nil {
			t.Fatal(err)
		}
		if q.Get("connect_timeout") != strconv.Itoa(ct) || q.Get("tcp_user_timeout") != strconv.FormatInt(tu, 10) {
			t.Errorf("lease %s: view %d s / %d ms, URL %s / %s", lease, ct, tu, q.Get("connect_timeout"), q.Get("tcp_user_timeout"))
		}
	}
}
