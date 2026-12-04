//go:build release

package dashboard

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// assetRef matches the files index.html loads from the build: the app's
// module script and its stylesheet (Vite names them assets/index-HASH.*).
var assetRef = regexp.MustCompile(`(?:src|href)="/(assets/[^"]+\.(?:js|css))"`)

// TestReleasePanelEmbedded is the cheap check of D86: a release build
// embeds the real control panel, and every file its page loads, not the
// fallback page. Run it with `make release-check` (it builds the panel
// first) or `go test -tags release ./dashboard/`.
func TestReleasePanelEmbedded(t *testing.T) {
	if !ReleaseBuild {
		t.Fatal("release.go is not in this build")
	}
	if !Built() {
		t.Fatal("Built() is false in a release build: the fallback page would be served")
	}
	idx, err := fs.ReadFile(FS(), "index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(idx)
	if strings.Contains(page, "not included in this build") {
		t.Fatal("index.html is the fallback page")
	}
	if !regexp.MustCompile(`<script type="module"[^>]* src="/assets/index-[^"]+\.js"`).MatchString(page) {
		t.Fatalf("index.html has no module script from assets/:\n%s", page)
	}
	refs := assetRef.FindAllStringSubmatch(page, -1)
	var js, css int
	for _, m := range refs {
		b, err := fs.ReadFile(FS(), m[1])
		if err != nil {
			t.Fatalf("index.html loads /%s, which is not embedded: %v", m[1], err)
		}
		if len(b) < 512 {
			t.Fatalf("/%s is only %d bytes", m[1], len(b))
		}
		if strings.HasSuffix(m[1], ".js") {
			js++
		} else {
			css++
		}
	}
	if js == 0 || css == 0 {
		t.Fatalf("index.html loads %d scripts and %d stylesheets from assets/, want at least one of each", js, css)
	}
	for _, f := range []string{"theme-init.js", "favicon.svg"} {
		if _, err := fs.Stat(FS(), f); err != nil {
			t.Errorf("%s is not embedded: %v", f, err)
		}
	}
	// The guard in release.go embeds the same files.
	if _, err := fs.Stat(releasePanelFS(), "dist/index.html"); err != nil {
		t.Fatal(err)
	}
	t.Logf("release build embeds the panel: index.html loads %d script(s) and %d stylesheet(s), all present", js, css)
}
