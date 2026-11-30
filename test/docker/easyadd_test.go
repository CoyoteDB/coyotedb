//go:build docker

package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/netdetect"
	"coyotedb.com/coyote/internal/pg"
	"coyotedb.com/coyote/test/testports"
)

// The witness's one-line Docker paste (easy add, 2026-11-29), exactly as
// `coyote invite --witness` prints it under "Linux with Docker":
//
//	docker run -d --name coyote-witness --restart unless-stopped … --network host
//	  -v coyote-witness:/data IMAGE setup; echo CODE | docker exec -i coyote-witness coyote witness
//
// The test takes the printed line and runs both halves as a shell would.
// Changed only so it can share one Docker engine with other tests: the
// container and volume get this test's names, and both computers get
// their own ports (all containers share the engine's host network, as
// separate computers each have their own). The image is built from the
// tree with its own name baked in (COYOTE_IMAGE), so the printed line names
// the image under test. On Docker Desktop --network host is the engine's
// virtual machine, where both containers live: enough for this test (on
// real computers it is each computer's own network).
func TestEasyDockerWitnessOnePaste(t *testing.T) {
	img := env("COYOTE_DOCKER_IMAGE", "coyote-test/coyote:dev")
	img = buildImage(t, img, "COYOTE_IMAGE="+img)

	first, wit := prefix+"easy-a", prefix+"easy-w"
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		for _, c := range []string{first, wit} {
			_, _ = docker(ctx, "rm", "-f", "-v", c)
			_, _ = docker(ctx, "volume", "rm", "-f", c+"-data")
		}
	}
	cleanup()
	t.Cleanup(func() {
		if t.Failed() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			for _, c := range []string{first, wit} {
				out, _ := docker(ctx, "logs", "--tail", "40", c)
				t.Logf("---- docker logs %s ----\n%s", c, out)
			}
		}
		cleanup()
	})
	port := func() string {
		p, err := testports.Free()
		if err != nil {
			t.Fatal(err)
		}
		return strconv.Itoa(p)
	}

	// The first computer (the README's command-line way, host network).
	dockerT(t, 2*time.Minute, "run", "-d", "--name", first, "--network", "host", "--shm-size", "256m",
		"-v", first+"-data:/data", img, "up", "--name", "ea",
		"--listen", "127.0.0.1:"+port(), "--control-port", port(), "--pg-port", port(), "--client-port", port())
	waitStatusSays(t, first, "All good", 5*time.Minute)

	out := dockerT(t, time.Minute, "exec", first, "coyote", "invite", "--witness")
	if !strings.Contains(out, "Invite code for a witness") {
		t.Fatalf("invite --witness:\n%s", redactText(out))
	}
	// In a container the Docker line comes first.
	if i, j := strings.Index(out, "Linux with Docker"), strings.Index(out, "\nLinux:\n"); i < 0 || j < 0 || i > j {
		t.Fatalf("in a container the Docker line should come first:\n%s", redactText(out))
	}
	line := ""
	for i, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "Linux with Docker") {
			line = strings.TrimSpace(strings.Split(out, "\n")[i+1])
		}
	}
	run, exe, ok := strings.Cut(line, "; ")
	if !ok {
		t.Fatalf("not `docker run …; echo CODE | docker exec …`: %q", redactText(line))
	}
	left, right, ok := strings.Cut(exe, " | ")
	code, okc := strings.CutPrefix(left, "echo ")
	if !ok || !okc {
		t.Fatalf("second half is not `echo CODE | …`: %q", redactText(exe))
	}

	// This test's names and ports.
	listen, ctl := port(), port()
	run = strings.Replace(run, "--name coyote-witness ", "--name "+wit+" ", 1)
	run = strings.Replace(run, "-v coyote-witness:/data ", "-v "+wit+"-data:/data ", 1)
	right = strings.Replace(right, "docker exec -i coyote-witness ", "docker exec -i "+wit+" ", 1)
	if !strings.HasSuffix(run, " "+img+" setup") || !strings.Contains(run, wit) || !strings.Contains(right, wit) {
		t.Fatalf("unexpected Docker line shape: %q", redactText(line))
	}
	run += " --listen 127.0.0.1:" + listen + " --control-port " + ctl
	runArgs := strings.Fields(run)
	if runArgs[0] != "docker" {
		t.Fatalf("not a docker command: %q", run)
	}
	dockerT(t, 2*time.Minute, runArgs[1:]...)

	exeArgs := strings.Fields(right)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exeArgs[0], exeArgs[1:]...)
	cmd.Stdin = strings.NewReader(code + "\n")
	b, err := cmd.CombinedOutput()
	got := string(b)
	if err != nil || !strings.Contains(got, "Done: this computer is a witness of your database") ||
		!strings.Contains(got, "It starts again by itself after a restart (Docker's restart policy).") {
		t.Fatalf("docker exec … coyote witness: %v\n%s", err, redactText(got))
	}
	t.Logf("pasted line output:\n%s", got)

	// The code is in no container setting.
	if insp := dockerT(t, time.Minute, "inspect", wit); strings.Contains(insp, code) {
		t.Fatal("the invite code is in docker inspect")
	}
	if pol := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", wit)); pol != "unless-stopped" {
		t.Fatalf("restart policy %q", pol)
	}

	waitStatusSays(t, first, "watching (holds no data)", 2*time.Minute) // one data computer + a witness

	// Survives a restart: the container starts again as the witness.
	dockerT(t, 3*time.Minute, "restart", wit)
	waitStatusSays(t, wit, "witness", 2*time.Minute)
	waitStatusSays(t, first, "All good", 2*time.Minute)
}

// waitStatusSays waits until `coyote status` in container c contains want.
func waitStatusSays(t *testing.T, c, want string, within time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, _ := docker(ctx, "exec", c, "coyote", "status")
		cancel()
		if strings.Contains(out, want) {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("status in %s does not say %q after %s:\n%s", c, want, within, out)
		}
		time.Sleep(2 * time.Second) // polling interval
	}
}

// redactText hides invite codes in printed text.
func redactText(s string) string {
	return strings.Join(redact(strings.Split(s, " ")), " ")
}

// The Docker Desktop line (easy add, rounds 2 and 3), exactly as `coyote
// invite` prints it under "Docker Desktop (…)", pasted into zsh and bash:
// ports published, no address anywhere, the container named after this
// computer by --hostname "$(hostname)". Inside the container the only address is the
// container's own (D51), so the join announces none and the database
// finds the address it sees the computer at, and says so.
//
// The first computer is this computer itself (a native coyote built from
// the tree, on all interfaces, announcing its LAN address), as it would be
// another computer on the LAN: Docker Desktop hands the container's
// connections to it with the computer's own LAN address as the source,
// and the published port 7481 reaches the container. The line runs
// unchanged, so it needs this computer's ports 7481 (and for the data
// line 5432 and 127.0.0.1:7480) free; the test says so if not. First the
// witness line (zsh): the member must have this computer's name,
// sanitized. Then (the witness removed, a second native data computer
// given this computer's name) the data line (bash): refused for the name,
// then with --name refused by rule 1 (see below).
func TestEasyDockerDesktopOnePaste(t *testing.T) {
	if runtime.GOOS == "linux" {
		// Not a skipped check: the line under test is only printed for
		// Docker Desktop. The Linux lines have their own tests, which run
		// here (TestEasyDockerWitnessOnePaste, TestEasyDockerLinuxLinesAsPrinted).
		t.Skip("Docker Desktop line (macOS or Windows); the Linux lines are tested by TestEasyDockerWitnessOnePaste and TestEasyDockerLinuxLinesAsPrinted")
	}
	img := env("COYOTE_DOCKER_IMAGE", "coyote-test/coyote:dev")
	img = buildImage(t, img, "COYOTE_IMAGE="+img)
	for _, p := range []string{"0.0.0.0:7481", "0.0.0.0:5432", "127.0.0.1:7480"} {
		ln, err := net.Listen("tcp", p)
		if err != nil {
			t.Fatalf("the printed line publishes %s, which is in use on this computer: free it first (%v)", p, err)
		}
		ln.Close()
	}
	lan := lanIPv4(t)
	src, _ := filepath.Abs(env("COYOTE_DOCKER_SRC", filepath.Join("..", "..")))
	bin := filepath.Join(t.TempDir(), "coyote")
	build := exec.Command("go", "build", "-o", bin, "-ldflags", "-X coyotedb.com/coyote/internal/brand.DockerImage="+img, "./cmd/coyote")
	build.Dir = src
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build coyote: %v\n%s", err, out)
	}
	pgCache := env("COYOTE_PG_CACHE", filepath.Join(src, ".coyote-dev", "cache"))
	dir := filepath.Join(t.TempDir(), "first")
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		c := exec.CommandContext(ctx, bin, append(args, "--data-dir", dir)...)
		c.Env = append(os.Environ(), "COYOTE_PG_CACHE="+pgCache)
		out, err := c.CombinedOutput()
		return string(out), err
	}

	names := []string{"coyote-witness", "coyote"}
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		for _, c := range names {
			_, _ = docker(ctx, "rm", "-f", "-v", c)
		}
		for _, v := range []string{"coyote-witness", "coyote-data"} {
			_, _ = docker(ctx, "volume", "rm", "-f", v)
		}
	}
	// The line names its container and volume as a person's would be; a
	// leftover of that name from anything else would be removed by this
	// test, so refuse instead.
	for _, c := range names {
		if out, _ := docker(context.Background(), "ps", "-a", "-q", "--filter", "name=^/"+c+"$"); strings.TrimSpace(out) != "" {
			t.Fatalf("a container named %s exists already on this Docker; this test runs the printed line unchanged and needs that name free", c)
		}
	}
	t.Cleanup(cleanup)

	port := func() string {
		p, err := testports.Free()
		if err != nil {
			t.Fatal(err)
		}
		return strconv.Itoa(p)
	}
	cport := port()
	first := exec.Command(bin, "up", "--data-dir", dir, "--name", "ea", "--listen", "0.0.0.0:"+cport, "--advertise", net.JoinHostPort(lan, cport),
		"--control-port", port(), "--pg-port", port(), "--client-port", port())
	first.Env = append(os.Environ(), "COYOTE_PG_CACHE="+pgCache)
	var firstOut lockedBuf
	first.Stdout, first.Stderr = &firstOut, &firstOut
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = first.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = first.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Minute):
			_ = first.Process.Kill()
			<-done
		}
		if t.Failed() {
			t.Logf("---- first computer ----\n%s", tail(firstOut.String(), 40))
		}
	})
	status := func(want string, within time.Duration) string {
		t.Helper()
		deadline := time.Now().Add(within)
		for {
			out, _ := run("status")
			if strings.Contains(out, want) {
				return out
			}
			if time.Now().After(deadline) {
				t.Fatalf("status does not say %q after %s:\n%s", want, within, out)
			}
			time.Sleep(time.Second) // polling interval
		}
	}
	status("All good", 5*time.Minute)

	// The name the member must get: this computer's own host name,
	// sanitized as for a native join (the line passes it with
	// --hostname "$(hostname)").
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	hostName := pg.SanitizeName(host)
	want := "Using " + net.JoinHostPort(lan, "7481") + ": the address your database sees this computer at."
	// shell runs line as a person's paste: the shell itself (zsh or bash,
	// the two a Mac terminal has) fills in "$(hostname)".
	shell := func(sh, name, line string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		b, err := exec.CommandContext(ctx, sh, "-c", line).CombinedOutput()
		got := string(b)
		t.Logf("%s output:\n%s", sh, strings.ReplaceAll(redactText(got), lan, "LAN-ADDRESS"))
		return got, err
	}
	fail := func(what, name, got string, err error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		logs, _ := docker(ctx, "logs", "--tail", "40", name)
		t.Fatalf("%s: %v\n%s\n---- docker logs ----\n%s", what, err, redactText(got), logs)
	}
	const header = "Docker Desktop (in the Mac Terminal, or PowerShell on Windows; not cmd):"
	paste := func(role, sh, done string, wantErr bool) (name, code string) {
		t.Helper()
		args := []string{"invite"}
		if role == "witness" {
			args = append(args, "--witness")
		}
		out, err := run(args...)
		if err != nil {
			t.Fatalf("invite: %v\n%s", err, redactText(out))
		}
		line := ""
		ls := strings.Split(out, "\n")
		for i, l := range ls {
			if l == header && i+1 < len(ls) {
				line = strings.TrimSpace(ls[i+1])
			}
		}
		_, exe, ok := strings.Cut(line, " setup; ")
		left, right, ok2 := strings.Cut(exe, " | ")
		code, ok3 := strings.CutPrefix(left, "echo ")
		ea := strings.Fields(right)
		if !ok || !ok2 || !ok3 || len(ea) < 4 || strings.Contains(line, "--advertise") || strings.Contains(line, "--network") ||
			!strings.Contains(line, ` --hostname "$(hostname)" `) {
			t.Fatalf("not the Docker Desktop line: %q", redactText(line))
		}
		name = ea[3]
		got, err := shell(sh, name, line)
		if (err != nil) != wantErr || !strings.Contains(got, done) || !strings.Contains(got, want) {
			fail(role+" line in "+sh, name, got, err)
		}
		if insp := dockerT(t, time.Minute, "inspect", name); strings.Contains(insp, code) {
			t.Fatal("the invite code is in docker inspect")
		}
		if h := strings.TrimSpace(dockerT(t, time.Minute, "exec", name, "hostname")); h != host {
			t.Fatalf("the container's host name is not this computer's (%d characters, want %d)", len(h), len(host))
		}
		return name, code
	}

	// The witness line, in zsh (the Mac's own shell).
	w, _ := paste("witness", "zsh", "Done: this computer is a witness of your database", false)
	st := status("watching (holds no data)", 2*time.Minute)
	wname := ""
	for _, l := range strings.Split(st, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[1] == "witness" {
			wname = f[0]
		}
	}
	if wname != hostName {
		t.Fatalf("the witness is named %q, want this computer's name sanitized (%q)", wname, hostName)
	}
	dockerT(t, 3*time.Minute, "restart", w)
	waitStatusSays(t, w, "witness", 2*time.Minute)
	status("All good", 2*time.Minute)
	// Make room for the data line (the same port 7481 on this computer).
	if out, err := run("remove", wname, "--yes"); err != nil {
		t.Fatalf("remove the witness %q: %v\n%s", wname, err, out)
	}
	dockerT(t, 2*time.Minute, "rm", "-f", "-v", w)
	dockerT(t, time.Minute, "volume", "rm", "-f", "coyote-witness")

	// A name clash: a second data computer (native, on this Mac, its own
	// folder and ports) takes this computer's name, as another computer
	// with the same host name would. The Docker Desktop data line then
	// asks for that same name and is refused, with how to fix it.
	dir2 := filepath.Join(t.TempDir(), "second")
	inv, err := run("invite")
	if err != nil {
		t.Fatalf("invite: %v\n%s", err, redactText(inv))
	}
	code2 := lineAfterHeader(t, inv, "The code alone")
	p2 := port()
	second := exec.Command(bin, "join", "--data-dir", dir2, "--name", hostName, "--listen", "0.0.0.0:"+p2, "--advertise", net.JoinHostPort(lan, p2),
		"--control-port", port(), "--pg-port", port(), "--client-port", port())
	second.Env = append(os.Environ(), "COYOTE_PG_CACHE="+pgCache)
	second.Stdin = strings.NewReader(code2 + "\n")
	var secondOut lockedBuf
	second.Stdout, second.Stderr = &secondOut, &secondOut
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = second.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = second.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Minute):
			_ = second.Process.Kill()
			<-done
		}
		if t.Failed() {
			t.Logf("---- second computer ----\n%s", tail(redactText(secondOut.String()), 40))
		}
	})
	deadline := time.Now().Add(5 * time.Minute)
	for !strings.Contains(secondOut.String(), "Keep this window open") {
		if time.Now().After(deadline) {
			t.Fatalf("the second computer did not join:\n%s", tail(redactText(secondOut.String()), 40))
		}
		time.Sleep(time.Second) // polling interval
	}

	// The data line, in bash: refused for the name, before anything else.
	d, code := paste("data", "bash", "Another computer in the database already has this name. Choose a different one with --name.", true)
	// The fix it names, with the same code (a refused join leaves it
	// unused): the database finds the address again, and then refuses
	// the container by rule 1, because the first computer here is this Mac
	// (macOS) and the container is Linux. A data computer needs a Linux
	// first computer on another computer, which this one-machine test
	// cannot give.
	got, err := shell("bash", d, "echo "+code+" | docker exec -i "+d+" coyote join --name "+d+"-data")
	if err == nil || !strings.Contains(got, "This computer is a different kind of computer") || !strings.Contains(got, want) {
		fail("data line again with --name", d, got, err)
	}
	out, err := run("status", "--json")
	var js struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	}
	if err != nil || json.Unmarshal([]byte(out), &js) != nil || len(js.Nodes) != 2 {
		t.Fatalf("want only the two native computers in the database: %v\n%s", err, out)
	}
}

// lineAfterHeader is the line after the first line that starts with
// header, trimmed.
func lineAfterHeader(t *testing.T, out, header string) string {
	t.Helper()
	ls := strings.Split(out, "\n")
	for i, l := range ls {
		if strings.HasPrefix(l, header) && i+1 < len(ls) {
			return strings.TrimSpace(ls[i+1])
		}
	}
	t.Fatalf("no %q in:\n%s", header, redactText(out))
	return ""
}

// lanIPv4 is this computer's LAN address (the one other computers on the
// network would use), never written anywhere.
func lanIPv4(t *testing.T) string {
	t.Helper()
	ifs, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var cgnat string
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			pn, ok := a.(*net.IPNet)
			if !ok || pn.IP.To4() == nil || pn.IP.IsLinkLocalUnicast() {
				continue
			}
			ip, _ := netip.AddrFromSlice(pn.IP.To4())
			if netdetect.ContainerPrivate(ip) {
				continue
			}
			if netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
				cgnat = ip.String()
				continue
			}
			return ip.String()
		}
	}
	if cgnat != "" {
		return cgnat
	}
	t.Fatal("this computer has no LAN address (IPv4) for the first computer to announce")
	return ""
}

// lockedBuf is a bytes.Buffer safe for a process's output and the test.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// The two Linux Docker lines (--network host), as printed, on a real Linux
// host: the witness line, then the data line. Only the container
// and volume names are changed (to this test's coyote-test-dk-* names);
// ports and everything else are the line's own, so this computer's ports
// 7481, 7480, 7432 and 5432 must be free. The first computer is a
// container on the host network on spare ports.
func TestEasyDockerLinuxLinesAsPrinted(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Fatal("this test runs the --network host lines, which are for Docker on Linux; run it on a Linux host with Docker (go test -tags docker -run TestEasyDockerLinuxLinesAsPrinted ./test/docker/)")
	}
	img := env("COYOTE_DOCKER_IMAGE", "coyote-test/coyote:dev")
	img = buildImage(t, img, "COYOTE_IMAGE="+img)
	for _, p := range []string{"7481", "7480", "7432", "5432"} {
		ln, err := net.Listen("tcp", ":"+p)
		if err != nil {
			t.Fatalf("the line uses port %s, which is in use on this computer: free it first (%v)", p, err)
		}
		ln.Close()
	}
	first, wit, dat := prefix+"easy-a", prefix+"easy-w", prefix+"easy-d"
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		for _, c := range []string{first, wit, dat} {
			_, _ = docker(ctx, "rm", "-f", "-v", c)
			_, _ = docker(ctx, "volume", "rm", "-f", c+"-data")
		}
	}
	cleanup()
	t.Cleanup(func() {
		if t.Failed() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			for _, c := range []string{first, wit, dat} {
				out, _ := docker(ctx, "logs", "--tail", "40", c)
				t.Logf("---- docker logs %s ----\n%s", c, out)
			}
		}
		cleanup()
	})
	port := func() string {
		p, err := testports.Free()
		if err != nil {
			t.Fatal(err)
		}
		return strconv.Itoa(p)
	}
	dockerT(t, 2*time.Minute, "run", "-d", "--name", first, "--network", "host", "--shm-size", "256m",
		"-v", first+"-data:/data", img, "up", "--name", "ea",
		"--listen", "0.0.0.0:"+port(), "--control-port", port(), "--pg-port", port(), "--client-port", port())
	waitStatusSays(t, first, "All good", 5*time.Minute)

	paste := func(role, name, done string) {
		t.Helper()
		args := []string{"exec", first, "coyote", "invite"}
		if role == "witness" {
			args = append(args, "--witness")
		}
		out := dockerT(t, time.Minute, args...)
		line := ""
		ls := strings.Split(out, "\n")
		for i, l := range ls {
			if strings.HasPrefix(l, "Linux with Docker") && i+1 < len(ls) {
				line = strings.TrimSpace(ls[i+1])
			}
		}
		pname, vol, cmd := "coyote", "coyote-data", "join"
		if role == "witness" {
			pname, vol, cmd = "coyote-witness", "coyote-witness", "witness"
		}
		runPart, exe, ok := strings.Cut(line, "; ")
		left, right, ok2 := strings.Cut(exe, " | ")
		code, ok3 := strings.CutPrefix(left, "echo ")
		if !ok || !ok2 || !ok3 || !strings.Contains(runPart, "--network host") || right != "docker exec -i "+pname+" coyote "+cmd {
			t.Fatalf("not the Linux Docker line: %q", redactText(line))
		}
		// This test's names; nothing else changes.
		runPart = strings.Replace(runPart, "--name "+pname+" ", "--name "+name+" ", 1)
		runPart = strings.Replace(runPart, "-v "+vol+":/data ", "-v "+name+"-data:/data ", 1)
		right = "docker exec -i " + name + " coyote " + cmd
		dockerT(t, 2*time.Minute, strings.Fields(runPart)[1:]...)
		ea := strings.Fields(right)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		c := exec.CommandContext(ctx, ea[0], ea[1:]...)
		c.Stdin = strings.NewReader(code + "\n")
		b, err := c.CombinedOutput()
		if err != nil || !strings.Contains(string(b), done) {
			t.Fatalf("%s line: %v\n%s", role, err, redactText(string(b)))
		}
		t.Logf("%s line (%s) output:\n%s", role, redactText(strings.Replace(line, code, "<CODE>", 1)), b)
		if insp := dockerT(t, time.Minute, "inspect", name); strings.Contains(insp, code) {
			t.Fatal("the invite code is in docker inspect")
		}
	}

	paste("witness", wit, "Done: this computer is a witness of your database")
	st := waitStatusSays(t, first, "watching (holds no data)", 2*time.Minute)
	t.Logf("first computer:\n%s", st)
	dockerT(t, 3*time.Minute, "restart", wit)
	waitStatusSays(t, wit, "witness", 2*time.Minute)
	wname := ""
	for _, l := range strings.Split(st, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[1] == "witness" {
			wname = f[0]
		}
	}
	dockerT(t, time.Minute, "exec", first, "coyote", "remove", wname, "--yes")
	dockerT(t, 2*time.Minute, "rm", "-f", "-v", wit)
	dockerT(t, time.Minute, "volume", "rm", "-f", wit+"-data")

	paste("data", dat, "Done: this computer is a data computer of your database")
	st = waitStatusSays(t, first, "Your data is saved on 2 computers", 3*time.Minute)
	t.Logf("first computer:\n%s", st)
	dockerT(t, 3*time.Minute, "restart", dat)
	waitStatusSays(t, first, "Your data is saved on 2 computers", 3*time.Minute)
}
