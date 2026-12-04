//go:build release

package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// TestReleaseServesPanel (D86): a release build's dashboard handler serves
// the real app at / and at a browser route (/login), and every script and
// stylesheet that page loads answers 200 with its type. The fallback page
// would answer 200 too, so the page's own files are what is checked.
func TestReleaseServesPanel(t *testing.T) {
	h := newDashboardStatic()
	if !h.built {
		t.Fatal("the release build serves the fallback page")
	}
	get := func(p string) (int, string, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		b, _ := io.ReadAll(rec.Result().Body)
		return rec.Code, rec.Header().Get("Content-Type"), string(b)
	}
	refs := regexp.MustCompile(`(?:src|href)="(/assets/[^"]+\.(js|css))"`)
	for _, route := range []string{"/", "/login"} {
		code, ctype, page := get(route)
		if code != 200 || !strings.HasPrefix(ctype, "text/html") || strings.Contains(page, "not included in this build") {
			t.Fatalf("GET %s: %d %s, fallback=%v", route, code, ctype, strings.Contains(page, "not included in this build"))
		}
		ms := refs.FindAllStringSubmatch(page, -1)
		if len(ms) < 2 {
			t.Fatalf("GET %s: the page loads %d files from /assets/, want a script and a stylesheet", route, len(ms))
		}
		for _, m := range ms {
			want := map[string]string{"js": "text/javascript", "css": "text/css"}[m[2]]
			code, ctype, body := get(m[1])
			if code != 200 || !strings.HasPrefix(ctype, want) || len(body) < 512 {
				t.Fatalf("GET %s: %d %q, %d bytes", m[1], code, ctype, len(body))
			}
		}
	}
}
