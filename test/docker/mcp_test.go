//go:build docker

package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpExec is the command the control panel's Coding agents page and the
// website give Docker users (dashboard/src/screens/Agents.tsx DOCKER_EXEC),
// with this test's container name in place of "coyote".
func mcpExec(container string, extra ...string) []string {
	return append([]string{"exec", "-i", container, "coyote", "mcp"}, extra...)
}

// TestDockerMCP runs `docker exec -i <container> coyote mcp` exactly as a
// coding tool on the Docker host starts it (the official MCP Go SDK client
// as that tool, over the docker command's stdin and stdout) against a
// real cluster in containers: two data computers and a witness. It checks
// the protocol stream is clean (no TTY or log noise on stdout), the
// read-only tools, the refusals, that the connection string and the
// certificate the tools give work for an app OUTSIDE the container, the
// change tools with --allow-writes (a database and its own user, used from
// outside), that the server goes away when the coding tool does, and that
// `coyote agent-setup` inside a container writes nothing and points to the
// docker exec form instead.
func TestDockerMCP(t *testing.T) {
	img := image(t)
	r := newRig(t, img)
	n1, n2, w := r.node("n1"), r.node("n2"), r.node("w")
	t.Logf("ports published on %s: n1 %d/%d, n2 %d/%d, witness %d", r.bind,
		n1.clusterPort, n1.clientPort, n2.clusterPort, n2.clientPort, w.clusterPort)

	r.start(n1, "up", "")
	r.waitHealthy(n1, "n1", nil, 5*time.Minute)
	r.start(n2, "join", r.invite(n1))
	r.waitHealthy(n1, "n1", []string{"n2"}, 10*time.Minute)
	r.start(w, "witness", r.invite(n1))
	waitFor(t, "witness in the cluster", 5*time.Minute, func() error {
		s, err := r.status(n1)
		if err != nil {
			return err
		}
		if st, _ := s.state("w"); st != "witness" {
			return fmt.Errorf("witness is %q", st)
		}
		return nil
	})
	// The reader role (D77) is made by the main computer's agent.
	waitFor(t, "coyote_reader on n1", 2*time.Minute, func() error {
		out, err := r.admin(n1, "SELECT count(*) FROM pg_roles WHERE rolname = 'coyote_reader'")
		if err != nil {
			return err
		}
		if out != "1" {
			return fmt.Errorf("roles: %s", out)
		}
		return nil
	})
	if _, err := r.admin(n1, "CREATE TABLE mcpdk (x int); INSERT INTO mcpdk VALUES (7)"); err != nil {
		t.Fatal(err)
	}
	wantHosts := []string{fmt.Sprintf("host.docker.internal:%d", n1.clientPort), fmt.Sprintf("host.docker.internal:%d", n2.clientPort)}

	t.Run("raw stdio", func(t *testing.T) { mcpRawStdio(t, n1) })

	// ---- read only (the page's command as it is) ----
	ro, roErr := mcpDockerSession(t, n1)
	tools, err := ro.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools.Tools {
		names = append(names, tl.Name)
	}
	for _, want := range []string{"status", "list_databases", "inspect_schema", "run_readonly_sql", "get_connection_string", "create_database", "create_app_user"} {
		if !slices.Contains(names, want) {
			t.Errorf("tool list lacks %s: %v", want, names)
		}
	}
	t.Logf("tools: %v", names)
	if init := ro.InitializeResult(); init == nil || init.ServerInfo == nil || init.ServerInfo.Name != "coyotedb" {
		t.Errorf("handshake: %+v", init)
	} else {
		t.Logf("handshake: server %s %s", init.ServerInfo.Name, init.ServerInfo.Version)
		if strings.Contains(init.Instructions, "agent-setup") || !strings.Contains(init.Instructions, "docker exec -i coyote coyote mcp --allow-writes") {
			t.Errorf("instructions in a container should tell the docker exec way to turn changes on:\n%s", init.Instructions)
		}
	}

	st := dmcpOK(t, ro, "status", nil, nil)
	if !strings.Contains(st, "n1") || !strings.Contains(st, "n2") {
		t.Errorf("status does not name n1 and n2:\n%s", st)
	}
	dbs := dmcpOK(t, ro, "list_databases", nil, nil)
	if !strings.Contains(dbs, `"app"`) {
		t.Errorf("list_databases lacks app:\n%s", dbs)
	}
	if out := dmcpOK(t, ro, "run_readonly_sql", map[string]any{"sql": "SELECT x + 35 AS answer FROM mcpdk"}, nil); !strings.Contains(out, "42") {
		t.Errorf("SELECT: %s", out)
	}
	if out := dmcpOK(t, ro, "inspect_schema", map[string]any{"database": "app"}, nil); !strings.Contains(out, "mcpdk") {
		t.Errorf("inspect_schema lacks mcpdk:\n%s", out)
	}
	dmcpRefused(t, ro, "run_readonly_sql", map[string]any{"sql": "INSERT INTO mcpdk VALUES (8)"})
	if out, _ := r.admin(n1, "SELECT count(*) FROM mcpdk"); out != "1" {
		t.Errorf("the refused INSERT changed the table: %s rows", out)
	}
	if out := dmcpRefused(t, ro, "run_readonly_sql", map[string]any{"sql": "SELECT rolname, rolpassword FROM pg_authid"}); strings.Contains(out, "SCRAM-SHA-256$") {
		t.Errorf("pg_authid refusal shows a verifier: %s", out)
	}
	off := dmcpRefused(t, ro, "create_database", map[string]any{"name": "shop"})
	if strings.Contains(off, "agent-setup") || !strings.Contains(off, "docker exec -i coyote coyote mcp --allow-writes") {
		t.Errorf("changes-off answer in a container should give the docker exec way:\n%s", off)
	}

	// The connection string, for an app outside the container.
	var cs connAnswer
	dmcpOK(t, ro, "get_connection_string", nil, &cs)
	u, err := url.Parse(cs.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(u.Host, ","); !slices.Equal(got, wantHosts) {
		t.Errorf("connection_string hosts %v, want the advertised host addresses %v", got, wantHosts)
	}
	t.Logf("get_connection_string: hosts %s, ca_file %s, sslrootcert %s", u.Host, cs.CAFile, u.Query().Get("sslrootcert"))
	t.Logf("ca_note: %s", cs.CANote)
	t.Logf("other_computers: %s", cs.OtherComputers)
	if cs.CAFile != "/data/coyote/ca.crt" {
		t.Errorf("ca_file %q", cs.CAFile)
	}
	copied := filepath.Join(t.TempDir(), "copied-ca.crt")
	dockerT(t, time.Minute, "cp", n1.container()+":"+cs.CAFile, copied)
	want, _ := os.ReadFile(copied)
	if cs.CACertificate == "" || cs.CACertificate != string(want) {
		t.Errorf("ca_certificate (%d bytes) is not the container's %s (%d bytes)", len(cs.CACertificate), cs.CAFile, len(want))
	}
	if !strings.Contains(cs.CANote, "docker cp coyote:/data/coyote/ca.crt") || strings.Contains(cs.OtherComputers, "works as is") {
		t.Errorf("a container's answer must say ca_file is inside the container and how to get it out:\nca_note: %s\nother_computers: %s", cs.CANote, cs.OtherComputers)
	}
	// What the AI is told to do: save ca_certificate as a file in the
	// project and point sslrootcert at it. Then the app, outside, connects.
	saved := filepath.Join(t.TempDir(), "coyote-ca.crt")
	if cs.CACertificate == "" {
		saved = copied // (already an error above) go on with the docker cp copy
	} else if err := os.WriteFile(saved, []byte(cs.CACertificate), 0o644); err != nil {
		t.Fatal(err)
	}
	r.outsideQuery(t, cs.URL, saved, "SELECT current_user || ' ' || current_database() || ' ' || NOT pg_is_in_recovery()", "app app true")
	r.outsideQuery(t, cs.SingleHostURL, saved, "SELECT current_user", "app")

	// ---- with --allow-writes ----
	rw, rwErr := mcpDockerSession(t, n1, "--allow-writes")
	created := dmcpOK(t, rw, "create_database", map[string]any{"name": "shop"}, nil)
	t.Logf("create_database: %s", firstLine(created))
	var user struct {
		User string     `json:"user"`
		Conn connAnswer `json:"connection"`
	}
	dmcpOK(t, rw, "create_app_user", map[string]any{"database": "shop"}, &user)
	if user.User != "shop_app" || user.Conn.CACertificate == "" {
		t.Errorf("create_app_user: user %q, ca_certificate %d bytes", user.User, len(user.Conn.CACertificate))
	}
	pw := ""
	if uu, err := url.Parse(user.Conn.URL); err == nil {
		pw, _ = uu.User.Password()
	}
	r.outsideQuery(t, user.Conn.URL, saved,
		"CREATE TABLE orders (id int PRIMARY KEY); INSERT INTO orders VALUES (1), (2); SELECT current_user || ' ' || count(*) FROM orders", "shop_app 2")
	if out := dmcpOK(t, ro, "run_readonly_sql", map[string]any{"database": "shop", "sql": "SELECT count(*) AS n FROM orders"}, nil); !strings.Contains(out, "2") {
		t.Errorf("reader cannot see the new table: %s", out)
	}

	// A copy cannot make users: the answer names the main computer.
	rw2, _ := mcpDockerSession(t, n2, "--allow-writes")
	nm := dmcpRefused(t, rw2, "create_app_user", map[string]any{"database": "shop", "user": "other_app"})
	if !strings.Contains(nm, "n1") {
		t.Errorf("copy's refusal does not name n1: %s", nm)
	}
	t.Logf("create_app_user on the copy n2: %s", nm)
	_ = rw2.Close()

	// ---- the coding tool quits ----
	for name, cs := range map[string]*mcp.ClientSession{"read-only": ro, "allow-writes": rw} {
		if err := cs.Close(); err != nil {
			t.Errorf("%s session close: %v", name, err)
		}
	}
	for name, b := range map[string]*bytes.Buffer{"read-only": roErr, "allow-writes": rwErr} {
		if s := strings.TrimSpace(b.String()); s != "" {
			t.Errorf("%s session: docker exec wrote to stderr: %s", name, s)
		}
	}
	r.waitNoMCP(t, n1)
	r.waitNoMCP(t, n2)

	// A coding tool killed hard: its docker client dies; the server in the
	// container must not stay behind.
	killed := exec.Command("docker", mcpExec(n1.container())...)
	stdin, _ := killed.StdinPipe()
	stdout, _ := killed.StdoutPipe()
	if err := killed.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || !strings.Contains(line, `"id":1`) {
		t.Fatalf("initialize: %q %v", line, err)
	}
	r.waitMCPCount(t, n1, 1)
	_ = killed.Process.Kill()
	_ = killed.Wait()
	d := r.waitNoMCP(t, n1)
	t.Logf("docker client killed (SIGKILL): coyote mcp in the container gone after %s", d.Round(100*time.Millisecond))

	// ---- logs ----
	log := dockerT(t, time.Minute, "exec", n1.container(), "cat", "/data/coyote/logs/mcp.log")
	if !strings.Contains(log, "name=create_app_user") || !strings.Contains(log, "mcp start") {
		t.Errorf("mcp.log lacks the calls:\n%s", tail(log, 20))
	}
	appPW := ""
	if uu, err := url.Parse(cs.URL); err == nil {
		appPW, _ = uu.User.Password()
	}
	logs, _ := docker(context.Background(), "logs", n1.container())
	coy := dockerT(t, time.Minute, "exec", n1.container(), "cat", "/data/coyote/logs/coyote.log")
	for _, secret := range []string{pw, appPW} {
		if secret == "" {
			t.Errorf("no password to look for")
			continue
		}
		for where, text := range map[string]string{"mcp.log": log, "docker logs": logs, "coyote.log": coy} {
			if strings.Contains(text, secret) {
				t.Errorf("a password is in %s", where)
			}
		}
	}

	// ---- agent-setup inside the container ----
	out, err := docker(context.Background(), "exec", n1.container(), "coyote", "agent-setup", "--allow-writes")
	t.Logf("docker exec coyote agent-setup: err=%v\n%s", err, out)
	if err == nil || !strings.Contains(err.Error()+out, "claude mcp add coyotedb -- docker exec -i coyote coyote mcp") {
		t.Errorf("agent-setup in a container should refuse and give the docker exec form: %v\n%s", err, out)
	}
	if ls := dockerT(t, time.Minute, "exec", n1.container(), "ls", "-A", "/data"); strings.Contains(ls, ".mcp.json") || strings.Contains(ls, "AGENTS.md") {
		t.Errorf("agent-setup wrote into the container's /data: %s", ls)
	}
}

type connAnswer struct {
	URL            string `json:"connection_string"`
	SingleHostURL  string `json:"single_host_connection_string"`
	EnvLine        string `json:"env_line"`
	CAFile         string `json:"ca_file"`
	CACertificate  string `json:"ca_certificate"`
	CANote         string `json:"ca_note"`
	OtherComputers string `json:"other_computers"`
}

// mcpRawStdio speaks JSON-RPC to the page's command by hand: every line
// on stdout must be a JSON-RPC message (docker exec -i without -t gives no
// TTY, so no echo and no \r), nothing on stderr, and the process ends with
// exit 0 soon after its input closes. Without -i the server gets no input
// at all and must end at once, not hang.
func mcpRawStdio(t *testing.T, n node) {
	cmd := exec.Command("docker", mcpExec(n.container())...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"status","arguments":{}}}`,
	}
	for _, q := range reqs {
		fmt.Fprintln(stdin, q)
	}
	rd := bufio.NewReader(stdout)
	got := map[float64]bool{}
	var raw []string
	for len(got) < 3 {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("stdout ended after %d answers: %v (stderr %q)", len(got), err, errb.String())
		}
		raw = append(raw, line)
		if strings.Contains(line, "\r") {
			t.Errorf("a carriage return on stdout (a TTY?): %q", firstLine(line))
		}
		var m struct {
			JSONRPC string   `json:"jsonrpc"`
			ID      *float64 `json:"id"`
			Error   any      `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil || m.JSONRPC != "2.0" {
			t.Fatalf("not a JSON-RPC message on stdout: %q", firstLine(line))
		}
		if m.Error != nil {
			t.Errorf("error answer: %s", firstLine(line))
		}
		if m.ID != nil {
			got[*m.ID] = true
		}
	}
	closed := time.Now()
	_ = stdin.Close()
	rest, _ := io.ReadAll(rd)
	err := cmd.Wait()
	took := time.Since(closed)
	if err != nil {
		t.Errorf("docker exec ended with %v after stdin closed", err)
	}
	if s := strings.TrimSpace(string(rest)); s != "" {
		t.Errorf("more on stdout after the answers: %q", firstLine(s))
	}
	if s := strings.TrimSpace(errb.String()); s != "" {
		t.Errorf("stderr: %q", s)
	}
	if took > 10*time.Second {
		t.Errorf("took %s to end after stdin closed", took)
	}
	t.Logf("raw stdio: %d lines, all JSON-RPC; exit 0 %s after stdin closed", len(raw), took.Round(10*time.Millisecond))

	// Without -i (a common slip): no input, so the server ends at once.
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "exec", n.container(), "coyote", "mcp").CombinedOutput()
	t.Logf("without -i: ended after %s, err=%v, output %q", time.Since(start).Round(10*time.Millisecond), err, firstLine(string(out)))
	if ctx.Err() != nil {
		t.Errorf("without -i it hung")
	}
}

// mcpDockerSession starts the page's command as a coding tool does and
// returns the session and what docker exec wrote to stderr.
func mcpDockerSession(t *testing.T, n node, extra ...string) (*mcp.ClientSession, *bytes.Buffer) {
	t.Helper()
	cmd := exec.Command("docker", mcpExec(n.container(), extra...)...)
	errb := &bytes.Buffer{}
	cmd.Stderr = errb
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "dockertest", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("start %v: %v (stderr %q)", redact(cmd.Args), err, errb.String())
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, errb
}

func dmcpCall(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", tool, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func dmcpOK(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, out any) string {
	t.Helper()
	text, isErr := dmcpCall(t, cs, tool, args)
	if isErr {
		t.Fatalf("%s failed: %s", tool, text)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Fatalf("%s: not JSON: %v", tool, err)
		}
	}
	return text
}

func dmcpRefused(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	text, isErr := dmcpCall(t, cs, tool, args)
	if !isErr {
		t.Fatalf("%s was not refused: %s", tool, firstLine(text))
	}
	if !strings.Contains(text, "Next") {
		t.Errorf("%s refusal has no next step: %s", tool, text)
	}
	return text
}

// outsideQuery connects from the Docker host (outside every container)
// with a connection string a tool returned, sslrootcert pointed at ca (as
// the tool's answer tells the AI to), and checks one answer. Its hosts are
// the advertised name host.docker.internal, which this host resolves to
// the address the ports are published on (on another computer it would
// be that computer's address); the certificate is checked against the
// name in the string (verify-full).
func (r *rig) outsideQuery(t *testing.T, connStr, ca, sql, want string) {
	t.Helper()
	u, err := url.Parse(connStr)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("sslmode") != "verify-full" {
		t.Errorf("sslmode %q", q.Get("sslmode"))
	}
	q.Set("sslrootcert", ca)
	u.RawQuery = q.Encode()
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		t.Fatal(err)
	}
	cfg.LookupFunc = func(ctx context.Context, host string) ([]string, error) {
		if host == "host.docker.internal" {
			return []string{r.bind}, nil
		}
		return net.DefaultResolver.LookupHost(ctx, host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect from outside the container: %v", err)
	}
	defer c.Close(context.Background())
	stmts := strings.Split(sql, "; ")
	for _, s := range stmts[:len(stmts)-1] {
		if _, err := c.Exec(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	var got string
	if err := c.QueryRow(ctx, stmts[len(stmts)-1]).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("from outside: %q, want %q", got, want)
	}
	t.Logf("from outside the container (TLS verify-full, %s): %q", cfg.User, got)
}

// mcpProcs counts `coyote mcp` processes in a container (docker top runs
// on the host, so the image needs no ps).
func (r *rig) mcpProcs(n node) (int, error) {
	out, err := docker(context.Background(), "top", n.container(), "-o", "pid,args")
	if err != nil {
		return 0, err
	}
	c := 0
	for l := range strings.Lines(out) {
		if strings.Contains(l, "coyote mcp") {
			c++
		}
	}
	return c, nil
}

func (r *rig) waitMCPCount(t *testing.T, n node, want int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("%d coyote mcp in %s", want, n.name), 30*time.Second, func() error {
		c, err := r.mcpProcs(n)
		if err != nil {
			return err
		}
		if c != want {
			return fmt.Errorf("%d running", c)
		}
		return nil
	})
}

func (r *rig) waitNoMCP(t *testing.T, n node) time.Duration {
	t.Helper()
	return waitFor(t, "no coyote mcp left in "+n.name, 30*time.Second, func() error {
		c, err := r.mcpProcs(n)
		if err != nil {
			return err
		}
		if c != 0 {
			return fmt.Errorf("%d still running", c)
		}
		return nil
	})
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	if len(l) > 300 {
		l = l[:300] + "..."
	}
	return l
}
