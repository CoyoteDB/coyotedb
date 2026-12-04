//go:build docker

package docker

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/test/testports"
)

// The control panel in the image (D86). 0.3.1's image was built from a
// tree without dashboard/dist and served the fallback page ("The dashboard
// is not included in this build") on every path. Its /v1/ API answered,
// so TestDockerWizard, which drives only the API, passed. These checks
// load the page the way a browser does: the HTML, then every script and
// stylesheet it names.

var (
	moduleScript = regexp.MustCompile(`<script type="module"[^>]* src="(/assets/index-[^"]+\.js)"`)
	pageAsset    = regexp.MustCompile(`(?:src|href)="(/[^"]+\.(js|css))"`)
)

// panelFile is one GET of the page or a file it loads.
type panelFile struct {
	code  int
	ctype string
	csp   string
	body  string
}

func getPanelFile(c *http.Client, url string) (panelFile, error) {
	resp, err := c.Get(url)
	if err != nil {
		return panelFile{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return panelFile{resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Security-Policy"), string(b)}, err
}

// checkRealPanel loads route from base as a browser does and fails unless
// it is the real app: 200 HTML that is not the fallback page, with the
// app's module script from /assets/, and every script and stylesheet the
// page names answering 200 with its type and a real body. It returns the
// number of files the page loads.
func checkRealPanel(t *testing.T, c *http.Client, base, route string) int {
	t.Helper()
	pg, err := getPanelFile(c, base+route)
	if err != nil {
		t.Fatalf("GET %s: %v", route, err)
	}
	if strings.Contains(pg.body, "not included in this build") {
		t.Fatalf("GET %s serves the fallback page \"The dashboard is not included in this build\": this image has no control panel", route)
	}
	if pg.code != 200 || !strings.HasPrefix(pg.ctype, "text/html") {
		t.Fatalf("GET %s: %d %q: %s", route, pg.code, pg.ctype, firstLine(pg.body))
	}
	if !strings.Contains(pg.csp, "script-src 'self'") {
		t.Fatalf("GET %s: Content-Security-Policy %q is not the app's", route, pg.csp)
	}
	if !moduleScript.MatchString(pg.body) {
		t.Fatalf("GET %s: the page has no module script from /assets/:\n%s", route, pg.body)
	}
	files := pageAsset.FindAllStringSubmatch(pg.body, -1)
	var js, css int
	for _, m := range files {
		want := map[string]string{"js": "text/javascript", "css": "text/css"}[m[2]]
		f, err := getPanelFile(c, base+m[1])
		if err != nil {
			t.Fatalf("GET %s (named by %s): %v", m[1], route, err)
		}
		if f.code != 200 || !strings.HasPrefix(f.ctype, want) || len(f.body) < 64 {
			t.Fatalf("GET %s (named by %s): %d %q, %d bytes", m[1], route, f.code, f.ctype, len(f.body))
		}
		if strings.HasPrefix(m[1], "/assets/") && len(f.body) < 512 {
			t.Fatalf("GET %s: only %d bytes", m[1], len(f.body))
		}
		if m[2] == "js" {
			js++
		} else {
			css++
		}
	}
	if js < 1 || css < 1 {
		t.Fatalf("GET %s: the page loads %d scripts and %d stylesheets, want at least one of each", route, js, css)
	}
	return len(files)
}

// TestDockerPanel: one container started exactly as the site's "Easiest"
// path says (`setup`, the control port on 127.0.0.1), the sign-in link from
// docker logs opened as a browser does (GET /login, then its files), the
// one-time link used to sign in, and the setup page's API answering on that
// session. It fails on an image without the control panel.
func TestDockerPanel(t *testing.T) {
	img := image(t)
	r := newRig(t, img)
	n1 := r.node("n1")
	ctl, err := testports.Free()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("image %s: %s", img, firstLine(dockerT(t, time.Minute, "run", "--rm", img, "version")))
	r.wizardStart(n1, ctl)
	tok := r.linkFromLogs(n1, ctl)
	base := fmt.Sprintf("http://127.0.0.1:%d", ctl)

	// The browser opens http://127.0.0.1:PORT/login#t=TOKEN: the fragment
	// never leaves the browser, so the server sees GET /login, then the
	// page's own files. No session is needed for them.
	anon := &http.Client{Timeout: 30 * time.Second}
	n := checkRealPanel(t, anon, base, "/login")
	t.Logf("GET /login: the real control panel; all %d scripts and stylesheets it loads answer 200", n)

	// The page signs in with the one-time token and asks for the setup view.
	p := signIn(t, ctl, tok)
	if code, b := p.do("GET", "/v1/setup", nil, nil); code != 200 || !strings.Contains(b, `"fresh"`) {
		t.Fatalf("setup view: %d %s", code, b)
	}
	var vi struct {
		Version   string `json:"version"`
		Container string `json:"container"`
	}
	if code, b := p.do("GET", "/v1/version", nil, &vi); code != 200 || vi.Container != "docker" {
		t.Fatalf("version: %d %s", code, b)
	}
	checkRealPanel(t, p.c, base, "/")
	t.Logf("signed in with the link from docker logs; /v1/setup says fresh; %s in docker; / is the real panel on the session too", vi.Version)
}
