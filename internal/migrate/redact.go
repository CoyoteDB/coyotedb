package migrate

import (
	"bytes"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The source connection string holds a password. It must never reach a
// log, a job's lines, an error shown to a person, or the activity log
// (D72). Redactor scrubs text of it, whatever the form it was given in,
// plus anything that looks like a password in a connection string.

// Hidden replaces a secret.
const Hidden = "•••"

var (
	// password=... in keyword=value strings (quoted or not).
	kvPassword = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)('(?:[^'\\]|\\.)*'|[^\s'"]+)`)
	// postgresql://user:password@host
	uriPassword = regexp.MustCompile(`(?i)(\bpostgres(?:ql)?://[^:/@\s]*:)[^@\s]*@`)
	// PGPASSWORD=...
	envPassword = regexp.MustCompile(`(PGPASSWORD=)\S+`)
)

// Redactor returns a function that removes source's password (and the
// whole string) from text.
func Redactor(source string) func(string) string {
	var secrets []string
	add := func(s string) {
		// Very short secrets would blank out ordinary words; the patterns
		// below still catch them in connection strings.
		if len(s) >= 4 && !slices.Contains(secrets, s) {
			secrets = append(secrets, s)
		}
	}
	src := strings.TrimSpace(source)
	add(src)
	if p, err := parseConnString(src); err == nil && p.password != "" {
		pw := p.password
		add(pw)
		add(url.QueryEscape(pw))
		add(url.PathEscape(pw))
		add(url.UserPassword("u", pw).String()[2:]) // userinfo encoding
		add(strings.Trim(quoteValue(pw), "'"))
	}
	// Longest first, so a string that holds another is replaced whole.
	slices.SortStableFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	return func(s string) string {
		for _, x := range secrets {
			if x == src && strings.Contains(s, x) {
				s = strings.ReplaceAll(s, x, describeOr(src))
				continue
			}
			s = strings.ReplaceAll(s, x, Hidden)
		}
		s = kvPassword.ReplaceAllString(s, "${1}"+Hidden)
		s = uriPassword.ReplaceAllString(s, "${1}"+Hidden+"@")
		s = envPassword.ReplaceAllString(s, "${1}"+Hidden)
		return s
	}
}

// Describe names the server and database of a connection string in plain
// words, never the password ("" if it cannot be read).
func Describe(source string) string {
	p, err := parseConnString(source)
	if err != nil {
		return ""
	}
	return p.describe()
}

func describeOr(source string) string {
	if d := Describe(source); d != "" {
		return d
	}
	return Hidden
}

// RedactWriter passes whole lines to w with red applied. Close (or a final
// newline) flushes a last partial line.
type RedactWriter struct {
	mu  sync.Mutex
	w   io.Writer
	red func(string) string
	buf bytes.Buffer
}

// NewRedactWriter wraps w.
func NewRedactWriter(w io.Writer, red func(string) string) *RedactWriter {
	return &RedactWriter{w: w, red: red}
}

func (r *RedactWriter) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf.Write(p)
	for {
		i := bytes.IndexByte(r.buf.Bytes(), '\n')
		if i < 0 {
			break
		}
		line := string(r.buf.Next(i + 1))
		if _, err := io.WriteString(r.w, r.red(line)); err != nil {
			return len(p), err
		}
	}
	// A line that never ends (a tool's progress meter) is not held forever.
	if r.buf.Len() > 64<<10 {
		line := r.buf.String()
		r.buf.Reset()
		if _, err := io.WriteString(r.w, r.red(line)); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

// Close writes what is left.
func (r *RedactWriter) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.buf.Len() == 0 {
		return nil
	}
	line := r.buf.String()
	r.buf.Reset()
	_, err := io.WriteString(r.w, r.red(line))
	return err
}
