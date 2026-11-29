package mcp

import (
	"strings"
	"testing"
)

func TestDestructive(t *testing.T) {
	cases := []struct {
		sql  string
		want []string // a word of each finding's reason, in order
	}{
		{"CREATE TABLE t (id int PRIMARY KEY)", nil},
		{"INSERT INTO t VALUES (1)", nil},
		{"DELETE FROM t WHERE id = 1", nil},
		{"UPDATE t SET a = 1 WHERE id = 2", nil},
		{"DROP TABLE t", []string{"drops"}},
		{"drop index if exists i", []string{"drops"}},
		{"TRUNCATE t", []string{"every row"}},
		{"DELETE FROM t", []string{"DELETE without WHERE"}},
		{"delete from t;", []string{"DELETE without WHERE"}},
		{"UPDATE t SET a = 1", []string{"UPDATE without WHERE"}},
		{"WITH gone AS (DELETE FROM t RETURNING *) SELECT count(*) FROM gone", []string{"DELETE without WHERE"}},
		{"WITH gone AS (DELETE FROM t WHERE id > 5 RETURNING *) SELECT count(*) FROM gone", nil},
		{"WITH x AS (SELECT 1) UPDATE t SET a = 1", []string{"UPDATE without WHERE"}},
		{"UPDATE t SET a = (SELECT max(b) FROM u WHERE u.id = 1)", []string{"UPDATE without WHERE"}},
		{"ALTER TABLE t DROP COLUMN c", []string{"column"}},
		{"ALTER TABLE t DROP c", []string{"column"}},
		{"ALTER TABLE t ALTER COLUMN c DROP NOT NULL", nil},
		{"ALTER TABLE t ALTER COLUMN c DROP DEFAULT", nil},
		{"ALTER TABLE t DROP CONSTRAINT t_fk", nil},
		{"ALTER TABLE t ADD COLUMN d int", nil},
		{"CREATE TABLE o (id int, c int REFERENCES t ON DELETE CASCADE ON UPDATE CASCADE)", nil},
		{"INSERT INTO t VALUES (1) ON CONFLICT (id) DO UPDATE SET a = 2", nil},
		{"SELECT * FROM t FOR UPDATE", nil},
		{"GRANT SELECT, UPDATE, DELETE ON t TO u", nil},
		{"CREATE TRIGGER x BEFORE DELETE ON t FOR EACH ROW EXECUTE FUNCTION f()", nil},
		{"CREATE FUNCTION f() RETURNS void LANGUAGE sql AS $$ DELETE FROM t $$", nil},
		{"CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql AS $body$ BEGIN DROP TABLE t; END $body$", nil},
		{"DO $$ BEGIN DELETE FROM t; END $$", []string{"code block"}},
		{"CALL cleanup()", []string{"procedure"}},
		{"INSERT INTO t VALUES ('DROP TABLE t; DELETE FROM t')", nil},
		{`INSERT INTO "DROP" VALUES (1)`, nil},
		{"-- DROP TABLE t\nSELECT 1", nil},
		{"/* DROP TABLE t; /* nested */ still comment */ SELECT 1", nil},
		{"INSERT INTO t VALUES (E'it\\'s; DROP TABLE t')", nil},
		{"CREATE TABLE a (id int); DROP TABLE b; DELETE FROM c", []string{"drops", "DELETE without WHERE"}},
		{"EXPLAIN ANALYZE DELETE FROM t", []string{"DELETE without WHERE"}},
	}
	for _, c := range cases {
		got, err := destructive(c.sql)
		if err != nil {
			t.Fatalf("%q: %v", c.sql, err)
		}
		if len(got) != len(c.want) {
			t.Errorf("%q: got %d findings %+v, want %d", c.sql, len(got), got, len(c.want))
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(got[i].Why, w) {
				t.Errorf("%q: finding %d is %q, want it to mention %q", c.sql, i, got[i].Why, w)
			}
		}
	}
}

func TestSplitSQLUnclosed(t *testing.T) {
	for _, s := range []string{"SELECT 'abc", `SELECT "abc`, "SELECT $$abc", "SELECT /* x"} {
		if _, err := destructive(s); err == nil {
			t.Errorf("%q: want an error for unclosed text", s)
		}
	}
}

func TestSplitSQLStatements(t *testing.T) {
	stmts, err := splitSQL("CREATE TABLE a (x text DEFAULT ';'); ; INSERT INTO a VALUES ($t$;$t$)  ;")
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 2 || stmts[0].first() != "CREATE" || stmts[1].first() != "INSERT" {
		t.Fatalf("got %+v", stmts)
	}
	if stmts[1].text != "INSERT INTO a VALUES ($t$;$t$)" {
		t.Fatalf("text %q", stmts[1].text)
	}
}

func TestTxControl(t *testing.T) {
	for sql, want := range map[string]string{
		"CREATE TABLE a (id int)":                 "",
		"BEGIN; CREATE TABLE a (id int); COMMIT;": "BEGIN",
		"CREATE TABLE a (id int); COMMIT":         "COMMIT",
		"PREPARE p AS SELECT 1":                   "",
		"PREPARE TRANSACTION 'x'":                 "PREPARE",
		"CREATE FUNCTION f() AS $$ BEGIN END $$":  "",
		"rollback":                                "ROLLBACK",
		"SELECT 'COMMIT'":                         "",
	} {
		got, err := txControl(sql)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%q: got %q want %q", sql, got, want)
		}
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"shop", "my_app", "a1", strings.Repeat("a", 63)} {
		if err := checkName("database", ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Shop", "1shop", "my-app", "a b", "pg_x", "postgres", "app", "template1",
		"coyote_reader", "coyote_repl", "coyote_rewind", "coyote_health", "coyote_anything", strings.Repeat("a", 64), `x"y`} {
		if err := checkName("database", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDBNameFor(t *testing.T) {
	for in, want := range map[string]string{
		"My Shop":               "my_shop",
		"@acme/web-app":         "acme_web_app",
		"2048-game":             "db_2048_game",
		"!!!":                   "project",
		"postgres":              "postgres_db",
		"App":                   "app_db",
		strings.Repeat("x", 80): strings.Repeat("x", 40),
	} {
		if got := dbNameFor(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
		if err := checkName("database", dbNameFor(in)); err != nil {
			t.Errorf("%q: plan name %q is not valid: %v", in, dbNameFor(in), err)
		}
	}
}
