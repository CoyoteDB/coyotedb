package mcp

import (
	"fmt"
	"strings"
	"unicode"
)

// This file looks at SQL text for one purpose only: to ask the person
// before a statement that deletes data. It is not a security boundary.
// What the database refuses is decided by the database: read-only work
// runs in a read-only transaction, and write tools are off unless the
// person turned them on. A statement this check misses still needs write
// tools to be on.

// token is one word or symbol of SQL text, with strings, quoted names and
// comments already taken out.
type token struct {
	word  string // upper case keyword or name; "" for a symbol
	sym   byte   // '(', ')', ';', ',' or another symbol; 0 for a word
	depth int    // parentheses around it
}

// statement is the tokens of one statement (split at top-level ';').
type statement struct {
	toks []token
	text string // the statement's own text, trimmed
}

// first returns the statement's first word ("" when it starts with a
// symbol or is empty).
func (s statement) first() string {
	if len(s.toks) == 0 {
		return ""
	}
	return s.toks[0].word
}

// splitSQL splits SQL text into statements and tokens. It understands
// -- and nested /* */ comments, 'strings' (with ” inside), E'strings'
// (with backslash escapes), "quoted names" and $tag$ dollar quotes$tag$.
// Text it cannot close (an open string or comment) is an error.
func splitSQL(sql string) ([]statement, error) {
	var (
		out   []statement
		cur   statement
		start int
		depth int
	)
	flush := func(end int) {
		cur.text = strings.TrimSpace(sql[start:end])
		if len(cur.toks) > 0 {
			out = append(out, cur)
		}
		cur = statement{}
	}
	i := 0
	n := len(sql)
	for i < n {
		c := sql[i]
		switch {
		case c == '-' && i+1 < n && sql[i+1] == '-':
			for i < n && sql[i] != '\n' {
				i++
			}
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
			if lvl != 0 {
				return nil, fmt.Errorf("a /* comment is not closed")
			}
		case c == '\'':
			end, err := skipQuoted(sql, i, '\'', false)
			if err != nil {
				return nil, err
			}
			cur.toks = append(cur.toks, token{word: "'", depth: depth})
			i = end
		case (c == 'E' || c == 'e') && i+1 < n && sql[i+1] == '\'' && !wordBefore(sql, i):
			end, err := skipQuoted(sql, i+1, '\'', true)
			if err != nil {
				return nil, err
			}
			cur.toks = append(cur.toks, token{word: "'", depth: depth})
			i = end
		case c == '"':
			end, err := skipQuoted(sql, i, '"', false)
			if err != nil {
				return nil, err
			}
			// A quoted name: never a keyword.
			cur.toks = append(cur.toks, token{word: `"`, depth: depth})
			i = end
		case c == '$' && !wordBefore(sql, i):
			if tag, ok := dollarTag(sql, i); ok {
				closeAt := strings.Index(sql[i+len(tag):], tag)
				if closeAt < 0 {
					return nil, fmt.Errorf("a %s quote is not closed", tag)
				}
				cur.toks = append(cur.toks, token{word: "'", depth: depth})
				i += len(tag) + closeAt + len(tag)
				continue
			}
			i++ // $1 and the like
		case isWordByte(c):
			j := i
			for j < n && isWordByte(sql[j]) {
				j++
			}
			cur.toks = append(cur.toks, token{word: strings.ToUpper(sql[i:j]), depth: depth})
			i = j
		case c == ';' && depth == 0:
			flush(i)
			i++
			start = i
		case unicode.IsSpace(rune(c)):
			i++
		default:
			switch c {
			case '(':
				cur.toks = append(cur.toks, token{sym: c, depth: depth})
				depth++
			case ')':
				if depth > 0 {
					depth--
				}
				cur.toks = append(cur.toks, token{sym: c, depth: depth})
			default:
				cur.toks = append(cur.toks, token{sym: c, depth: depth})
			}
			i++
		}
	}
	flush(n)
	return out, nil
}

func isWordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

// wordBefore reports whether sql[i] continues a word (so E' or $ is part
// of a name, not a quote).
func wordBefore(sql string, i int) bool { return i > 0 && isWordByte(sql[i-1]) }

// skipQuoted returns the index after the quote that closes the one at i.
// A doubled quote stands for one; backslash escapes when esc is set.
func skipQuoted(sql string, i int, q byte, esc bool) (int, error) {
	for j := i + 1; j < len(sql); j++ {
		switch {
		case esc && sql[j] == '\\':
			j++
		case sql[j] == q && j+1 < len(sql) && sql[j+1] == q:
			j++
		case sql[j] == q:
			return j + 1, nil
		}
	}
	if q == '"' {
		return 0, fmt.Errorf("a quoted name is not closed")
	}
	return 0, fmt.Errorf("a quoted text is not closed")
}

// dollarTag returns "$tag$" when sql[i:] starts a dollar quote.
func dollarTag(sql string, i int) (string, bool) {
	j := i + 1
	for j < len(sql) && sql[j] != '$' {
		c := sql[j]
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80 || (j > i+1 && c >= '0' && c <= '9')) {
			return "", false
		}
		j++
	}
	if j >= len(sql) {
		return "", false
	}
	return sql[i : j+1], true
}

// Finding is one statement that deletes data or cannot be checked.
type Finding struct {
	Statement string `json:"statement"` // the statement (shortened)
	Why       string `json:"why"`       // in plain words
}

// destructive lists the statements in sql that delete data: DROP,
// TRUNCATE, DELETE or UPDATE without WHERE (also inside WITH), ALTER
// TABLE ... DROP COLUMN, and statements whose effect cannot be seen from
// the text (DO blocks, CALL).
func destructive(sql string) ([]Finding, error) {
	stmts, err := splitSQL(sql)
	if err != nil {
		return nil, err
	}
	var out []Finding
	add := func(s statement, why string) {
		out = append(out, Finding{Statement: shorten(s.text, 160), Why: why})
	}
	for _, s := range stmts {
		switch s.first() {
		case "DROP":
			what := "something"
			if len(s.toks) > 1 && s.toks[1].word != "" {
				what = "a " + strings.ToLower(s.toks[1].word)
			}
			add(s, "drops "+what+" and everything in it")
			continue
		case "TRUNCATE":
			add(s, "deletes every row of the table")
			continue
		case "DO":
			add(s, "runs a code block whose effect cannot be checked before it runs")
			continue
		case "CALL":
			add(s, "runs a procedure whose effect cannot be checked before it runs")
			continue
		case "ALTER":
			if why := alterDrops(s); why != "" {
				add(s, why)
			}
			continue
		case "DELETE", "UPDATE", "WITH", "EXPLAIN", "(":
		default:
			if s.first() != "" {
				continue // CREATE, GRANT, INSERT, ...: DELETE/UPDATE there are not row changes
			}
		}
		for i, t := range s.toks {
			if t.word != "DELETE" && t.word != "UPDATE" {
				continue
			}
			if i > 0 {
				prev := s.toks[i-1]
				// ON DELETE / ON UPDATE (foreign keys), FOR UPDATE (locks),
				// DO UPDATE (upsert), a list like SELECT, UPDATE.
				if prev.word == "ON" || prev.word == "FOR" || prev.word == "DO" || prev.sym == ',' {
					continue
				}
				// Only as a statement or a WITH part: "AS (DELETE ...".
				if prev.sym != '(' && prev.word != "ANALYZE" && prev.word != "EXPLAIN" && prev.word != "VERBOSE" && prev.sym != ')' {
					continue
				}
			}
			if !hasWhere(s.toks, i) {
				if t.word == "DELETE" {
					add(s, "DELETE without WHERE: deletes every row of the table")
				} else {
					add(s, "UPDATE without WHERE: changes every row of the table")
				}
				break
			}
		}
	}
	return out, nil
}

// hasWhere reports whether the DELETE/UPDATE at toks[i] has a WHERE at its
// own depth before it ends.
func hasWhere(toks []token, i int) bool {
	d := toks[i].depth
	for _, t := range toks[i+1:] {
		if t.depth < d || (t.depth == d && t.sym == ')') {
			return false
		}
		if t.depth == d && t.word == "WHERE" {
			return true
		}
	}
	return false
}

// alterDrops: ALTER TABLE ... DROP [COLUMN] x deletes the column's data.
// DROP DEFAULT / NOT NULL / IDENTITY / EXPRESSION / CONSTRAINT do not.
func alterDrops(s statement) string {
	if len(s.toks) < 2 || (s.toks[1].word != "TABLE" && s.toks[1].word != "FOREIGN") {
		return ""
	}
	for i, t := range s.toks {
		if t.depth != 0 || t.word != "DROP" || i+1 >= len(s.toks) {
			continue
		}
		switch s.toks[i+1].word {
		case "DEFAULT", "NOT", "IDENTITY", "EXPRESSION", "CONSTRAINT":
			continue
		}
		return "drops a column and the data in it"
	}
	return ""
}

func shorten(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// txControl names the first transaction-control statement in sql ("" if
// none): a migration runs in one transaction that the tool opens and
// closes, so the SQL must not end it early.
func txControl(sql string) (string, error) {
	stmts, err := splitSQL(sql)
	if err != nil {
		return "", err
	}
	for _, s := range stmts {
		switch s.first() {
		case "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "ABORT", "PREPARE":
			if s.first() == "PREPARE" && (len(s.toks) < 2 || s.toks[1].word != "TRANSACTION") {
				continue
			}
			return s.first(), nil
		}
	}
	return "", nil
}
