//go:build docker

package docker

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestDockerDrivers: apps in other languages, each in its own official
// language container outside the cluster's containers, use the connection
// string exactly as `coyote conninfo` prints it in Docker (and the
// certificate copied out with the docker cp line it prints, run as
// printed), with TLS verify-full, through a takeover of the main computer
// (docker stop). Every snippet on the Connect page was run by hand: D91.
//
//   - Go · pgx: drivers/pgxapp, built here for linux, run in the image under
//     test with its entrypoint replaced (pgx.Connect(DATABASE_URL); the
//     page's pgxpool form needs a module this repository does not use and
//     was run by hand).
//   - Python · psycopg: drivers/psycopg in python:3.13 (psycopg 3 pinned).
//   - Node.js · pg: drivers/node in node:22; its snippet is made by the
//     panel's own dashboard/src/lib/snippets.ts for that string, after
//     checking the panel prints the same string.
//
// Each writes a numbered row every 200 ms and logs every acknowledged one.
// Checks: TLS on each app's session; every app writes again by itself
// after the main computer is stopped (no restart of the app); every
// acknowledged row is in the table. It needs the network for pip and npm.
func TestDockerDrivers(t *testing.T) {
	img := image(t)
	r := newRig(t, img)
	r.form()
	n1, n2 := r.node("n1"), r.node("n2")

	// The app's folder, on the computer that runs the containers.
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil { // the containers' users write their logs here
		t.Fatal(err)
	}

	// conninfo as the person runs it: the string on stdout, the notes
	// (with the docker cp line) on stderr.
	conninfo := func(args ...string) (stdout, stderr string) {
		var so, se bytes.Buffer
		ci := exec.Command("docker", args...)
		ci.Stdout, ci.Stderr = &so, &se
		if err := ci.Run(); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, se.String())
		}
		return so.String(), se.String()
	}
	so, se := conninfo("exec", n1.container(), "coyote", "conninfo")
	// The addresses the apps below use: the published client ports at
	// host.docker.internal (each app runs with --add-host
	// host.docker.internal:host-gateway, as the computers do).
	var appHosts []string
	for _, n := range r.data() {
		appHosts = append(appHosts, fmt.Sprintf("host.docker.internal:%d", n.clientPort))
	}
	if !dockerDesktop(t) {
		// A Linux engine: host.docker.internal is the docker0 bridge's
		// address, which only containers use, so conninfo cannot know the
		// outside address. It must say so and give the line that prints
		// it; the person runs that line with their addresses. Checked
		// here, then run as printed.
		inside := strings.TrimSpace(so)
		if !strings.Contains(inside, "@host.docker.internal:") || strings.Contains(inside, "./coyote-ca.crt") ||
			!strings.Contains(se, "only containers can use (host.docker.internal), so the address an app outside Docker must use is not known here") ||
			!strings.Contains(se, "conninfo --inside prints the same") {
			t.Fatalf("Linux engine: conninfo did not say the outside address is not known here (redacted): %s\n%s", redactConn(inside), se)
		}
		const pairs = "HOST:PORT,HOST:PORT,HOST:PORT"
		line := ""
		for _, l := range strings.Split(se, "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "docker exec -e COYOTE_APP_HOSTS="+pairs+" ") && strings.HasSuffix(l, " coyote conninfo") {
				line = l
			}
		}
		if line == "" || !strings.Contains(se, "put -e COYOTE_APP_HOSTS="+pairs+" in the docker run line") {
			t.Fatalf("Linux engine: conninfo gave no COYOTE_APP_HOSTS line for 3 computers:\n%s", se)
		}
		line = strings.Replace(line, pairs, strings.Join(appHosts, ","), 1)
		t.Logf("Linux engine: conninfo said the outside address is not known here; running its line: %s", line)
		so, se = conninfo(strings.Fields(line)[1:]...)
	}
	connStr := strings.TrimSpace(so)
	if strings.Count(connStr, "\n") != 0 || !strings.HasPrefix(connStr, "postgresql://") ||
		!strings.Contains(connStr, "sslmode=verify-full") || !strings.Contains(connStr, "sslrootcert=./coyote-ca.crt") {
		t.Fatalf("conninfo printed an unexpected string (redacted): %s", redactConn(connStr))
	}
	if got := strings.Split(strings.SplitN(strings.SplitN(connStr, "@", 2)[1], "/", 2)[0], ","); len(got) != 3 ||
		!slices.Contains(got, appHosts[0]) || !slices.Contains(got, appHosts[1]) || !slices.Contains(got, appHosts[2]) {
		t.Fatalf("conninfo string does not list the 3 data computers' published ports %v: %s", appHosts, redactConn(connStr))
	}
	cp := ""
	for _, l := range strings.Split(se, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "docker cp ") {
			cp = l
		}
	}
	if cp == "" {
		t.Fatalf("conninfo printed no docker cp line:\n%s", se)
	}
	cpCmd := exec.Command("docker", strings.Fields(cp)[1:]...)
	cpCmd.Dir = dir
	if out, err := cpCmd.CombinedOutput(); err != nil {
		t.Fatalf("%s (as printed): %v\n%s", cp, err, out)
	}
	if err := os.Chmod(filepath.Join(dir, "coyote-ca.crt"), 0o644); err != nil {
		t.Fatalf("the docker cp line did not leave coyote-ca.crt in the folder it ran in: %v", err)
	}
	t.Logf("conninfo: %s; %s run as printed", redactConn(connStr), cp)

	if out, err := r.admin(n1, "CREATE TABLE drv (snippet text NOT NULL, n int NOT NULL, PRIMARY KEY (snippet, n)); ALTER TABLE drv OWNER TO app"); err != nil {
		t.Fatalf("create table: %v %s", err, out)
	}

	// The apps.
	arch := runtime.GOARCH
	pgxBin := filepath.Join(dir, "pgxapp")
	build := exec.Command("go", "build", "-o", pgxBin, "./drivers/pgxapp")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build pgxapp for linux/%s: %v\n%s", arch, err, out)
	}
	for _, f := range []string{"psycopg/main.py", "node/gen.mjs", "node/main.mjs"} {
		b, err := os.ReadFile(filepath.Join("drivers", f))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The panel's own snippet code, copied (not mounted: Docker Desktop may
	// not be allowed to share the folder the repository is in).
	sn, err := os.ReadFile(filepath.Join("..", "..", "dashboard", "src", "lib", "snippets.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node", "snippets.ts"), sn, 0o644); err != nil {
		t.Fatal(err)
	}
	type app struct {
		name string
		args []string // docker run arguments after the common ones
	}
	apps := []app{
		{"pgx", []string{"--no-healthcheck", "--entrypoint", "/app/pgxapp", img}},
		{"psycopg", []string{"python:3.13", "sh", "-c",
			"pip install -q --disable-pip-version-check --root-user-action=ignore 'psycopg[binary]==3.3.9' && exec python /app/psycopg/main.py"}},
		{"node-pg", []string{"node:22", "sh", "-c",
			"cp -r /app/node /tmp/app && cp /app/coyote-ca.crt /tmp/app/ && cd /tmp/app && npm i -s --no-audit --no-fund pg@8.23.1 && node gen.mjs && exec node main.mjs"}},
	}
	appName := func(a app) string { return prefix + "app-" + a.name }
	logOf := func(a app) string { return filepath.Join(dir, "out-"+a.name+".log") }
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, a := range apps {
			if t.Failed() {
				out, _ := docker(ctx, "logs", "--tail", "30", appName(a))
				t.Logf("---- docker logs %s ----\n%s", appName(a), out)
			}
			_, _ = docker(ctx, "rm", "-f", "-v", appName(a)) // -v: the pgx app's image has a VOLUME
		}
	})
	for _, a := range apps {
		args := []string{"run", "-d", "--name", appName(a),
			"--add-host", "host.docker.internal:host-gateway",
			"-v", dir + ":/app", "-w", "/app",
			"-e", "DATABASE_URL=" + connStr, "-e", "SNIPPET=" + a.name, "-e", "LOG=/app/out-" + a.name + ".log"}
		dockerT(t, 5*time.Minute, append(args, a.args...)...)
	}
	waitFor(t, "every app writing (20 acknowledged rows each)", 6*time.Minute, func() error {
		for _, a := range apps {
			l := readDriverLog(logOf(a))
			if len(l.acks) < 20 {
				if st, _ := docker(context.Background(), "inspect", "-f", "{{.State.Status}}", appName(a)); strings.TrimSpace(st) == "exited" {
					out, _ := docker(context.Background(), "logs", "--tail", "20", appName(a))
					t.Fatalf("%s exited before writing:\n%s", a.name, out)
				}
				return fmt.Errorf("%s: %d so far", a.name, len(l.acks))
			}
		}
		return nil
	})
	for _, a := range apps {
		if l := readDriverLog(logOf(a)); l.tls != "true" {
			t.Errorf("%s: pg_stat_ssl.ssl of its session is %q, want true", a.name, l.tls)
		}
	}

	// The takeover: the main computer, n1, is stopped. n1 is first in the
	// string, so each app has to reach another computer by itself.
	stopAt := time.Now()
	dockerT(t, 3*time.Minute, "stop", n1.container())
	stopped := time.Now() // the old main may answer while it stops
	t.Logf("docker stop n1 (the main computer) took %s", stopped.Sub(stopAt).Round(100*time.Millisecond))
	waitFor(t, "every app writing again by itself (20 rows acknowledged after the stop)", 3*time.Minute, func() error {
		for _, a := range apps {
			if n := len(readDriverLog(logOf(a)).acksAfter(stopped)); n < 20 {
				return fmt.Errorf("%s: %d so far", a.name, n)
			}
		}
		return nil
	})
	main := ""
	if s, err := r.status(n2); err == nil {
		main = s.Cluster.PrimaryName
	}
	t.Logf("new main computer: %s", main)
	for _, a := range apps {
		l := readDriverLog(logOf(a))
		first := l.acksAfter(stopped)[0]
		pause, errs := l.pauseAround(stopAt)
		t.Logf("%s: first acknowledged write %.1f s after docker stop returned; longest time without one %.1f s; %d failed writes (%s)",
			a.name, float64(first-stopped.UnixMilli())/1000, pause.Seconds(), len(errs), firstOr(errs, "none"))
	}

	// Every acknowledged row is there (asked on the new main computer).
	var mainNode node
	for _, n := range r.data() {
		if n.name == main {
			mainNode = n
		}
	}
	if mainNode.name == "" {
		t.Fatalf("no data computer is the main computer (status said %q)", main)
	}
	for _, a := range apps {
		dockerT(t, time.Minute, "rm", "-f", "-v", appName(a))
	}
	for _, a := range apps {
		l := readDriverLog(logOf(a))
		out, err := r.admin(mainNode, "SELECT n FROM drv WHERE snippet = '"+a.name+"' ORDER BY n")
		if err != nil {
			t.Fatalf("read rows: %v", err)
		}
		have := map[int]bool{}
		for _, f := range strings.Fields(out) {
			v, err := strconv.Atoi(f)
			if err != nil {
				t.Fatalf("row %q", f)
			}
			have[v] = true
		}
		var missing []int
		for _, n := range l.acks {
			if !have[n.n] {
				missing = append(missing, n.n)
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s: %d acknowledged rows are missing: %v", a.name, len(missing), missing)
		} else {
			t.Logf("%s: all %d acknowledged rows are there (%d rows)", a.name, len(l.acks), len(have))
		}
	}

	// n1 comes back as a copy.
	dockerT(t, time.Minute, "start", n1.container())
	waitFor(t, "n1 back as a copy following live", 5*time.Minute, func() error {
		s, err := r.status(n2)
		if err != nil {
			return err
		}
		if st, streaming := s.state("n1"); st != "standby" || !streaming {
			return fmt.Errorf("n1 is %q (streaming %v)", st, streaming)
		}
		return nil
	})
}

// redactConn hides the password in a connection string for the test log.
func redactConn(s string) string {
	at := strings.Index(s, "@")
	colon := strings.Index(s, "://")
	if at < 0 || colon < 0 {
		return "<conn>"
	}
	if c := strings.Index(s[colon+3:at], ":"); c >= 0 {
		return s[:colon+3+c+1] + "xxxxx" + s[at:]
	}
	return s
}

type driverAck struct {
	n  int
	at int64 // unix ms, the app's clock (the containers share the host's)
}

type driverLog struct {
	tls  string
	acks []driverAck
	errs []driverErr
}

type driverErr struct {
	at   int64
	text string
}

// readDriverLog reads an app's log (drivers/pgxapp says the format).
func readDriverLog(path string) driverLog {
	var l driverLog
	f, err := os.Open(path)
	if err != nil {
		return l
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		p := strings.SplitN(sc.Text(), " ", 4)
		switch {
		case p[0] == "tls" && len(p) > 1:
			l.tls = p[1]
		case p[0] == "ack" && len(p) >= 3:
			n, err1 := strconv.Atoi(p[1])
			at, err2 := strconv.ParseInt(p[2], 10, 64)
			if err1 == nil && err2 == nil {
				l.acks = append(l.acks, driverAck{n, at})
			}
		case p[0] == "err" && len(p) >= 3:
			at, _ := strconv.ParseInt(p[2], 10, 64)
			txt := ""
			if len(p) > 3 {
				txt = p[3]
			}
			l.errs = append(l.errs, driverErr{at, txt})
		}
	}
	return l
}

func (l driverLog) acksAfter(t time.Time) []int64 {
	var out []int64
	for _, a := range l.acks {
		if a.at > t.UnixMilli() {
			out = append(out, a.at)
		}
	}
	slices.Sort(out)
	return out
}

// pauseAround is the longest time between two acknowledged writes that
// ends after t, and the failed writes after t.
func (l driverLog) pauseAround(t time.Time) (time.Duration, []string) {
	var ats []int64
	for _, a := range l.acks {
		ats = append(ats, a.at)
	}
	slices.Sort(ats)
	var longest int64
	for i := 1; i < len(ats); i++ {
		if ats[i] > t.UnixMilli() && ats[i]-ats[i-1] > longest {
			longest = ats[i] - ats[i-1]
		}
	}
	var errs []string
	for _, e := range l.errs {
		if e.at >= t.UnixMilli() {
			errs = append(errs, e.text)
		}
	}
	return time.Duration(longest) * time.Millisecond, errs
}

func firstOr(s []string, def string) string {
	if len(s) == 0 {
		return def
	}
	if len(s[0]) > 160 {
		return s[0][:160]
	}
	return s[0]
}
