//go:build docker

package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"coyotedb.com/coyote/test/testports"
)

// ---- H: a real app (Gitea) across the update ----

// TestDockerSelfUpdateGitea: Gitea (the official image) keeps its data in
// the database (user app, the database app that CoyoteDB makes, TLS
// verify-full against the database's certificate, as the 2026-12-03 run
// used), pointed at one computer's client port (Gitea's driver takes one
// host; that port passes it to the main computer). Issues are created
// through Gitea's API before, during and after an update of all three
// computers with the line; every issue Gitea said it created must be
// there afterwards, and Gitea must never have been restarted.
func TestDockerSelfUpdateGitea(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_H", "coyotedb/coyote:0.3.2"))
	appImg := pulled(t, env("COYOTE_UPD_GITEA", "gitea/gitea:latest"))
	r := newUpdRig(t, from, "n1", "n2", "n3")
	r.formUpd()
	n1, n3 := r.node("n1"), r.node("n3")
	var ci struct {
		User, Database, Password string
	}
	if err := json.Unmarshal([]byte(dockerT(t, time.Minute, "exec", n1.container(), "coyote", "conninfo", "--json")), &ci); err != nil || ci.Password == "" {
		t.Fatalf("conninfo: %v", err)
	}
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.crt")
	dockerT(t, time.Minute, "cp", n1.container()+":/data/coyote/ca.crt", ca)
	if err := os.Chmod(ca, 0o644); err != nil {
		t.Fatal(err)
	}
	gport, err := testports.Free()
	if err != nil {
		t.Fatal(err)
	}
	gname := updPrefix + "gitea"
	dockerT(t, 2*time.Minute, "run", "-d", "--name", gname, "--add-host", "host.docker.internal:host-gateway",
		"-p", fmt.Sprintf("127.0.0.1:%d:3000", gport), "-v", ca+":/etc/coyote-ca.crt:ro",
		"-e", "PGSSLROOTCERT=/etc/coyote-ca.crt",
		"-e", "GITEA__database__DB_TYPE=postgres",
		"-e", fmt.Sprintf("GITEA__database__HOST=host.docker.internal:%d", n3.clientPort),
		"-e", "GITEA__database__NAME="+ci.Database, "-e", "GITEA__database__USER="+ci.User,
		"-e", "GITEA__database__PASSWD="+ci.Password, "-e", "GITEA__database__SSL_MODE=verify-full",
		"-e", "GITEA__security__INSTALL_LOCK=true",
		"-e", fmt.Sprintf("GITEA__server__ROOT_URL=http://127.0.0.1:%d/", gport),
		"-e", "GITEA__server__DISABLE_SSH=true", "-e", "GITEA__service__DISABLE_REGISTRATION=true",
		appImg)
	base := fmt.Sprintf("http://127.0.0.1:%d", gport)
	hc := &http.Client{Timeout: 10 * time.Second}
	var gv string
	waitFor(t, "Gitea up on the database", 5*time.Minute, func() error {
		resp, err := hc.Get(base + "/api/v1/version")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			return fmt.Errorf("%d", resp.StatusCode)
		}
		gv = strings.TrimSpace(string(b))
		return nil
	})
	gStarted := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{.State.StartedAt}}", gname))
	t.Logf("Gitea %s up, its database the cluster's %q as %q, verify-full, through n3's client port", gv, ci.Database, ci.User)
	dockerT(t, time.Minute, "exec", "-u", "git", gname, "gitea", "admin", "user", "create", "--username", "tester",
		"--password", "Tester-pass-12345", "--email", "tester@example.com", "--admin", "--must-change-password=false")
	tok := strings.TrimSpace(dockerT(t, time.Minute, "exec", "-u", "git", gname, "gitea", "admin", "user", "generate-access-token",
		"--username", "tester", "--token-name", "upd", "--scopes", "all", "--raw"))
	call := func(method, path string, body any) (int, []byte, error) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, base+path, rd)
		req.Header.Set("Authorization", "token "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b, nil
	}
	if code, b, err := call("POST", "/api/v1/user/repos", map[string]any{"name": "upd"}); err != nil || code != 201 {
		t.Fatalf("create repo: %d %s %v", code, b, err)
	}

	// Issues all the time, one after another.
	var mu sync.Mutex
	acked := map[string]time.Time{}
	failed := 0
	var failures []string // the first few, with when and what Gitea answered
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			title := fmt.Sprintf("issue-%05d", i)
			sent := time.Now()
			code, body, err := call("POST", "/api/v1/repos/tester/upd/issues", map[string]any{"title": title})
			mu.Lock()
			if err == nil && code == 201 {
				acked[title] = sent
			} else {
				failed++
				if len(failures) < 10 {
					why := fmt.Sprint(err)
					if err == nil {
						why = fmt.Sprintf("HTTP %d %s", code, strings.TrimSpace(string(body)))
					}
					failures = append(failures, fmt.Sprintf("%s %s: %s", sent.Format("15:04:05.000"), title, why))
				}
			}
			mu.Unlock()
			time.Sleep(100 * time.Millisecond) // pacing between issues, not a wait for a condition
		}
	}()
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(acked)
	}
	waitFor(t, "30 issues before the update", 3*time.Minute, func() error {
		if c := count(); c < 30 {
			return fmt.Errorf("%d", c)
		}
		return nil
	})
	before := count()
	start := time.Now()
	runs := r.rollAll(newImg, "n2")
	took := time.Since(start)
	during := count() - before
	waitFor(t, "30 more issues after the update", 3*time.Minute, func() error {
		if c := count() - before - during; c < 30 {
			return fmt.Errorf("%d", c)
		}
		return nil
	})
	close(stop)
	<-done

	// Every acknowledged issue is there.
	have := map[string]int{}
	for page := 1; ; page++ {
		code, b, err := call("GET", fmt.Sprintf("/api/v1/repos/tester/upd/issues?state=all&type=issues&limit=50&page=%d", page), nil)
		if err != nil || code != 200 {
			t.Fatalf("list issues: %d %v", code, err)
		}
		var list []struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(b, &list); err != nil {
			t.Fatal(err)
		}
		if len(list) == 0 {
			break
		}
		for _, is := range list {
			have[is.Title]++
		}
	}
	mu.Lock()
	var times []time.Time
	missing := 0
	for title, at := range acked {
		times = append(times, at)
		if have[title] == 0 {
			missing++
			if missing <= 10 {
				t.Errorf("issue %s was created (201) and is gone", title)
			}
		}
	}
	nAcked, nFailed := len(acked), failed
	for _, f := range failures {
		t.Logf("H: request that failed (not counted as created): %s", f)
	}
	extra := 0
	for title := range have {
		if _, ok := acked[title]; !ok {
			extra++
		}
	}
	t.Logf("H: issues present that were never answered 201 (a failed request that did run): %d", extra)
	mu.Unlock()
	for title, c := range have {
		if c > 1 {
			t.Errorf("issue %s is there %d times", title, c)
		}
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	var gap time.Duration
	var gapAt time.Time
	for i := 1; i < len(times); i++ {
		if d := times[i].Sub(times[i-1]); d > gap {
			gap, gapAt = d, times[i-1]
		}
	}
	gNow := strings.Fields(dockerT(t, time.Minute, "inspect", "--format", "{{.State.StartedAt}} {{.RestartCount}} {{.State.Running}}", gname))
	if len(gNow) != 3 || gNow[0] != gStarted || gNow[1] != "0" || gNow[2] != "true" {
		t.Errorf("Gitea was restarted: started %s, now %v", gStarted, gNow)
	}
	t.Logf("H: update of 3 computers with %d lines in %s; issues created (201): %d (%d during the update), failed requests %d, present %d of %d; longest gap between created issues %s at %s; Gitea never restarted (started %s)",
		runs, took.Round(time.Second), nAcked, during, nFailed, nAcked-missing, nAcked, gap.Round(10*time.Millisecond), gapAt.Format("15:04:05.000"), gStarted)
	r.allOn(newImg)
	r.noAside()
	r.healthyNow(5 * time.Minute)
}

// ---- I: the control panel's Update page on the real database ----

// TestDockerSelfUpdatePanel opens the real control panel of the first
// updated computer in Playwright's own headless Chromium and keeps it open
// while the other computers are updated with the line the PAGE shows (plus
// --name, which this engine needs): it must name the right next computer,
// tick each off as it comes back, ask --yes for the old main computer, and
// end with every computer on the new version.
func TestDockerSelfUpdatePanel(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_I", "coyotedb/coyote:0.3.2"))
	r := newUpdRig(t, from, "n1", "n2", "n3")
	ctl, err := testports.Free()
	if err != nil {
		t.Fatal(err)
	}
	r.nodes[1].ctlPort = ctl
	r.formUpd()
	n2 := r.node("n2")
	if _, code := r.updateLine(newImg, n2, nil); code != 0 {
		t.Fatalf("n2: exit %d", code)
	}
	tok := r.linkFromExec(n2)
	link := fmt.Sprintf("http://127.0.0.1:%d/login#t=%s", ctl, tok)
	// The watcher runs from this tree's dashboard (its node_modules has
	// Playwright and its Chromium).
	dash, _ := filepath.Abs(filepath.Join("..", "..", "dashboard"))
	shots := env("COYOTE_UPD_SHOTS", t.TempDir())
	cmd := exec.Command("node", "tests/real/update-watch.mjs", link, shots)
	cmd.Dir = dash
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(os.Getenv("HOME"), ".local", "node", "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the page watcher: %v", err)
	}
	type row struct {
		Name       string `json:"name"`
		Done, Next bool
		Meta       string `json:"meta"`
	}
	type state struct {
		Event   string   `json:"event"`
		N       int      `json:"n"`
		Rows    []row    `json:"rows"`
		Line    string   `json:"line"`
		All     bool     `json:"all"`
		Version string   `json:"version"`
		Notices []string `json:"notices"`
	}
	states := make(chan state, 100)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var s state
			if json.Unmarshal(sc.Bytes(), &s) == nil {
				states <- s
			}
		}
		close(states)
	}()
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("page watcher stderr:\n%s", stderr.String())
		}
	}()
	expect := func(what string, ok func(state) bool) state {
		t.Helper()
		deadline := time.After(10 * time.Minute)
		for {
			select {
			case s, open := <-states:
				if !open {
					t.Fatalf("the page watcher ended before: %s\n%s", what, stderr.String())
				}
				if s.Event != "state" {
					continue
				}
				var names []string
				for _, r := range s.Rows {
					f := r.Name
					if r.Done {
						f += "✓"
					}
					if r.Next {
						f += "→"
					}
					names = append(names, f)
				}
				t.Logf("page state %d: %v next line %q every-computer=%v version %q", s.N, names, s.Line, s.All, s.Version)
				if ok(s) {
					return s
				}
			case <-deadline:
				t.Fatalf("the page did not show: %s", what)
			}
		}
	}
	isNext := func(s state, name string, done ...string) bool {
		for _, r := range s.Rows {
			if r.Next != (r.Name == name) {
				return false
			}
			if slices.Contains(done, r.Name) != r.Done {
				return false
			}
		}
		return len(s.Rows) == 3
	}
	run := func(line string, n node) {
		t.Helper()
		f := strings.Fields(line)
		if len(f) < 3 || f[0] != "docker" {
			t.Fatalf("the page's line %q", line)
		}
		args := append(f[1:], "--name", n.container())
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		t.Logf("ran the page's line on %s (+ --name): %v\n%s", n.name, err, indent(string(out)))
		if err != nil {
			t.Fatalf("%s: the page's line failed: %v", n.name, err)
		}
	}
	want := "docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock " + newImg + " update"
	s := expect("n2 ticked, n3 next with the line", func(s state) bool { return isNext(s, "n3", "n2") && s.Line == want })
	if s.Rows[0].Name != "n2" || s.Rows[1].Name != "n3" || s.Rows[2].Name != "n1" {
		t.Errorf("order %v, want n2, n3, n1 (copies, then the main computer)", s.Rows)
	}
	run(s.Line, r.node("n3"))
	s = expect("n3 ticked, n1 (old main) next with --yes", func(s state) bool { return isNext(s, "n1", "n2", "n3") && s.Line == want+" --yes" })
	run(s.Line, r.node("n1"))
	expect("every computer ticked", func(s state) bool { return isNext(s, "", "n1", "n2", "n3") && s.All })
	t.Logf("screenshots of each state: %s", shots)
	r.allOn(newImg)
	r.noAside()
	r.healthyNow(5 * time.Minute)
}
