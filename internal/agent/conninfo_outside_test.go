package agent

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/pg"
)

// WithHostsAndCA (D87) changes only the hosts and the certificate path of
// AppURL's string: user, password, database and every timeout stay as the
// agent chose them.
func TestWithHostsAndCA(t *testing.T) {
	pw := "p@ss/w:rd?&"
	in := AppURL([]string{"node1:5432", "node2:5432", "node3:5432"}, pw, "/data/coyote/ca.crt", 20*time.Second)
	out, err := WithHostsAndCA(in, []string{"127.0.0.1:5432", "127.0.0.1:5433"}, "./coyote-ca.crt")
	if err != nil {
		t.Fatal(err)
	}
	// The path as the panel writes it ('/' readable, D89); the rest as AppURL.
	want := strings.Replace(AppURL([]string{"127.0.0.1:5432", "127.0.0.1:5433"}, pw, "./coyote-ca.crt", 20*time.Second), "sslrootcert=.%2Fcoyote-ca.crt", "sslrootcert=./coyote-ca.crt", 1)
	if out != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
	// Read back as a driver would: the password and the path survive.
	q := out[strings.Index(out, "?")+1:]
	vals, err := url.ParseQuery(q)
	if err != nil || vals.Get("sslrootcert") != "./coyote-ca.crt" || vals.Get("connect_timeout") != "60" {
		t.Fatalf("query %q: %v %v", q, vals, err)
	}
	if !strings.Contains(out, "@127.0.0.1:5432,127.0.0.1:5433/"+pg.AppDatabase+"?") {
		t.Fatalf("hosts: %s", out)
	}
	for _, bad := range []string{"", "postgres://x@h/db?a=b", "postgresql://h/db?sslmode=verify-full", "postgresql://u@h/db?sslmode=require"} {
		if _, err := WithHostsAndCA(bad, []string{"h:1"}, "x"); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
