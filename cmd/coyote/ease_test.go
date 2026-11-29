package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/cluster"
)

// -h, --help and `help CMD` give the same friendly help, exit 0, on every
// command (audit #9).
func TestHelpOnEveryCommand(t *testing.T) {
	for _, name := range commandNames {
		var out1, out2, out3, errb bytes.Buffer
		if code := run([]string{name, "-h"}, &out1, &errb); code != 0 {
			t.Errorf("%s -h: exit %d: %s", name, code, errb.String())
		}
		if code := run([]string{name, "--help"}, &out2, &errb); code != 0 {
			t.Errorf("%s --help: exit %d", name, code)
		}
		if code := run([]string{"help", name}, &out3, &errb); code != 0 {
			t.Errorf("help %s: exit %d", name, code)
		}
		if out1.String() == "" || out1.String() != out2.String() || out1.String() != out3.String() {
			t.Errorf("%s: the three helps differ or are empty:\n%s\n--\n%s\n--\n%s", name, out1.String(), out2.String(), out3.String())
		}
		if strings.Contains(out1.String(), "-flag") || strings.Contains(out1.String(), "Usage of ") {
			t.Errorf("%s: Go's flag dump:\n%s", name, out1.String())
		}
	}
}

func TestHelpFixes(t *testing.T) {
	var out, errb bytes.Buffer
	run([]string{"backup", "check", "-h"}, &out, &errb)
	if !strings.HasPrefix(out.String(), "coyote backup check") || strings.Contains(out.String(), "restore --to") {
		t.Errorf("B6: backup check -h:\n%s", out.String())
	}
	out.Reset()
	run([]string{"service", "install", "-h"}, &out, &errb)
	if strings.Contains(out.String(), "-no-start service start") || !strings.Contains(out.String(), "--no-start") {
		t.Errorf("B7: service install -h:\n%s", out.String())
	}
	out.Reset()
	run([]string{"help"}, &out, &errb)
	for _, g := range []string{"Start\n", "Add a computer\n", "Connect an app\n", "Look\n", "Keep safe\n", "Change\n", "For coding tools\n"} {
		if !strings.Contains(out.String(), g) {
			t.Errorf("main help lacks group %q", g)
		}
	}
	if strings.Contains(out.String(), "coyote dev") {
		t.Errorf("main help shows `coyote dev`")
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"stauts"}, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "Did you mean: coyote status?") || !strings.Contains(errb.String(), "coyote help") {
		t.Fatalf("exit %d:\n%s", code, errb.String())
	}
	if n := strings.Count(strings.TrimSpace(errb.String()), "\n"); n > 1 {
		t.Fatalf("more than two lines:\n%s", errb.String())
	}
	errb.Reset()
	if code := run([]string{"status", "--bogus"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "coyote status --help") || strings.Contains(errb.String(), "-data-dir") {
		t.Fatalf("unknown option: exit %d:\n%s", code, errb.String())
	}
}

func TestParseTTL(t *testing.T) {
	for in, want := range map[string]time.Duration{"30m": 30 * time.Minute, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "1d12h": 36 * time.Hour, " 2H ": 2 * time.Hour} {
		if got, err := parseTTL(in); err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", in, got, err, want)
		}
	}
	for in, says := range map[string]string{"7": "has no unit", "8d": "at most 7d", "0m": "longer than zero", "soon": "not a time", "": "needs a time", "-1d": "not a time"} {
		if _, err := parseTTL(in); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v, want %q", in, err, says)
		}
	}
}

func TestConfirmTyped(t *testing.T) {
	var out bytes.Buffer
	c := console{in: strings.NewReader("node-b\n"), tty: true, out: &out}
	if r := confirmTyped(c, "Remove node-b?", "node-b", "coyote remove node-b --yes"); r != confirmYes {
		t.Fatalf("typed the name: %d", r)
	}
	out.Reset()
	c = console{in: strings.NewReader("yes\n"), tty: true, out: &out}
	if r := confirmTyped(c, "Remove node-b?", "node-b", "x"); r != confirmNo || !strings.Contains(out.String(), "Nothing was done") {
		t.Fatalf("typed something else: %d %s", r, out.String())
	}
	out.Reset()
	c = console{in: strings.NewReader(""), tty: true, out: &out}
	if r := confirmTyped(c, "Remove node-b?", "node-b", "x"); r != confirmNo {
		t.Fatalf("end of input: %d", r)
	}
	out.Reset()
	c = console{in: strings.NewReader("node-b\n"), tty: false, out: &out}
	if r := confirmTyped(c, "Remove node-b?", "node-b", "coyote remove node-b --yes"); r != confirmNoTerminal || !strings.Contains(out.String(), "coyote remove node-b --yes") {
		t.Fatalf("no terminal: %d %s", r, out.String())
	}
}

// A name or a setting key at the start of a sentence keeps its case (B3).
func TestUpperFirstKeepsNames(t *testing.T) {
	for in, want := range map[string]string{
		"node-b is already the main computer": "node-b is already the main computer",
		"lease_duration must be longer":       "lease_duration must be longer",
		"web1 does not answer":                "web1 does not answer",
		"`coyote status` lists them":          "`coyote status` lists them",
		"there is no computer called x":       "There is no computer called x",
		"":                                    "",
	} {
		if got := upperFirst(in); got != want {
			t.Errorf("upperFirst(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSettingKeys(t *testing.T) {
	for _, c := range []struct{ k, v, key, val string }{
		{"when-alone", "keep-going", "single_data_node_mode", cluster.ModeDegradeAfter},
		{"when-alone", "wait", "single_data_node_mode", cluster.ModeStrict},
		{"wait", "45s", "degrade_after", "45s"},
		{"gone-after", "30m", "gone_after", "30m"},
		{"lease_duration", "10s", "lease_duration", "10s"},
		{"single-data-node-mode", "strict", "single_data_node_mode", "strict"},
	} {
		k, v, err := settingKey(c.k, c.v)
		if err != nil || k != c.key || v != c.val {
			t.Errorf("%s=%s: %s=%s %v", c.k, c.v, k, v, err)
		}
	}
	if _, _, err := settingKey("when-alone", "maybe"); err == nil {
		t.Error("when-alone=maybe accepted")
	}
	if _, _, err := settingKey("colour", "red"); err == nil {
		t.Error("an unknown key accepted")
	}
}

// The plain status view: the verdict first, the computers, and each
// problem with one next step; the technical words only with --details.
func TestPlainStatusView(t *testing.T) {
	s := agent.DashStatus{Self: "id-a"}
	s.Cluster.PrimaryID, s.Cluster.PrimaryName, s.Cluster.LeaderID, s.Cluster.StandbyEligible = "id-a", "node-a", "id-a", true
	s.Nodes = []agent.DashMember{
		{MemberView: agent.MemberView{ID: "id-a", Name: "node-a", Role: "data", Suffrage: "voter", Primary: true, This: true, Reachable: true}},
		{MemberView: agent.MemberView{ID: "id-b", Name: "node-b", Role: "data", Suffrage: "voter", Reachable: true, Replication: "streaming (sync)"}},
		{MemberView: agent.MemberView{ID: "id-w", Name: "owl", Role: "witness", Suffrage: "voter", Reachable: true}},
	}
	var out bytes.Buffer
	printPlainStatus(&out, s, statusVerdict(s), false)
	text := out.String()
	if !strings.HasPrefix(text, "All good: ") {
		t.Fatalf("first line:\n%s", text)
	}
	for _, w := range []string{"COMPUTER", "node-a (this)", "main", "witness"} {
		if !strings.Contains(text, w) {
			t.Errorf("lacks %q:\n%s", w, text)
		}
	}
	for _, w := range []string{"Term", "term ", "Leader", "lease", "sync set", "vote"} {
		if strings.Contains(text, w) {
			t.Errorf("technical word %q in the plain view:\n%s", w, text)
		}
	}

	s.Nodes[1].Reachable = false
	s.Problems = []agent.Problem{{Code: "node_unreachable", Severity: "problem", Summary: "node-b does not answer this computer.", Commands: []string{"coyote up", "coyote service start"}}}
	out.Reset()
	printPlainStatus(&out, s, statusVerdict(s), false)
	text = out.String()
	if !strings.HasPrefix(text, "Needs attention: ") || !strings.Contains(text, "! node-b does not answer this computer. [node_unreachable]\n    Next: coyote up\n") ||
		strings.Contains(text, "coyote service start") {
		t.Fatalf("problem with one next step:\n%s", text)
	}
}

// One next step for every problem; a problem said twice is shown once;
// "nobody answers" gives address commands only with address evidence.
func TestPlainProblemsNextSteps(t *testing.T) {
	var out bytes.Buffer
	printPlainProblems(&out, []agent.Problem{
		{Code: "two_nodes", Summary: "node-a, the main computer, does not answer.", Fix: "Start node-a again. Then add a witness."},
		{Code: "main_unreachable", Summary: "node-a, the main computer, does not answer this computer."},
		{Code: "peers_unreachable", Summary: "None of your other computers answer.", Commands: []string{"coyote node set-address --local node-a NEWHOST:7481"}},
	}, []string{"node-a, the main computer, does not answer. More words."})
	text := out.String()
	if !strings.Contains(text, "[two_nodes]\n    Next: Start node-a again.\n") || strings.Contains(text, "[main_unreachable]") ||
		strings.Contains(text, "set-address") || strings.Contains(text, "More words") {
		t.Fatalf("problems:\n%s", text)
	}
}
