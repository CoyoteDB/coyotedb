package dockerupdate

import (
	"encoding/json"
	"strings"
	"testing"

	"coyotedb.com/coyote/internal/agent"
)

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
		ok   bool
	}{
		{"0.3.3", "0.3.2", 1, true},
		{"0.3.10", "0.3.9", 1, true},
		{"0.3.3", "0.3.3-test", 1, true},
		{"0.3.3-test", "0.3.2", 1, true},
		{"0.3.3-a", "0.3.3-b", -1, true},
		{"1.0.0", "0.9.9", 1, true},
		{"0.2.0", "0.2.0", 0, true},
		{"v0.2.0", "0.2.0", 0, true},
		{"dev", "0.3.2", 0, false},
		{"0.3", "0.3.2", 0, false},
		{"", "0.3.2", 0, false},
	} {
		got, ok := compareVersions(c.a, c.b)
		if got != c.want || ok != c.ok {
			t.Errorf("compareVersions(%q, %q) = %d, %v; want %d, %v", c.a, c.b, got, ok, c.want, c.ok)
		}
	}
}

// status builds a view from `coyote status --json` text, the way update
// reads it.
func statusView(t *testing.T, js string) view {
	t.Helper()
	var s agent.Status
	if err := json.Unmarshal([]byte(js), &s); err != nil {
		t.Fatal(err)
	}
	return viewOf(s)
}

const threeOld = `{"self":"id2","cluster":{"primary_name":"n1","leader_id":"id1","sync_set":["n2","n3"]},
"nodes":[
 {"id":"id1","name":"n1","role":"data","primary":true,"reachable":true,"report":{"state":"primary","postgres":{"running":true}}},
 {"id":"id2","name":"n2","role":"data","this":true,"reachable":true,"in_sync_set":true,"report":{"state":"standby","postgres":{"running":true,"streaming":true},"version":"0.3.3"}},
 {"id":"id3","name":"n3","role":"data","reachable":true,"in_sync_set":true,"report":{"state":"standby","postgres":{"running":true,"streaming":true}}},
 {"id":"id4","name":"w","role":"witness","reachable":true,"report":{"state":"witness"}}]}`

func TestNextStepOrder(t *testing.T) {
	v := statusView(t, threeOld)
	if why := v.notReady(); why != "" {
		t.Fatalf("notReady: %s", why)
	}
	got := v.nextStep("0.3.3", "LINE")
	if !strings.HasPrefix(got, "Next: run the same line on n3:\n  LINE") || !strings.Contains(got, "Then: w, n1, one at a time") {
		t.Errorf("next step: %q", got)
	}
	// n3 and w updated: the main computer last, on an earlier version: --yes.
	v.Members[2].Version, v.Members[3].Version = "0.3.3", "0.3.3"
	got = v.nextStep("0.3.3", "LINE")
	if !strings.Contains(got, "Last, the main computer n1") || !strings.Contains(got, "LINE --yes") {
		t.Errorf("last step: %q", got)
	}
	v.Members[0].Version = "0.3.3"
	if got = v.nextStep("0.3.3", "LINE"); got != "Every computer is on 0.3.3. Done." {
		t.Errorf("done: %q", got)
	}
	// A newer computer counts as on the target.
	v.Members[0].Version = "0.3.4"
	if got = v.nextStep("0.3.3", "LINE"); got != "Every computer is on 0.3.3. Done." {
		t.Errorf("newer: %q", got)
	}
}

// The old main computer after the switch-over of an update across a
// PostgreSQL minor (D70): it runs 18.6, the main computer n2 18.7, so it
// waits, its database stopped. Seen on Linux (2026-12-05) after a
// switch-over by hand before the main computer's line (the state a line
// stopped right after its switch-over leaves) and after starting a copy
// again on the older release: the line refused after a minute ("n1 is a
// copy that is not following") and the computer stayed stuck. Its own line must go on; any other computer's
// line must still wait for it.
const oldMainWaits = `{"self":"id1","cluster":{"primary_name":"n2","leader_id":"id2","sync_set":["n3"]},
"nodes":[
 {"id":"id1","name":"n1","role":"data","this":true,"reachable":true,"postgresql":"18.6","report":{"state":"waiting","message":"This computer runs PostgreSQL 18.6 and the main computer n2 runs PostgreSQL 18.7. ...","version":"0.3.3-pg1860"}},
 {"id":"id2","name":"n2","role":"data","primary":true,"reachable":true,"postgresql":"18.7","report":{"state":"primary","postgres":{"running":true},"version":"0.3.4"}},
 {"id":"id3","name":"n3","role":"data","reachable":true,"in_sync_set":true,"postgresql":"18.7","report":{"state":"standby","postgres":{"running":true,"streaming":true},"version":"0.3.4"}}]}`

func TestNotReadyOwnPGUpdate(t *testing.T) {
	v := statusView(t, oldMainWaits)
	if !v.waitsForOwnUpdate(v.Self) {
		t.Fatalf("n1 should wait for its own update")
	}
	if why := v.notReady(); why != "" {
		t.Errorf("its own line: notReady %q, want ready", why)
	}
	// The same view seen from n3: n1 waiting is not ready for n3's line.
	n3 := statusView(t, oldMainWaits)
	n3.Members[0].This, n3.Members[2].This = false, true
	n3.Self = n3.Members[2]
	if why := n3.notReady(); !strings.Contains(why, "n1 waits for its own update: it runs PostgreSQL 18.6 and the main computer PostgreSQL 18.7") || !strings.HasSuffix(why, "Run this same line on n1 first.") {
		t.Errorf("from n3: notReady %q, want n1 waits for its own update", why)
	}
	// Waiting for another reason (same PostgreSQL, or unknown): not ready.
	for _, pg := range []string{"18.7", "", "x"} {
		w := statusView(t, oldMainWaits)
		w.Members[0].PostgreSQL = pg
		w.Self = w.Members[0]
		if why := w.notReady(); !strings.Contains(why, "n1 is a copy that is not following") {
			t.Errorf("n1 on %q: notReady %q, want not following", pg, why)
		}
	}
	// Started again by hand on the older release after its update: its
	// record still says 18.7 (records only move forward), the program runs
	// 18.6. What the program runs decides.
	b := statusView(t, oldMainWaits)
	b.Members[0].PostgreSQL = "18.7"
	b.Self = b.Members[0]
	if why := b.notReady(); !strings.Contains(why, "not following") {
		t.Errorf("record 18.7, program unknown: notReady %q, want not following", why)
	}
	b = b.withRunsPG(pgOfVersion("coyote 0.3.3-pg1860 (PostgreSQL 18.6.0, linux/amd64)\n"))
	if b.Self.ownPG() != "18.6" {
		t.Fatalf("ownPG %q", b.Self.ownPG())
	}
	if why := b.notReady(); why != "" {
		t.Errorf("record 18.7, program 18.6: notReady %q, want ready", why)
	}
	for in, want := range map[string]string{"coyote 0.3.3 (PostgreSQL 18.7.0, linux/amd64)": "18.7", "coyote 0.1.0": "", "coyote x (PostgreSQL 18, linux)": "", "": ""} {
		if got := pgOfVersion(in); got != want {
			t.Errorf("pgOfVersion(%q) = %q, want %q", in, got, want)
		}
	}
	// Another major is never "a newer minor".
	if newerMinor("19.1", "18.6") || !newerMinor("18.10", "18.9") {
		t.Errorf("newerMinor")
	}
}

func TestNotReady(t *testing.T) {
	v := statusView(t, threeOld)
	v.Members[2].Reachable = false
	if why := v.notReady(); !strings.HasPrefix(why, "n3 is not answering") {
		t.Errorf("unreachable: %q", why)
	}
	v = statusView(t, threeOld)
	v.Members[2].Streaming = false
	if why := v.notReady(); !strings.Contains(why, "n3 is a copy that is not following") {
		t.Errorf("not streaming: %q", why)
	}
	v = statusView(t, threeOld)
	v.Members[2].InSyncSet = false
	if why := v.notReady(); !strings.Contains(why, "n3 follows the main computer but has not caught up") {
		t.Errorf("not in sync set: %q", why)
	}
	v = statusView(t, threeOld)
	v.Main = ""
	if why := v.notReady(); !strings.Contains(why, "no main computer") {
		t.Errorf("no main: %q", why)
	}
}

func TestPickSwitchTarget(t *testing.T) {
	v := statusView(t, threeOld)
	v.Self = v.Members[0] // seen from the main computer
	v.Members[1].This, v.Members[0].This = false, true
	if m, ok := v.pickSwitchTarget("0.3.3", true); !ok || m.Name != "n2" {
		t.Errorf("seeing versions: %v %v, want n2 (on 0.3.3)", m.Name, ok)
	}
	if m, ok := v.pickSwitchTarget("0.3.4", true); ok {
		t.Errorf("no copy on 0.3.4, got %s", m.Name)
	}
	if m, ok := v.pickSwitchTarget("0.3.4", false); !ok || m.Name != "n2" {
		t.Errorf("not seeing versions: %v %v", m.Name, ok)
	}
}

// The last computer of a roll, just back: its view of n3 is stale for a
// moment (not answering, no report). Seen in a full run, 2026-12-04: the line
// said "Next: n3, which is not answering" although n3 was already done.
const lastBackStale = `{"self":"id1","cluster":{"primary_name":"n2","leader_id":"id2","sync_set":["n1","n3"]},
"nodes":[
 {"id":"id1","name":"n1","role":"data","this":true,"reachable":true,"in_sync_set":true,"report":{"state":"standby","postgres":{"running":true,"streaming":true},"version":"0.3.4"}},
 {"id":"id2","name":"n2","role":"data","primary":true,"reachable":true,"report":{"state":"primary","postgres":{"running":true},"version":"0.3.4"}},
 {"id":"id3","name":"n3","role":"data","reachable":false},
 {"id":"id4","name":"w","role":"witness","reachable":true,"report":{"state":"witness","version":"0.3.4"}}]}`

func TestNextStepUnknownVersion(t *testing.T) {
	v := statusView(t, lastBackStale)
	if u := v.unknown(); len(u) != 1 || u[0].Name != "n3" {
		t.Fatalf("unknown: %+v", u)
	}
	if r := v.remaining("0.3.4"); len(r) != 0 {
		t.Errorf("remaining: %+v, want none (n3's version is not known)", r)
	}
	got := v.nextStep("0.3.4", "LINE")
	if strings.Contains(got, "Next: n3") || strings.Contains(got, "Done") {
		t.Errorf("an unknown version named as next, or done claimed: %q", got)
	}
	if !strings.Contains(got, "n3 is not answering right now, so this computer cannot see which version it runs") || !strings.Contains(got, "if it is already on 0.3.4, the line says so") {
		t.Errorf("not said plainly: %q", got)
	}

	// Its version seen earlier in this run (0.3.4): done, said honestly.
	got = withSeen(v, map[string]string{"n3": "0.3.4"}).nextStep("0.3.4", "LINE")
	if !strings.HasPrefix(got, "Every computer is on 0.3.4. Done.") || !strings.Contains(got, "n3 last reported 0.3.4 but is not answering right now") {
		t.Errorf("seen on target: %q", got)
	}
	// Seen on the older version: it really is next, and not answering.
	got = withSeen(v, map[string]string{"n3": "0.3.3"}).nextStep("0.3.4", "LINE")
	if !strings.HasPrefix(got, "Next: n3, which is not answering right now.") {
		t.Errorf("seen older: %q", got)
	}

	// Settled: n3 reports again, on 0.3.4: done, nothing else said.
	v.Members[2].Reachable, v.Members[2].Reported, v.Members[2].Version, v.Members[2].State = true, true, "0.3.4", "standby"
	if got = v.nextStep("0.3.4", "LINE"); got != "Every computer is on 0.3.4. Done." {
		t.Errorf("settled: %q", got)
	}
}

// A reported member without a version runs a release before 0.3.3: known,
// and older. The main computer's line must not count an unknown one as done.
func TestVersionKnown(t *testing.T) {
	v := statusView(t, threeOld)
	for _, m := range v.Members {
		if !versionKnown(m) {
			t.Errorf("%s: version not known; it reported (an older release)", m.Name)
		}
	}
	st := statusView(t, lastBackStale)
	if versionKnown(st.Members[2]) {
		t.Errorf("n3 (no report, not answering) counted as known")
	}
}

func TestNotReadyWhySplit(t *testing.T) {
	v := statusView(t, lastBackStale)
	what, advice := v.notReadyWhy()
	if what != "n3 is not answering." || !strings.Contains(advice, "run this line again") {
		t.Errorf("what %q advice %q", what, advice)
	}
	if strings.Contains(what, "run this line again") {
		t.Errorf("the waiting text tells the person to run the line again: %q", what)
	}
	if v.notReady() != what+" "+advice {
		t.Errorf("notReady %q", v.notReady())
	}
}

// With --yes on an old main computer the line goes on at once, so it must
// not tell the person to update the others first.
func TestOldMainWords(t *testing.T) {
	ask := oldMainWords("n2, n3", "0.3.3", false)
	if !strings.Contains(ask, "Update n2, n3 first") {
		t.Errorf("without --yes: %q", ask)
	}
	yes := oldMainWords("n2, n3", "0.3.3", true)
	if strings.Contains(yes, "first") || !strings.Contains(yes, "With --yes you confirmed that n2, n3 already run 0.3.3") {
		t.Errorf("with --yes: %q", yes)
	}
	for _, s := range []string{ask, yes} {
		if !strings.Contains(s, "cannot see which version the other computers run") {
			t.Errorf("missing the reason: %q", s)
		}
	}
}

// After a rollback the progress said "waiting: waiting": a computer that
// waits shows its own reason, or plain words, never the bare state word.
func TestWaitWords(t *testing.T) {
	cases := []struct {
		m    member
		want string
	}{
		{member{State: "waiting", Message: "Waiting for the cluster's database passwords…"}, "Waiting for the cluster's database passwords"},
		{member{State: "waiting"}, "getting ready to start"},
		{member{State: "waiting", Message: "  "}, "getting ready to start"},
		{member{State: "starting"}, "starting"},
	}
	for _, c := range cases {
		if got := waitWords(c.m); got != c.want {
			t.Errorf("waitWords(%+v) = %q, want %q", c.m, got, c.want)
		}
	}
}
