package dashboard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestImageBuildsPanel guards D86 in every `make check`: the image never
// takes dashboard/dist from the build machine (not in git: a clean
// checkout or `git archive` has none, which is how 0.3.1 shipped without
// the panel). It builds the panel from source and compiles coyote with
// -tags release, which refuses a tree without it.
func TestImageBuildsPanel(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "docker", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	df := read("Dockerfile")
	for _, re := range []string{
		`(?m)^FROM [^\n]*\$\{NODE_IMAGE\} AS dashboard$`,
		`(?m)^ARG NODE_IMAGE=node:[0-9.]+-[a-z]+-slim@sha256:[0-9a-f]{64}$`,
		`(?m)^RUN npm ci\b`,
		`(?m)^RUN npm run build\b`,
		`(?m)^COPY --from=dashboard /src/dashboard/dist \./dashboard/dist$`,
		`go build -trimpath -tags release `,
	} {
		if !regexp.MustCompile(re).MatchString(df) {
			t.Errorf("docker/Dockerfile no longer matches %s", re)
		}
	}
	if regexp.MustCompile(`(?m)^COPY dashboard/dist\b`).MatchString(df) {
		t.Error("docker/Dockerfile copies dashboard/dist from the build machine")
	}
	ign := read("Dockerfile.dockerignore")
	if !strings.Contains(ign, "\ndashboard/dist/\n") || strings.Contains(ign, "!dashboard/dist") {
		t.Error("docker/Dockerfile.dockerignore must keep dashboard/dist out of the build context")
	}
	for _, p := range []string{"dashboard/node_modules/", "!dashboard/\n"} {
		if !strings.Contains(ign, p) {
			t.Errorf("docker/Dockerfile.dockerignore lacks %q", p)
		}
	}
}
