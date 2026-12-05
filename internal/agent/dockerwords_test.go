package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/backup"
	"coyotedb.com/coyote/internal/netdetect"
)

// GET /v1/connection's "outside" (D89) is what `coyote conninfo` prints in
// Docker: COYOTE_APP_HOSTS when set, else the cluster's hosts minus the
// container-only ones; nothing outside a container.
func TestOutsideView(t *testing.T) {
	ctx := context.Background()
	t.Setenv(netdetect.TestContainerEnv, "none")
	if v := outsideView(ctx, []string{"10.0.0.1:5432"}); v != nil {
		t.Fatalf("outside a container: %+v", v)
	}

	t.Setenv(netdetect.TestContainerEnv, "docker")
	t.Setenv(AppHostsEnv, "127.0.0.1:25432, 127.0.0.1:25433")
	v := outsideView(ctx, []string{"node1:5432", "node2:5432"})
	if v == nil || !v.FromEnv || !slices.Equal(v.Hosts, []string{"127.0.0.1:25432", "127.0.0.1:25433"}) || v.Error != "" {
		t.Fatalf("from the env: %+v", v)
	}

	t.Setenv(AppHostsEnv, "127.0.0.1")
	v = outsideView(ctx, []string{"node1:5432"})
	if v == nil || len(v.Hosts) != 0 || v.Hosts == nil || !strings.Contains(v.Error, AppHostsEnv) {
		t.Fatalf("a wrong env: %+v", v)
	}

	t.Setenv(AppHostsEnv, "")
	v = outsideView(ctx, []string{"10.0.0.1:5432", "172.18.0.2:5432"})
	if v == nil || v.FromEnv || !slices.Equal(v.Hosts, []string{"10.0.0.1:5432"}) || !slices.Equal(v.Dropped, []string{"172.18.0.2:5432"}) {
		t.Fatalf("no env: %+v", v)
	}

	t.Setenv(netdetect.TestContainerEnv, "kubernetes")
	if v := outsideView(ctx, []string{"10.0.0.1:5432"}); v != nil {
		t.Fatalf("kubernetes has no docker cp: %+v", v)
	}
}

func TestSignInHelp(t *testing.T) {
	t.Setenv(netdetect.TestContainerEnv, "docker")
	if h := signInHelp(); h.Container != "docker" {
		t.Fatalf("in docker: %+v", h)
	}
	t.Setenv(netdetect.TestContainerEnv, "none")
	if h := signInHelp(); h != (SignInHelp{}) {
		t.Fatalf("outside: %+v", h)
	}
}

func TestContainerDashboardCmd(t *testing.T) {
	if got := containerDashboardCmd("docker", "3f2a1b9c8d7e"); got != "docker exec 3f2a1b9c8d7e coyote dashboard" {
		t.Errorf("docker: %q", got)
	}
	if got := containerDashboardCmd("podman", ""); got != "podman exec CONTAINER coyote dashboard" {
		t.Errorf("podman without an ID: %q", got)
	}
}

// node_unreachable says docker start in a container, coyote up elsewhere.
func TestNodeUnreachableFixInDocker(t *testing.T) {
	st, s := threeNodes()
	s.Nodes[2].Reachable, s.Nodes[2].Report = false, nil
	fix := func() string {
		ps, _ := statusProblems(st, s, s.Nodes[0].Report, "n2", time.Now())
		for _, p := range ps {
			if p.Code == codeNodeUnreachable {
				return p.Fix + "\n" + p.Markdown
			}
		}
		t.Fatal("no node_unreachable")
		return ""
	}
	t.Setenv(netdetect.TestContainerEnv, "none")
	if f := fix(); !strings.Contains(f, "coyote up") || strings.Contains(f, "docker") {
		t.Errorf("outside a container: %s", f)
	}
	t.Setenv(netdetect.TestContainerEnv, "docker")
	if f := fix(); !strings.Contains(f, "Start its container again (docker start coyote on its computer, or the name docker ps -a shows there)") || strings.Contains(f, "coyote up") {
		t.Errorf("in docker: %s", f)
	}
}

// A time the agent writes into a text is sent next to it, as written and
// as a time, so the panel can show the browser's time (D89).
func TestTimeTexts(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)
	v := &BackupView{Gap: &BackupGapView{At: at, Reason: "the disk was nearly full"}}
	text := backupProblem(v, backup.PushState{}, at.Add(time.Hour))
	if v.ProblemAt == nil || !v.ProblemAt.Equal(at) || v.ProblemAtText == "" || !strings.Contains(text, "since "+v.ProblemAtText+":") {
		t.Fatalf("gap: %q at %v %q", text, v.ProblemAt, v.ProblemAtText)
	}
	v = &BackupView{}
	text = backupProblem(v, backup.PushState{FailingSince: at, LastError: "denied"}, at.Add(time.Hour))
	if v.ProblemAt == nil || !strings.Contains(text, "since "+v.ProblemAtText+": denied") {
		t.Fatalf("failing: %q %q", text, v.ProblemAtText)
	}
	v = &BackupView{LastError: "x"}
	if backupProblem(v, backup.PushState{}, at); v.ProblemAt != nil || v.ProblemAtText != "" {
		t.Fatalf("no time: %+v", v)
	}

	st, s := threeNodes()
	st.StandbyEligible, st.StandbyEligibleSince = false, at
	ps, _ := statusProblems(st, s, s.Nodes[0].Report, "n2", at.Add(time.Hour))
	found := false
	for _, p := range ps {
		if p.Code == codeOneCopy {
			found = true
			if p.SinceText == "" || !strings.Contains(p.Summary, " since "+p.SinceText+":") || !p.Since.Equal(at) {
				t.Errorf("one_copy: %q / %q", p.Summary, p.SinceText)
			}
		}
	}
	if !found {
		t.Fatal("no one_copy problem")
	}

	r := addrReport{Recorded: []string{"10.0.0.5:7481"}, LeaderContactMS: 1000, Since: at}
	p := addressProblem("n3", r, "n1", false, false, true, at, at)
	if p.SinceText == "" || !strings.HasSuffix(p.Summary, "since "+p.SinceText+".") {
		t.Errorf("address_unreachable: %q / %q", p.Summary, p.SinceText)
	}
}
