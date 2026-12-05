package agent

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"coyotedb.com/coyote/internal/cluster"
)

// The plain answer `coyote status` prints first: one of D26's five words,
// one sentence, one next step. The rules are the dashboard's
// (dashboard/src/lib/health.ts, summarize), so the terminal and the
// control panel say the same thing; the words follow D74.

// Status words (D26).
const (
	ToneOK        = "ok"
	ToneOneCopy   = "one-copy"
	ToneSwitching = "switching"
	ToneAttention = "attention"
	ToneDown      = "down"
)

var toneLabel = map[string]string{
	ToneOK:        "All good",
	ToneOneCopy:   "Running on one copy",
	ToneSwitching: "Switching over",
	ToneAttention: "Needs attention",
	ToneDown:      "Down",
}

// Verdict is the first line of `coyote status`.
type Verdict struct {
	Tone     string
	Label    string // "All good", "Down", ...
	Sentence string
	// Next is the one thing to do ("" when there is nothing to do).
	Next string
}

// Down reports whether the database cannot take writes, as this computer
// sees it: no computer is the main one, the main computer does not answer
// this one and no takeover is under way, or not enough computers reach
// each other to agree on a main one. `coyote status` exits 1 then.
func (v Verdict) Down() bool { return v.Tone == ToneDown }

// ComputerRow is one line of the computer table in plain words.
type ComputerRow struct {
	Name  string
	This  bool
	Role  string // "main", "copy", "witness"
	State string // "following live, up to date", "not responding", ...
}

// StatusVerdict is the plain answer for a status (pure; unit-tested).
func StatusVerdict(s DashStatus, now time.Time) Verdict { return StatusVerdictIn(s, now, "") }

// StatusVerdictIn is StatusVerdict as said in a container: rt is
// netdetect.Runtime of this computer's container ("docker", "podman", or
// "" outside one), and a computer that does not answer is then started
// again with `docker start` rather than `coyote up` (D89).
func StatusVerdictIn(s DashStatus, now time.Time, rt string) Verdict {
	res := func(tone, sentence, next string) Verdict {
		return Verdict{Tone: tone, Label: toneLabel[tone], Sentence: sentence, Next: next}
	}
	if s.Waiting != nil {
		return res(ToneAttention, "This computer has not reached the other computers since it started; it keeps trying.",
			"Start the other computers if they are off. The problems below say more.")
	}
	var data, witnesses, voters []MemberView
	var main *MemberView
	for i := range s.Nodes {
		n := &s.Nodes[i].MemberView
		if n.Role == string(cluster.RoleWitness) {
			witnesses = append(witnesses, *n)
		} else {
			data = append(data, *n)
		}
		if n.Suffrage == string(cluster.Voter) {
			voters = append(voters, *n)
		}
		if n.Primary {
			main = n
		}
	}
	mainName := s.Cluster.PrimaryName
	h := s.Health
	down := func(n MemberView) bool { return !n.This && !n.Reachable }

	// 1. A switch-over or takeover is running.
	if sw := h.Switching; sw != nil {
		switch {
		case sw.Kind == "planned":
			return res(ToneSwitching, fmt.Sprintf("Moving the main role from %s to %s. Apps are disconnected briefly and reconnect by themselves.", sw.From, sw.To), "")
		case sw.Step == "waiting_lease":
			wait := " shortly"
			if sw.TakeoverInMS != nil {
				if left := time.Duration(*sw.TakeoverInMS) * time.Millisecond; left >= 500*time.Millisecond {
					wait = " in about " + plainDuration(left)
				} // under that: "shortly" (seen 2026-12-04: "in about less than a second")
			}
			return res(ToneSwitching, fmt.Sprintf("%s, the main computer, stopped responding. The others are choosing a new main computer; one takes over by itself%s.", sw.From, wait),
				"Nothing to do: wait a moment and run this again.")
		}
		return res(ToneSwitching, fmt.Sprintf("%s is taking over from %s.", orText(sw.To, "A copy"), sw.From), "")
	}

	// 2. Not enough computers reach each other to agree.
	if s.Cluster.LeaderID == "" && len(voters) > 1 {
		var away []string
		for _, n := range s.Nodes {
			if down(n.MemberView) {
				away = append(away, n.Name)
			}
		}
		next := "Check that the computers are on and can reach each other; the database starts again by itself."
		if len(away) > 0 {
			next = fmt.Sprintf("Start %s again (or check its network); the database starts again by itself, with every saved write.", orList(away))
		}
		return res(ToneDown, "Not enough computers reach each other to agree on a main computer, so the database is paused to keep your data safe.", next)
	}

	// 3. No main computer.
	if main == nil && mainName == "" {
		return res(ToneDown, "No computer is the main one right now, so the database cannot take reads or writes.",
			"This usually clears by itself in seconds. If it does not, check that the computers can reach each other.")
	}

	// 4. The main computer does not answer this one.
	if main != nil && down(*main) {
		code := h.FailoverCode
		if code == "waiting_lease" {
			return res(ToneSwitching, fmt.Sprintf("%s stopped responding. Another computer takes over by itself shortly.", mainName),
				"Nothing to do: wait a moment and run this again.")
		}
		if (len(data) == 2 && len(witnesses) == 0) || code == "two_nodes" {
			return res(ToneDown, fmt.Sprintf("%s, the main computer, is not responding. The database waits until it is back.", mainName),
				fmt.Sprintf("Start %s again: the database comes back by itself, with every saved write. Then add a witness (%s invite) so a copy takes over by itself next time.", mainName, cmdName))
		}
		if code == "no_eligible_copy" {
			if w := h.FailoverWaitingFor; len(w) > 0 {
				// Rule 2: a copy that may hold the newest saved writes
				// does not answer either (finding P2).
				answering := false
				for _, n := range data {
					if slices.Contains(w, n.Name) && !down(n) {
						answering = true
					}
				}
				return res(ToneDown, waitingForSentence(mainName, w, answering), waitingForNext(mainName, w, answering))
			}
			if !s.Cluster.StandbyEligible {
				return res(ToneDown, fmt.Sprintf("%s, the main computer, is not responding, and no copy is safe to take over.", mainName),
					fmt.Sprintf("Start %s again: the copies may be missing writes saved while it ran on one copy, so none is made the main computer (that could lose data).", mainName))
			}
			return res(ToneDown, fmt.Sprintf("%s, the main computer, is not responding, and no copy can take over safely right now.", mainName),
				fmt.Sprintf("Start %s again, or check its network. The problems below say why no copy takes over.", mainName))
		}
		return res(ToneDown, fmt.Sprintf("%s, the main computer, is not responding.", mainName),
			fmt.Sprintf("Start %s again, or check its network.", mainName))
	}

	// 5. Writes are on hold, waiting for a copy.
	if h.WritesBlocked {
		var missing []string
		for _, n := range data {
			if n.InSyncSet && !n.Primary && !strings.HasPrefix(n.Replication, "streaming") {
				missing = append(missing, n.Name)
			}
		}
		who := "a copy"
		if len(missing) > 0 {
			who = orList(missing)
		}
		if s.Cluster.Mode == cluster.ModeStrict {
			return res(ToneAttention, fmt.Sprintf("Writes are on hold: %s is waiting for %s to come back.", mainName, who),
				fmt.Sprintf("Start %s again. You chose to wait rather than run on one copy (%s settings).", who, cmdName))
		}
		left := "for the time set in the settings"
		if h.DegradeInMS != nil {
			left = "about " + plainDuration(time.Duration(*h.DegradeInMS)*time.Millisecond)
		}
		return res(ToneAttention, fmt.Sprintf("%s stopped responding. Writes wait %s, then carry on with one copy.", who, left),
			fmt.Sprintf("Start %s again.", who))
	}

	// 6. Running on one copy.
	if len(data) > 1 && (h.OneCopy || !s.Cluster.StandbyEligible) {
		since := h.OneCopySince
		if since.IsZero() {
			since = s.Cluster.StandbyEligibleSince
		}
		when := ""
		if !since.IsZero() {
			when = " since " + clockText(since, now)
		}
		return res(ToneOneCopy, fmt.Sprintf("Your data is only on %s right now%s. Writes still work.", mainName, when),
			"Bring the copy back (start it, or wait while it catches up); protection returns by itself.")
	}

	// 7. Something else needs a look.
	var away []string // every data computer that does not answer (P3)
	for _, d := range data {
		if down(d) {
			away = append(away, d.Name)
		}
	}
	for _, n := range s.Nodes {
		m := n.MemberView
		switch {
		case m.Report != nil && m.Report.State == "needs-attention":
			what := m.Name + " needs attention."
			if m.Primary {
				what = m.Name + ", the main computer, needs attention."
			}
			return res(ToneAttention, what, firstSentenceOr(strings.TrimPrefix(m.Report.Message, "Needs attention: "), "Its log has the details."))
		case down(m) && m.Role == string(cluster.RoleWitness):
			if len(data) == 2 {
				return res(ToneAttention, fmt.Sprintf("The witness %s is not responding. Your data is safe, but until it is back no copy takes over by itself.", m.Name),
					fmt.Sprintf("Start %s again.", m.Name))
			}
			return res(ToneAttention, fmt.Sprintf("The witness %s is not responding.", m.Name), fmt.Sprintf("Start %s again.", m.Name))
		case down(m):
			left := 0
			for _, d := range data {
				if !down(d) {
					left++
				}
			}
			if len(away) > 1 {
				return res(ToneAttention, fmt.Sprintf("%s are not responding. Your data is still on %s.", andList(away), plural(left, "computer", "computers")),
					startAgainText(away, rt)+", or check their network.")
			}
			return res(ToneAttention, fmt.Sprintf("%s is not responding. Your data is still on %s.", m.Name, plural(left, "computer", "computers")),
				startAgainText([]string{m.Name}, rt)+", or check its network.")
		case m.Status == cluster.StatusNeedsReclone && (m.Report == nil || m.Report.State != "cloning"):
			return res(ToneAttention, fmt.Sprintf("%s was away too long to catch up. It copies all the data again; this starts by itself.", m.Name), "")
		case m.Role == string(cluster.RoleData) && !m.Primary && m.Report != nil && m.Report.State == "standby" && m.Replication == "not connected" && !m.This:
			return res(ToneAttention, fmt.Sprintf("%s is running but not following the main computer.", m.Name), "The problems below say why.")
		}
	}

	// 8. The database is fine, its backups are not (never "All good" then).
	if b := s.Backup; b != nil && b.Enabled && b.Problem != "" {
		return res(ToneAttention, "Backups need attention. Your database itself is fine.", backupNext(b))
	}

	// 9. All good.
	live := 0
	for _, n := range data {
		if n.Primary || strings.HasPrefix(n.Replication, "streaming") {
			live++
		}
	}
	switch {
	case len(data) <= 1:
		return res(ToneOK, fmt.Sprintf("Your database is running on %s. Its data is on this one computer, with no copy yet.", mainName),
			fmt.Sprintf("If %s stops, the database stops. Add a second computer: %s invite (it prints the line to paste there).", mainName, cmdName))
	case len(data) == 2 && len(witnesses) == 0:
		// What happens when the main computer stops, said plainly, and
		// the 2-minute fix (easy add).
		next := fmt.Sprintf("If %s, the main computer, stops, the database waits until it is back. Add a witness (2 minutes) and the copy takes over by itself: %s invite --witness", mainName, cmdName)
		if h.WritesWait {
			return res(ToneOK, "Your data is saved on 2 computers. Every write reaches both before it is confirmed.", next)
		}
		return res(ToneOK, fmt.Sprintf("Your database is running on %s, with a copy on the second computer.", mainName), next)
	case len(data) == 2:
		return res(ToneOK, fmt.Sprintf("Your data is saved on %s, and %s keeps watch. If one stops, the other takes over by itself.", plural(live, "computer", "computers"), witnesses[0].Name), "")
	}
	k := max(s.Cluster.SyncK, 1)
	if k+1 < live {
		return res(ToneOK, fmt.Sprintf("Each saved write is on at least %d computers; all %d have it within moments. If one stops, another takes over by itself.", k+1, live), "")
	}
	return res(ToneOK, fmt.Sprintf("Your data is saved on %s. If one stops, another takes over by itself.", plural(live, "computer", "computers")), "")
}

// ComputerRows is the computer table of `coyote status` in plain words.
func ComputerRows(s DashStatus) []ComputerRow {
	mainDown := false
	for _, n := range s.Nodes {
		if n.Primary && !n.This && !n.Reachable {
			mainDown = true
		}
	}
	rows := make([]ComputerRow, 0, len(s.Nodes))
	for _, n := range s.Nodes {
		m := n.MemberView
		r := ComputerRow{Name: m.Name, This: m.This, Role: "copy"}
		switch {
		case m.Role == string(cluster.RoleWitness):
			r.Role = "witness"
		case m.Primary:
			r.Role = "main"
		}
		r.State = computerState(m, r.Role, mainDown)
		rows = append(rows, r)
	}
	return rows
}

func computerState(m MemberView, role string, mainDown bool) string {
	if !m.This && !m.Reachable {
		if m.Status == cluster.StatusNeedsReclone {
			return "not responding; copies all the data again when back"
		}
		return "not responding"
	}
	rep := m.Report
	if m.Status == cluster.StatusNeedsReclone && (rep == nil || rep.State != "cloning") {
		return "needs a fresh copy (starts by itself)"
	}
	if rep != nil {
		switch rep.State {
		case "needs-attention":
			return "needs attention"
		case "cloning":
			if rep.Progress != nil {
				return fmt.Sprintf("copying the data, %d%%", *rep.Progress)
			}
			return "copying the data"
		case "rejoining":
			return "catching up with the new main computer"
		case "waiting":
			if rep.Marker != "" {
				return "stopped, will come back as a copy"
			}
			return "waiting"
		case "", "starting":
			return "starting"
		}
	}
	switch role {
	case "witness":
		return "watching (holds no data)"
	case "main":
		return "taking reads and writes"
	}
	if mainDown {
		return "waiting for the main computer"
	}
	if !strings.HasPrefix(m.Replication, "streaming") {
		if m.Replication == "" {
			return "copy, not following yet"
		}
		return "not following the main computer"
	}
	lag := "up to date"
	if m.LagBytes > 64<<10 {
		lag = humanSize(m.LagBytes) + " behind"
	} else if m.LagBytes < 0 {
		lag = "how far behind is not known"
	}
	if !m.InSyncSet || !strings.HasSuffix(m.Replication, "(sync)") {
		return "following live, " + lag + " (writes do not wait for it)"
	}
	return "following live, " + lag
}

// startAgainText is "Start NAMES again (how)", the next step for
// computers that do not answer. In a container (rt "docker" or "podman")
// they most likely run in containers too, started with `docker start`;
// this computer cannot see their names, so it gives the name the Docker
// commands CoyoteDB prints use and says where the real one is listed
// (`docker ps -a`: a stopped container is not in plain `docker ps`).
func startAgainText(names []string, rt string) string {
	switch {
	case rt != "" && len(names) == 1:
		return fmt.Sprintf("Start %s's container again (%s)", names[0], dockerStartHow(rt, false))
	case rt != "":
		return fmt.Sprintf("Start the containers of %s again (%s)", andList(names), dockerStartHow(rt, true))
	case len(names) == 1:
		return fmt.Sprintf("Start %s again (%s up on that computer)", names[0], cmdName)
	}
	return fmt.Sprintf("Start %s again (%s up on those computers)", andList(names), cmdName)
}

// nodeUnreachableFix is node_unreachable's fix in a container (rt as for
// startAgainText), "" elsewhere (the catalog's text, with `coyote up`).
func nodeUnreachableFix(rt string) string {
	if rt == "" {
		return ""
	}
	return "Start its container again (" + dockerStartHow(rt, false) + "). If the computer is off or asleep, switch it on."
}

// dockerStartHow is how a stopped container is started again, on the
// computer that runs it: the one place these words are made.
func dockerStartHow(rt string, many bool) string {
	if many {
		return fmt.Sprintf("%s start %s on each computer, or the names %s ps -a shows there", rt, cmdName, rt)
	}
	return fmt.Sprintf("%s start %s on its computer, or the name %s ps -a shows there", rt, cmdName, rt)
}

// cmdName is the program's name in sentences.
const cmdName = "coyote"

func backupNext(b *BackupView) string {
	if b.Destination.Kind == "s3" {
		return "Check that this computer can reach the cloud storage and that its keys still work (" + cmdName + " backup)."
	}
	return "Check that the drive with the backup folder is plugged in and has free space (" + cmdName + " backup)."
}

func firstSentenceOr(s, def string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	return upperFirst(s)
}

func orText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// orList is "a", "a or b", "a, b or c".
func orList(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

func andList(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// waitingForSentence: the main computer and copies in the sync set do not
// answer, and a takeover waits for those copies (rule 2: one of them may
// hold the newest saved writes). answering: one of them answers this
// computer but is not running as a copy.
func waitingForSentence(mainName string, copies []string, answering bool) string {
	what := "is not responding either"
	if answering {
		what = "is not ready to take over either"
	}
	who := fmt.Sprintf("%s, a copy that may have the newest saved writes,", copies[0])
	if len(copies) > 1 {
		what = "are not responding either"
		if answering {
			what = "are not all ready to take over either"
		}
		who = fmt.Sprintf("%s, copies that may have the newest saved writes,", andList(copies))
	}
	return fmt.Sprintf("%s, the main computer, is not responding, and %s %s.", mainName, who, what)
}

// waitingForNext: either the main computer back, or every one of those
// copies (a takeover compares all of them).
func waitingForNext(mainName string, copies []string, answering bool) string {
	after := "; the database starts again by itself, with every saved write."
	var them string
	switch len(copies) {
	case 1:
		them = copies[0]
	case 2:
		them = "both " + andList(copies)
	default:
		them = "all of " + andList(copies)
	}
	if answering {
		return fmt.Sprintf("Start %s again, or get %s running as %s again (the problems below say what is wrong)%s",
			mainName, them, map[bool]string{true: "a copy", false: "copies"}[len(copies) == 1], after)
	}
	if len(copies) == 1 {
		return fmt.Sprintf("Start %s or %s again (or check their network)%s", mainName, them, after)
	}
	return fmt.Sprintf("Start %s again, or %s (or check their network)%s", mainName, them, after)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// plainDuration is "20 seconds", "3 minutes", "1 hour 5 min".
func plainDuration(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	switch {
	case s < 1:
		return "less than a second"
	case s < 60:
		return plural(s, "second", "seconds")
	}
	m := s / 60
	if m < 60 {
		return plural(m, "minute", "minutes")
	}
	h, rm := m/60, m%60
	if h >= 24 {
		return plural(h/24, "day", "days")
	}
	if rm > 0 {
		return fmt.Sprintf("%s %d min", plural(h, "hour", "hours"), rm)
	}
	return plural(h, "hour", "hours")
}

// clockText is "14:05 CET" today, "Jan 2 14:05 CET" another day (local
// time with its zone: a container without a time zone says UTC).
func clockText(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return t.Format("15:04 MST")
	}
	return t.Format("Jan 2 15:04 MST")
}

// humanSize is "12.0 MB".
func humanSize(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f kB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}
