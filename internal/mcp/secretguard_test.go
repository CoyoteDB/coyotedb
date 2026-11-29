package mcp

import "testing"

func TestNamesSecretCatalog(t *testing.T) {
	refused := map[string]string{
		"SELECT rolpassword FROM pg_authid":                                  "pg_authid",
		"select * from PG_AUTHID":                                            "pg_authid",
		`SELECT * FROM "pg_authid"`:                                          "pg_authid",
		"SELECT * FROM pg_catalog.pg_authid":                                 "pg_authid",
		`SELECT * FROM "pg_catalog"."pg_shadow"`:                             "pg_shadow",
		"SELECT subconninfo FROM pg_subscription":                            "pg_subscription",
		"SELECT umoptions FROM pg_user_mappings":                             "pg_user_mappings",
		"SELECT * FROM pg_user_mapping":                                      "pg_user_mapping",
		"SELECT query_to_xml('select * from pg_authid', true, true, '')":     "pg_authid",
		"SELECT query_to_xml($q$select * from pg_shadow$q$, true, true, '')": "pg_shadow",
		"SELECT query_to_xml(E'select * from pg_authid', true, true, '')":    "pg_authid",
		"WITH x AS (SELECT 1) SELECT * FROM x, pg_authid":                    "pg_authid",
		"SELECT 'pg_authid'::regclass":                                       "pg_authid",
		"SELECT * FROM\npg_authid -- trailing comment":                       "pg_authid",
		"SELECT 'just the word pg_authid in a text'":                         "pg_authid", // literals are refused too: fine for a read-only tool
		"SELECT * FROM (SELECT * FROM pg_subscription) s":                    "pg_subscription",
		"SELECT '-- not a comment' || x FROM pg_authid":                      "pg_authid",
		"SELECT * FROM /* nested /* comment */ still */ pg_authid":           "pg_authid",
	}
	for sql, want := range refused {
		if got := namesSecretCatalog(sql); got != want {
			t.Errorf("%q: got %q, want %q", sql, got, want)
		}
	}
	for _, sql := range []string{
		"SELECT * FROM my_pg_authid_copy",
		"SELECT * FROM pg_authid_backup",
		"SELECT * FROM pg_stat_subscription",
		"SELECT * FROM pg_subscription_rel",
		"SELECT * FROM pg_stat_subscription_stats",
		"SELECT rolname FROM pg_roles",
		"SELECT * FROM pg_user",
		"SELECT * FROM orders -- pg_authid is not read",
		"SELECT /* pg_shadow */ 1",
		"SELECT * FROM pg_largeobject_metadata",
		"SELECT $1pg_authid",
	} {
		if got := namesSecretCatalog(sql); got != "" {
			t.Errorf("%q refused for %q", sql, got)
		}
	}
}

func TestSecretValue(t *testing.T) {
	for _, c := range []struct {
		col, v string
		hide   bool
	}{
		{"rolpassword", "anything", true},
		{"ROLPASSWORD", "", true},
		{"passwd", "********", true},
		{"subconninfo", "host=x dbname=y", true},
		{"umoptions", "{user=a}", true},
		{"x", "SCRAM-SHA-256$4096:abc=$def=:ghi=", true},
		{"query_to_xml", "<row><rolpassword>SCRAM-SHA-256$4096:a$b:c</rolpassword></row>", true},
		{"x", "md5" + "0123456789abcdef0123456789abcdef", true},
		{"x", "host=db password=s3cret dbname=shop", true},
		{"x", "postgresql://shop:s3cret@db:5432/shop", true},
		{"x", "postgresql://shop@db:5432/shop", false},
		{"x", "hello world", false},
		{"name", "SCRAM is a protocol", false},
		{"x", "md5 is a hash", false},
	} {
		if got := secretValue(c.col, c.v); got != c.hide {
			t.Errorf("%s=%q: hidden %v, want %v", c.col, c.v, got, c.hide)
		}
	}
}
