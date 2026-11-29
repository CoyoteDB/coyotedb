package mcp

import (
	"regexp"
	"strings"

	"coyotedb.com/coyote/internal/migrate"
)

// Best effort, not the security boundary. The read-only role
// (pg.ReaderUser, D77) is a member of pg_read_all_data, which also reads
// the system catalogs: the SCRAM verifiers in pg_authid and a live
// `coyote migrate` copy's source password in pg_subscription.subconninfo.
// PostgreSQL cannot take that back for one role. So run_readonly_sql
// refuses statements that name the catalogs holding secrets (layer a), and
// hides answer values that look like secrets (layer b). SQL that builds a
// name at run time can get past layer a; layer b then hides what it
// recognises. Nothing here stops a determined caller: the person who can
// start `coyote mcp` can already read the data folder's passwords.

// secretRelations are the catalogs and views that hold passwords or
// verifiers. pg_stat_subscription and pg_subscription_rel do not and stay
// allowed; pg_largeobject is user data.
var secretRelations = []string{"pg_authid", "pg_shadow", "pg_subscription", "pg_user_mapping", "pg_user_mappings"}

// secretNameRe finds one of them as a whole name: a letter, digit, _ or $
// on either side makes it another name (my_pg_authid_copy,
// pg_stat_subscription, pg_subscription_rel). Quotes, dots (pg_catalog.)
// and spaces around it do not.
var secretNameRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_$])(` + strings.Join(secretRelations, "|") + `)(?:[^\p{L}\p{N}_$]|$)`)

// namesSecretCatalog returns the secret-bearing catalog sql names ("" if
// none). It looks at the SQL without its comments: in names, quoted names
// and string literals alike (a string such as query_to_xml's argument is
// SQL too; a literal that merely contains the word is refused as well,
// which is acceptable for a read-only tool).
func namesSecretCatalog(sql string) string {
	m := secretNameRe.FindStringSubmatch(withoutComments(sql))
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}

// withoutComments returns sql with -- and nested /* */ comments replaced
// by a space; strings, quoted names and dollar quotes are kept as they are
// (a comment marker inside them is not a comment). Text that is not
// closed is kept to the end.
func withoutComments(sql string) string {
	var b strings.Builder
	n := len(sql)
	for i := 0; i < n; {
		c := sql[i]
		switch {
		case c == '-' && i+1 < n && sql[i+1] == '-':
			for i < n && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case c == '/' && i+1 < n && sql[i+1] == '*':
			lvl := 0
			for i < n {
				if sql[i] == '/' && i+1 < n && sql[i+1] == '*' {
					lvl++
					i += 2
					continue
				}
				if sql[i] == '*' && i+1 < n && sql[i+1] == '/' {
					lvl--
					i += 2
					if lvl == 0 {
						break
					}
					continue
				}
				i++
			}
			b.WriteByte(' ')
		case c == '\'' || c == '"':
			esc := c == '\'' && i > 0 && (sql[i-1] == 'E' || sql[i-1] == 'e') && !wordBefore(sql, i-1)
			end, err := skipQuoted(sql, i, c, esc)
			if err != nil {
				end = n
			}
			b.WriteString(sql[i:end])
			i = end
		case c == '$' && !wordBefore(sql, i):
			if tag, ok := dollarTag(sql, i); ok {
				// The tags become spaces: the body is SQL text of its
				// own (pg_shadow$q$ is not one name).
				body, end := sql[i+len(tag):], n
				if at := strings.Index(body, tag); at >= 0 {
					body, end = body[:at], i+len(tag)+at+len(tag)
				}
				b.WriteString(" " + body + " ")
				i = end
				continue
			}
			b.WriteByte(c)
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// secretColumns are answer columns whose values are hidden whatever they
// hold (pg_authid.rolpassword, pg_shadow.passwd,
// pg_subscription.subconninfo, pg_user_mappings.umoptions).
var secretColumns = map[string]bool{"rolpassword": true, "passwd": true, "subconninfo": true, "umoptions": true}

// verifierRe: a SCRAM verifier or an md5 password hash anywhere in a value
// (also inside XML or JSON a query built).
var verifierRe = regexp.MustCompile(`(?i)SCRAM-SHA-256\$|\bmd5[0-9a-f]{32}\b`)

// redactConn is migrate's scrubber with no known secret: it still blanks
// password=... and postgresql://user:password@ (D72).
var redactConn = migrate.Redactor("")

// hiddenValue is what a hidden value is replaced by.
const hiddenValue = "(hidden)"

// secretValue reports whether a value from column col must be hidden.
func secretValue(col, v string) bool {
	if secretColumns[strings.ToLower(col)] {
		return true
	}
	return verifierRe.MatchString(v) || redactConn(v) != v
}

// hiddenNote is the answer's note when values were hidden.
const hiddenNote = "Some values were hidden because they look like passwords or password hashes (%d). Password hashes and saved connection passwords are never shown; pg_roles lists the users, pg_stat_subscription the live copies."

// secretCatalogMsg refuses a statement that names a catalog with secrets.
const secretCatalogMsg = "Not run: %s holds password hashes or saved connection passwords, which this tool does not show. " +
	"Next: for users and their rights use pg_roles (or pg_user), for live copies pg_stat_subscription; for foreign servers pg_foreign_server."
