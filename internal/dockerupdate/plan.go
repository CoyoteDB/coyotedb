package dockerupdate

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"coyotedb.com/coyote/internal/agent"
)

// member is one computer as this computer's status shows it.
type member struct {
	ID, Name, Role string
	Main, This     bool
	Reachable      bool
	InSyncSet      bool
	State          string // primary, standby, witness, cloning, ...
	Streaming      bool
	Version        string // "" before 0.3.3 (D90) or when not answering
	Reported       bool   // its report reached this computer (State, Version)
	Progress       *int
	Message        string
	PostgreSQL     string // recorded PostgreSQL ("18.7"), "" when not recorded
	// RunsPG: the PostgreSQL this computer's program runs ("18.6"), read
	// from `coyote version` in its container (this computer only). Its
	// record can name a newer one: a record moves only forward (D70), so a
	// computer started again on an older release keeps the newer record.
	RunsPG string
}

// ownPG is the PostgreSQL m runs, as well as this line can tell.
func (m member) ownPG() string {
	if m.RunsPG != "" {
		return m.RunsPG
	}
	return m.PostgreSQL
}

// view is a status read through `coyote status --json` (any version from
// 0.1.0 on: only fields every version has, plus report.version).
type view struct {
	Self    member
	Main    string // the main computer's name ("" when none)
	Leader  string
	Members []member
}

func viewOf(s agent.Status) view {
	v := view{Main: s.Cluster.PrimaryName, Leader: s.Cluster.LeaderID}
	for _, n := range s.Nodes {
		m := member{ID: n.ID, Name: n.Name, Role: n.Role, Main: n.Primary || (n.Name == s.Cluster.PrimaryName && n.Name != ""),
			This: n.This || n.ID == s.Self, Reachable: n.Reachable || n.This || n.ID == s.Self,
			InSyncSet: n.InSyncSet || slices.Contains(s.Cluster.SyncSet, n.Name), PostgreSQL: n.PostgreSQL}
		if r := n.Report; r != nil {
			m.Reported = true
			m.State, m.Version, m.Progress, m.Message = r.State, r.Version, r.Progress, r.Message
			m.Streaming = r.PG != nil && r.PG.Streaming
		}
		if m.This {
			v.Self = m
		}
		v.Members = append(v.Members, m)
	}
	slices.SortFunc(v.Members, func(a, b member) int { return strings.Compare(a.Name, b.Name) })
	return v
}

func (v view) data() []member {
	var out []member
	for _, m := range v.Members {
		if m.Role != "witness" {
			out = append(out, m)
		}
	}
	return out
}

// canSeeVersions: this computer's agent reports versions (0.3.3 on), so it
// also passes on the other members' (an older agent drops the field).
func (v view) canSeeVersions() bool { return v.Self.Version != "" }

// notReady says, in plain words, why the database is not ready for one of
// its computers to restart ("" when it is). Every computer must answer, a
// main computer must be running and every copy must follow it live, in
// the set of copies allowed to take over: then one computer may go away
// for its update and the others hold every saved write.
func (v view) notReady() string {
	what, advice := v.notReadyWhy()
	if what == "" {
		return ""
	}
	return what + " " + advice
}

// notReadyWhy is notReady in two parts: what is not ready (for "waiting:
// ..." while the line itself waits) and what the person should do (only
// when the line gives up). Both "" when ready.
func (v view) notReadyWhy() (what, advice string) {
	if v.Main == "" {
		return "There is no main computer right now, so the database is not ready for an update.", "Wait until `coyote status` shows a main computer and every copy following it, then run this line again."
	}
	for _, m := range v.Members {
		switch {
		case !m.Reachable:
			return fmt.Sprintf("%s is not answering.", m.Name), "Start it again, or wait until it is back, then run this line again."
		case m.Role == "witness":
			if m.State != "witness" {
				return fmt.Sprintf("The witness %s is not ready (%s).", m.Name, plainState(m.State)), "Wait until it is, then run this line again."
			}
		case m.Main:
			if m.State != "primary" {
				return fmt.Sprintf("The main computer %s is not ready (%s).", m.Name, plainState(m.State)), "Wait until it is, then run this line again."
			}
		default:
			if v.waitsForOwnUpdate(m) {
				continue // this update is what it waits for
			}
			if m.State == "waiting" && newerMinor(v.mainPG(), m.ownPG()) {
				return fmt.Sprintf("%s waits for its own update: it runs PostgreSQL %s and the main computer PostgreSQL %s, so it does not copy it.", m.Name, m.ownPG(), v.mainPG()),
					fmt.Sprintf("Run this same line on %s first.", m.Name)
			}
			if m.State != "standby" || !m.Streaming {
				return fmt.Sprintf("%s is a copy that is not following the main computer right now (%s).", m.Name, plainState(m.State)), "Wait until it follows again, then run this line again."
			}
			if !m.InSyncSet {
				return fmt.Sprintf("%s follows the main computer but has not caught up yet.", m.Name), "Wait a little, then run this line again."
			}
		}
	}
	return "", ""
}

// waitsForOwnUpdate: m is this computer, a copy that does not copy the
// main computer because the main computer runs a newer PostgreSQL minor
// than this computer's program (D70: it waits, its database stopped, until
// it is updated). That is left when the main computer's line is stopped
// right after its switch-over, after a switch-over by hand, or after a
// takeover by an updated copy. Updating it is the way out, so for this
// computer's own line it does not count as "not ready".
func (v view) waitsForOwnUpdate(m member) bool {
	if !m.This || m.Main || m.Role == "witness" || m.State != "waiting" {
		return false
	}
	return newerMinor(v.mainPG(), m.ownPG())
}

// withRunsPG sets the PostgreSQL this computer runs (pg, "18.6") on its
// member in v.
func (v view) withRunsPG(pg string) view {
	if pg == "" {
		return v
	}
	v.Members = slices.Clone(v.Members)
	for i := range v.Members {
		if v.Members[i].This {
			v.Members[i].RunsPG = pg
		}
	}
	if v.Self.This {
		v.Self.RunsPG = pg
	}
	return v
}

// pgOfVersion reads the PostgreSQL version from `coyote version` output
// ("coyote 0.3.3 (PostgreSQL 18.7.0, linux/amd64)" → "18.7"), "" if none.
func pgOfVersion(out string) string {
	_, rest, ok := strings.Cut(out, "(PostgreSQL ")
	if !ok {
		return ""
	}
	v, _, ok := strings.Cut(rest, ",")
	if !ok {
		return ""
	}
	v = strings.TrimSpace(v)
	if _, _, ok := pgMajorMinor(v); !ok {
		return ""
	}
	if f := strings.Split(v, "."); len(f) > 2 {
		v = f[0] + "." + f[1]
	}
	return v
}

// mainPG is the main computer's recorded PostgreSQL ("" when none).
func (v view) mainPG() string {
	for _, m := range v.Members {
		if m.Main {
			return m.PostgreSQL
		}
	}
	return ""
}

// newerMinor: PostgreSQL version a ("18.7") is a newer minor of the same
// major than b ("18.6"). False when either cannot be read.
func newerMinor(a, b string) bool {
	ma, na, okA := pgMajorMinor(a)
	mb, nb, okB := pgMajorMinor(b)
	return okA && okB && ma == mb && na > nb
}

func pgMajorMinor(s string) (major, minor int, ok bool) {
	f := strings.Split(s, ".")
	if len(f) < 2 {
		return 0, 0, false
	}
	var err1, err2 error
	major, err1 = strconv.Atoi(f[0])
	minor, err2 = strconv.Atoi(f[1])
	return major, minor, err1 == nil && err2 == nil
}

func plainState(s string) string {
	switch s {
	case "":
		return "starting up"
	case "standby":
		return "a copy, not following live"
	case "cloning":
		return "copying the data"
	case "rejoining":
		return "joining again"
	case "waiting":
		return "getting ready to start"
	case "starting":
		return s
	case "needs-attention":
		return "needs attention"
	}
	return s
}

// waitWords is what a computer that is not back yet is doing, in plain
// words: its own reason when it waits (the agent says why), else its state.
func waitWords(m member) string {
	if m.State == "waiting" {
		if msg := strings.TrimRight(strings.TrimSpace(m.Message), ".…"); msg != "" {
			return msg
		}
	}
	return plainState(m.State)
}

// oldMainWords: the main computer runs a release before 0.3.3, so it
// cannot see the others' versions. Without --yes it asks for the order;
// with --yes the person has said the others are done, so it says that.
func oldMainWords(others, target string, yes bool) string {
	head := "This is the main computer, which is updated last. It runs an earlier version, which cannot see which version the other computers run."
	if yes {
		return fmt.Sprintf("%s With --yes you confirmed that %s already run %s, so it goes on.", head, others, target)
	}
	return fmt.Sprintf("%s\nUpdate %s first: run this same line on each of them, one at a time.", head, others)
}

// onTarget: m runs target (or newer).
func onTarget(m member, target string) bool {
	if m.Version == "" {
		return false
	}
	c, ok := compareVersions(m.Version, target)
	return ok && c >= 0
}

// versionKnown: this computer knows which version m runs. A member that
// reported without a version runs a release before 0.3.3 (known: older).
// One whose report has not reached this computer (not answering, or just
// back and not yet heard from) is unknown: it may well be done already.
func versionKnown(m member) bool {
	return m.Version != "" || (m.Reported && m.Reachable)
}

// withSeen fills in, for a computer whose version is not known in v, the
// version it last reported (seen), marking it known: it is then placed by
// that version (and said to be not answering if it does not answer).
func withSeen(v view, seen map[string]string) view {
	out := v
	out.Members = slices.Clone(v.Members)
	for i, m := range out.Members {
		if !m.This && !versionKnown(m) && seen[m.Name] != "" {
			out.Members[i].Version = seen[m.Name]
		}
	}
	return out
}

// unknown lists the other computers whose version is not known here.
func (v view) unknown() []member {
	var out []member
	for _, m := range v.Members {
		if !m.This && !versionKnown(m) {
			out = append(out, m)
		}
	}
	return out
}

// remaining lists the computers known not to be on target, in the order
// they are updated: copies (by name), witnesses, the main computer last.
// A computer whose version is not known is not in it (see unknown).
func (v view) remaining(target string) []member {
	var copies, wit, main []member
	for _, m := range v.Members {
		if onTarget(m, target) || (!m.This && !versionKnown(m)) {
			continue
		}
		switch {
		case m.Role == "witness":
			wit = append(wit, m)
		case m.Main:
			main = append(main, m)
		default:
			copies = append(copies, m)
		}
	}
	return append(append(copies, wit...), main...)
}

// nextStep is what to do after this computer is on target (or already
// was), seen from an agent that reports versions.
func (v view) nextStep(target, line string) string {
	rest := v.remaining(target)
	unk := v.unknown()
	var b strings.Builder
	if len(unk) > 0 {
		var names []string
		for _, m := range unk {
			names = append(names, m.Name)
		}
		who, verb := strings.Join(names, ", "), "is"
		if len(names) > 1 {
			verb = "are"
		}
		if len(rest) == 0 {
			fmt.Fprintf(&b, "Every computer that answers is on %s. ", target)
		}
		fmt.Fprintf(&b, "%s %s not answering right now, so this computer cannot see which version it runs. When it answers, run the same line on it; if it is already on %s, the line says so and changes nothing:\n  %s", who, verb, target, line)
		if len(rest) == 0 {
			return b.String()
		}
		b.WriteString("\n")
	}
	var silentDone []string
	for _, m := range v.Members {
		if !m.This && !m.Reachable && versionKnown(m) && onTarget(m, target) {
			silentDone = append(silentDone, m.Name)
		}
	}
	silent := ""
	if len(silentDone) > 0 {
		silent = fmt.Sprintf("\n(%s last reported %s but is not answering right now; check with `coyote status`.)", strings.Join(silentDone, ", "), target)
	}
	if len(rest) == 0 {
		return fmt.Sprintf("Every computer is on %s. Done.", target) + silent
	}
	n := rest[0]
	switch {
	case !n.Reachable:
		fmt.Fprintf(&b, "Next: %s, which is not answering right now. When it is back, run the same line on it:\n  %s", n.Name, line)
	case n.Main && n.Version == "":
		fmt.Fprintf(&b, "Last, the main computer %s. It runs an earlier version, which cannot see that the others are updated, so the line needs --yes there (it says you updated them). Run on %s:\n  %s --yes", n.Name, n.Name, line)
	case n.Main:
		fmt.Fprintf(&b, "Last, the main computer %s. Run the same line on %s (it first switches the main computer over to an updated copy, by itself):\n  %s", n.Name, n.Name, line)
	default:
		fmt.Fprintf(&b, "Next: run the same line on %s:\n  %s", n.Name, line)
	}
	if len(rest) > 1 {
		var names []string
		for _, m := range rest[1:] {
			names = append(names, m.Name)
		}
		fmt.Fprintf(&b, "\nThen: %s, one at a time, in that order.", strings.Join(names, ", "))
	}
	return b.String() + silent
}

// pickSwitchTarget chooses the copy the main computer switches over to:
// one on target if versions can be seen, following live, in the sync set;
// by name for a stable choice.
func (v view) pickSwitchTarget(target string, seeVersions bool) (member, bool) {
	for _, m := range v.data() {
		if m.Main || m.This || !m.Reachable || m.State != "standby" || !m.Streaming || !m.InSyncSet {
			continue
		}
		if seeVersions && !onTarget(m, target) {
			continue
		}
		return m, true
	}
	return member{}, false
}

// compareVersions compares two coyote versions ("0.3.2", "0.3.3-test"):
// numbers part by part, then a version without a suffix after one with
// (0.3.3-test < 0.3.3), suffixes as text. ok is false when either is not
// a version ("dev").
func compareVersions(a, b string) (int, bool) {
	pa, sa, okA := splitVersion(a)
	pb, sb, okB := splitVersion(b)
	if !okA || !okB {
		return 0, false
	}
	for i := range 3 {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1, true
			}
			return 1, true
		}
	}
	switch {
	case sa == sb:
		return 0, true
	case sa == "":
		return 1, true
	case sb == "":
		return -1, true
	}
	return strings.Compare(sa, sb), true
}

func splitVersion(s string) ([3]int, string, bool) {
	var out [3]int
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	num, suffix, _ := strings.Cut(s, "-")
	parts := strings.Split(num, ".")
	if len(parts) != 3 {
		return out, "", false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, "", false
		}
		out[i] = n
	}
	return out, suffix, true
}
