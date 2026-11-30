package pg

import "testing"

// The reason a failed pg_basebackup gives, for the one-line "Problem (will
// retry)" text (finding P1), with nothing secret in it.
func TestToolErrorLine(t *testing.T) {
	cases := []struct{ name, tail, want string }{
		// Real output of pg_basebackup 18.7 -X stream against a server
		// with no sender left for its WAL stream (2026-11-30).
		{"too many senders",
			"pg_basebackup: initiating base backup, waiting for checkpoint to complete\n" +
				"pg_basebackup: checkpoint completed\n" +
				"pg_basebackup: write-ahead log start point: 0/2000028 on timeline 1\n" +
				"pg_basebackup: starting background WAL receiver\n" +
				"pg_basebackup: error: connection to server at \"127.0.0.1\", port 55491 failed: FATAL:  number of requested standby connections exceeds \"max_wal_senders\" (currently 1)\n" +
				"pg_basebackup: removing data directory \"/x/pgdata.clone-tmp\"",
			"connection to server at \"127.0.0.1\", port 55491 failed: FATAL: number of requested standby connections exceeds \"max_wal_senders\" (currently 1)"},
		{"a consequence printed first",
			"pg_basebackup: error: could not initiate base backup: FATAL:  terminating connection due to administrator command\n" +
				"pg_basebackup: error: connection to server at \"127.0.0.1\", port 1 failed: FATAL:  number of requested standby connections exceeds \"max_wal_senders\" (currently 10)",
			"connection to server at \"127.0.0.1\", port 1 failed: FATAL: number of requested standby connections exceeds \"max_wal_senders\" (currently 10)"},
		{"only a consequence", "pg_basebackup: error: could not initiate base backup: FATAL:  terminating connection due to administrator command",
			"could not initiate base backup: FATAL: terminating connection due to administrator command"},
		{"no error line", "12/34 kB (35%), 0/1 tablespace\npg_basebackup: removing data directory", ""},
		{"password masked", "pg_basebackup: error: connection failed: password=hunter2 user=x", "connection failed: password=*** user=x"},
		{"quoted secret masked", "psql: error: secret: 'abc def' left", "secret: *** left"},
		{"invite code masked", "x: error: bad code coyote-gezdgnbvgy3tqojqgezdgnbvgy3tqojq here", "bad code *** here"},
		{"server FATAL without prefix", "FATAL:  the database system is starting up", "FATAL: the database system is starting up"},
	}
	for _, c := range cases {
		if got := toolErrorLine(c.tail); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
}
