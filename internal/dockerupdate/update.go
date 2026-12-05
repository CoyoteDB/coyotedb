package dockerupdate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/netdetect"
)

// Options are `coyote update`'s inputs.
type Options struct {
	Socket string
	// Name: the container to update when there are several.
	Name string
	// Yes: go on where the line would otherwise ask (one computer: the
	// database is down for the restart; a main computer on a release that
	// cannot see the others' versions).
	Yes bool
	// Wait: how long to wait for the computer to be back.
	Wait time.Duration
	// Version is this program's version (the new one).
	Version string
	// Terminal: In is a terminal the person can answer on.
	Terminal bool
	In       io.Reader
	Out      io.Writer
}

// Exit codes: done or nothing to do; refused or failed; needs an answer
// or a name (the line to run is printed).
const (
	exitOK      = 0
	exitFail    = 1
	exitAskUser = 2
)

// asideSuffix names the old container while the new one starts.
const asideSuffix = "-before-update"

// productLabel is on every CoyoteDB image (and so on its containers).
const productLabel = "org.opencontainers.image.title=" + brand.Product

// dataPath is where the image keeps its data folder.
const dataPath = "/data"

// minStop: the clean stop of PostgreSQL may take this long (D46); a
// container made without --stop-timeout still gets it here.
const minStop = 120 * time.Second

// manualStepsRef points at the hand-made way (docker/README.md).
const manualStepsRef = brand.UpdateDocsURL

// testStopEnv (tests only; inert unless set) makes the update stop for good
// right after one step (renamed, created, stopped, started), so a test can
// kill it there and run the line again.
const testStopEnv = "COYOTE_TEST_UPDATE_STOP_AT"

type updater struct {
	o       Options
	e       *Engine
	newRef  string // the image reference this helper runs from
	newID   string
	line    string            // the line, as run here
	nameArg string            // " --name X" when given
	seen    map[string]string // the version each computer last reported in this run
	runsPG  map[string]string // container ID → the PostgreSQL its program runs ("18.6")
}

// Run is `coyote update`.
func Run(ctx context.Context, o Options) int {
	u := &updater{o: o, e: NewEngine(o.Socket)}
	if o.Name != "" {
		u.nameArg = " --name " + o.Name
	}
	return u.run(ctx)
}

func (u *updater) say(format string, a ...any) {
	fmt.Fprintf(u.o.Out, format+"\n", a...)
}

// step reports one finished step, then honours the test stop.
func (u *updater) step(stage, format string, a ...any) {
	u.say("  - "+format, a...)
	if os.Getenv(testStopEnv) == stage {
		u.say("  (test: stopping here, after %q)", stage)
		select {} // the test kills this container now
	}
}

func (u *updater) run(ctx context.Context) int {
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err := u.e.Ping(pctx)
	cancel()
	if err != nil {
		u.say("Cannot reach Docker on this computer (%v).", err)
		u.say("Run the line exactly as shown: it needs -u 0 and -v /var/run/docker.sock:/var/run/docker.sock, which let it talk to Docker.")
		return exitFail
	}
	selfID := netdetect.ContainerID()
	if selfID == "" {
		u.say("coyote update runs as a container of the new image, with the Docker socket:")
		u.say("  %s", agent.UpdateLine(agent.ImageRepo()+":NEW-VERSION"))
		return exitAskUser
	}
	self, err := u.e.InspectContainer(ctx, selfID)
	if err != nil {
		u.say("Cannot read this update's own container from Docker: %v", err)
		return exitFail
	}
	u.newRef, u.newID = self.Config.Image, self.Image
	u.line = agent.UpdateLine(u.newRef)
	if _, ok := compareVersions(u.o.Version, u.o.Version); !ok {
		u.say("This image's version is %q, which cannot be compared with another one. Use a release image (%s:X.Y.Z).", u.o.Version, agent.ImageRepo())
		return exitFail
	}
	u.say("%s update to %s (%s)", brand.Product, u.o.Version, u.newRef)

	g, code := u.find(ctx, self.ID)
	if g == nil {
		return code
	}
	if g.aside != nil {
		if code, done := u.recover(ctx, g); done {
			return code
		}
		if g, code = u.find(ctx, self.ID); g == nil {
			return code
		}
	}
	return u.update(ctx, g.cur)
}

// group is one CoyoteDB container and, during an update, its old one.
type group struct {
	base  string
	cur   *Inspect // named base (nil: none)
	aside *Inspect // named base + asideSuffix (nil: none)
}

// find picks the container to update: the one given with --name, else the
// only CoyoteDB container with a data folder on this computer. Never a
// guess: several → list them and ask for --name.
func (u *updater) find(ctx context.Context, selfID string) (*group, int) {
	list, err := u.e.List(ctx, productLabel)
	if err != nil {
		u.say("Cannot list the containers on this computer: %v", err)
		return nil, exitFail
	}
	var data []*Inspect
	for _, s := range list {
		if s.ID == selfID || strings.HasPrefix(s.ID, selfID) {
			continue
		}
		in, err := u.e.InspectContainer(ctx, s.ID)
		if err != nil {
			if IsNotFound(err) {
				continue
			}
			u.say("Cannot read container %s: %v", s.Name(), err)
			return nil, exitFail
		}
		if isHelper(in) {
			if in.State.Running {
				u.say("Another update is running on this computer (container %s). Wait until it has finished, then run this line again if it asks you to.", in.Name)
				return nil, exitFail
			}
			continue
		}
		if hasData(in) {
			data = append(data, in)
		}
	}
	groups := groupContainers(data, u.o.Name)
	names := make([]string, 0, len(groups))
	for n := range groups {
		names = append(names, n)
	}
	slices.Sort(names)
	if u.o.Name != "" {
		want := strings.TrimSuffix(u.o.Name, asideSuffix)
		if g := groups[want]; g != nil {
			return g, exitOK
		}
		u.say("There is no %s container named %s on this computer.", brand.Product, u.o.Name)
		if len(names) > 0 {
			u.say("%s containers here: %s", brand.Product, strings.Join(names, ", "))
		}
		return nil, exitAskUser
	}
	switch len(names) {
	case 0:
		u.say("There is no %s container on this computer (a container of the %s image with a data volume). Nothing to update.", brand.Product, agent.ImageRepo())
		return nil, exitFail
	case 1:
		return groups[names[0]], exitOK
	}
	u.say("There are %d %s containers on this computer; which one should be updated?", len(names), brand.Product)
	for _, n := range names {
		in := groups[n].show()
		u.say("  %s  (%s, %s)", n, in.Config.Image, in.State.Status)
	}
	u.say("Run the line again with the name, for example:\n  %s --name %s", u.line, exampleName(names, groups))
	return nil, exitAskUser
}

// groupContainers pairs the containers with a data volume into groups by
// name: NAME and NAME-before-update. Which of them count:
//   - both of a pair whose NAME-before-update exists, whatever their
//     command: an update that stopped halfway must find the new
//     container it made, even when that one exited or runs an image
//     whose command cannot be read (a pickup that missed it would try to
//     give the old one its name back while the new one still holds it);
//   - the container named with --name, and its NAME-before-update;
//   - otherwise only CoyoteDB computers (isComputer), so a one-shot job
//     on the same volume (Compose's invites helper) is never listed.
func groupContainers(data []*Inspect, name string) map[string]*group {
	byName := map[string]bool{}
	for _, in := range data {
		byName[in.Name] = true
	}
	want := strings.TrimSuffix(name, asideSuffix)
	groups := map[string]*group{}
	for _, in := range data {
		base, isAside := strings.CutSuffix(in.Name, asideSuffix)
		named := name != "" && base == want
		if !isAside && !named && !byName[base+asideSuffix] && !isComputer(in) {
			continue
		}
		if groups[base] == nil {
			groups[base] = &group{base: base}
		}
		if isAside {
			groups[base].aside = in
		} else {
			groups[base].cur = in
		}
	}
	return groups
}

// show is the container that stands for the group in a list: the current
// one, else the one put aside.
func (g *group) show() *Inspect {
	if g.cur != nil {
		return g.cur
	}
	return g.aside
}

// exampleName picks the name for the "for example" line: a running
// container this line can update (not part of a Compose project, which it
// refuses), else any running one, else the first. names is sorted.
func exampleName(names []string, groups map[string]*group) string {
	best, bestRank := names[0], 0
	for _, n := range names {
		in := groups[n].show()
		rank := 0
		if in.State.Running {
			rank = 1
			if in.Config.Labels["com.docker.compose.project"] == "" {
				rank = 2
			}
		}
		if rank > bestRank {
			best, bestRank = n, rank
		}
	}
	return best
}

// computerCommands are the commands a CoyoteDB computer runs for good
// (setup is the image's default).
var computerCommands = []string{"setup", "up", "join", "witness"}

// isComputer: the container is a CoyoteDB computer, not a one-shot job
// that mounts the same data volume (the try-it's invites helper runs
// `coyote invite`, then exits). The command is read from the entrypoint
// and command together: the word after coyote, also inside a shell line
// ("exec coyote join ..."). When no coyote command can be read (a wrapper
// script of the person's own), a running container counts and a stopped
// one does not.
func isComputer(in *Inspect) bool {
	if sub, ok := coyoteCommand(append(slices.Clone(in.Config.Entrypoint), in.Config.Cmd...)); ok {
		return slices.Contains(computerCommands, sub)
	}
	return in.State.Running
}

// coyoteCommand finds the coyote subcommand in a container's argv: the
// first word after a word that is the program (coyote, or a path ending
// in /coyote). Shell lines are split into words.
func coyoteCommand(argv []string) (string, bool) {
	var words []string
	for _, a := range argv {
		words = append(words, strings.FieldsFunc(a, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '&' || r == '|'
		})...)
	}
	for i, w := range words {
		if (w == brand.Command || strings.HasSuffix(w, "/"+brand.Command)) && i+1 < len(words) {
			return words[i+1], true
		}
	}
	return "", false
}

func isHelper(in *Inspect) bool {
	if len(in.Config.Cmd) > 0 && in.Config.Cmd[0] == "update" {
		return true
	}
	for _, m := range in.Mounts {
		if strings.HasSuffix(m.Destination, "/docker.sock") {
			return true
		}
	}
	return false
}

func hasData(in *Inspect) bool {
	for _, m := range in.Mounts {
		if m.Destination == dataPath {
			return true
		}
	}
	return false
}

// volumeOf names where the data is, for the person.
func volumeOf(in *Inspect) string {
	for _, m := range in.Mounts {
		if m.Destination == dataPath {
			if m.Type == "volume" {
				if isAnonymous(m.Name) {
					return "the volume " + m.Name[:12] + "…"
				}
				return "the volume " + m.Name
			}
			return "the folder " + m.Source
		}
	}
	return "its volume"
}

// ---- the update itself ----

func (u *updater) update(ctx context.Context, cur *Inspect) int {
	if cur == nil {
		u.say("There is no container to update.")
		return exitFail
	}
	if p := cur.Config.Labels["com.docker.compose.project"]; p != "" {
		u.compose(ctx, cur, p)
		return exitFail
	}
	if !cur.State.Running {
		u.say("%s is not running (%s), so this line cannot ask it how the database is doing. Nothing was changed.", cur.Name, cur.State.Status)
		u.say("Start it, wait until `docker exec %s coyote status` shows it back, then run this line again:\n  docker start %s", cur.Name, cur.Name)
		return exitFail
	}
	oldVer := u.containerVersion(ctx, cur)
	c, ok := compareVersions(u.o.Version, oldVer)
	switch {
	case !ok:
		u.say("%s runs version %q, which cannot be compared with %s. Nothing was changed. Update it by hand (the steps: %s).", cur.Name, oldVer, u.o.Version, manualStepsRef)
		return exitFail
	case c == 0:
		u.say("%s already runs %s. Nothing to do here.", cur.Name, oldVer)
		if v, err := u.status(ctx, cur); err == nil && v.canSeeVersions() {
			u.say("%s", u.settledNext(ctx, cur.ID, v))
		}
		return exitOK
	case c < 0:
		u.say("%s runs %s, which is newer than this line's %s. Going back to an older version is never done: a computer that ran the newer one could lose data on the older one. Nothing was changed.", cur.Name, oldVer, u.o.Version)
		return exitFail
	}

	// Read everything needed before anything is touched.
	oldImg, err := u.e.InspectImage(ctx, cur.Image)
	if err != nil {
		u.say("Cannot read the image %s was made from: %v. Nothing was changed.", cur.Name, err)
		return exitFail
	}
	newImg, err := u.e.InspectImage(ctx, u.newRef)
	if err != nil || newImg.ID != u.newID {
		u.say("The image %s is not the one this line runs from (it changed while the line ran?). Nothing was changed; run the line again.", u.newRef)
		return exitFail
	}
	plan, err := Recreate(cur, oldImg, u.newRef)
	if err != nil {
		u.say("Nothing was changed: %v", err)
		return exitFail
	}

	v, err := u.status(ctx, cur)
	var notSetUp *notSetUpError
	switch {
	case errors.As(err, &notSetUp):
		u.say("%s is not set up yet (it shows its setup page), so it holds no database. It is updated straight away.", cur.Name)
		return u.replace(ctx, cur, plan, oldVer, nil)
	case err != nil:
		u.say("Cannot read the database's status on %s: %v. Nothing was changed.", cur.Name, err)
		return exitFail
	}
	me := v.Self
	role := "a copy"
	switch {
	case me.Role == "witness":
		role = "the witness"
	case me.Main:
		role = "the main computer"
	}
	u.say("This computer: %s, %s, on %s.", me.Name, role, oldVer)
	if why := v.notReady(); why != "" {
		nv, ok := u.settle(ctx, cur, v)
		if !ok {
			return exitFail
		}
		v, me = nv, nv.Self
	}
	data := v.data()
	switch {
	case me.Role == "witness":
		u.say("Every computer answers and every copy follows the main computer %s. The witness is updated; the database stays up.", v.Main)
	case me.Main && len(data) == 1:
		u.say("This is the only computer that holds the database: there is no copy to take over, so the database is down while it restarts (usually under a minute). No saved write is lost.")
		if !u.confirm("Update it now?") {
			return exitAskUser
		}
	case me.Main:
		if code, ok := u.switchAway(ctx, cur, v); !ok {
			return code
		}
	case v.waitsForOwnUpdate(me):
		u.say("%s waits for this update: it runs PostgreSQL %s and the main computer %s runs PostgreSQL %s, so it does not copy it until it is updated. The other computers answer and keep the database up. %s is updated now.", me.Name, me.ownPG(), v.Main, v.mainPG(), me.Name)
	default:
		u.say("Every computer answers and every copy follows the main computer %s. %s is updated; the database stays up.", v.Main, me.Name)
		if len(data) == 2 && !hasWitness(v) {
			u.say("With two computers that hold the database and no witness, saving waits while %s restarts (seconds), then carries on.", me.Name)
		}
	}
	return u.replace(ctx, cur, plan, oldVer, &me)
}

func hasWitness(v view) bool {
	for _, m := range v.Members {
		if m.Role == "witness" {
			return true
		}
	}
	return false
}

// switchAway: this computer is the main computer of a database with
// copies. It goes last: only when every other computer is updated does it
// switch the main computer over to an updated copy (the planned switch,
// unchanged: it waits until that copy has every saved write).
func (u *updater) switchAway(ctx context.Context, cur *Inspect, v view) (int, bool) {
	see := v.canSeeVersions()
	if see {
		var older []string
		for _, m := range v.remaining(u.o.Version) {
			if !m.This {
				older = append(older, m.Name)
			}
		}
		for _, m := range v.unknown() { // not known to be done: not done
			older = append(older, m.Name)
		}
		if len(older) > 0 {
			u.say("This is the main computer, which is updated last. Update the other computers first: run this same line on %s, one at a time, in that order. Nothing was changed.", strings.Join(older, ", "))
			u.say("  %s", u.line)
			return exitFail, false
		}
	} else {
		var others []string
		for _, m := range v.Members {
			if !m.This {
				others = append(others, m.Name)
			}
		}
		u.say("%s", oldMainWords(strings.Join(others, ", "), u.o.Version, u.o.Yes))
		if !u.o.Yes && !u.confirm("Have you updated all of them?") {
			return exitAskUser, false
		}
	}
	to, ok := v.pickSwitchTarget(u.o.Version, see)
	if !ok {
		u.say("No copy is ready to become the main computer right now. Nothing was changed; run this line again in a moment.")
		return exitFail, false
	}
	u.say("First the main computer switches over to %s (it waits until %s has every saved write; apps reconnect by themselves).", to.Name, to.Name)
	// A switch-over that was cancelled changed nothing, so it is tried
	// again (switchTries in all) while this computer is still the main
	// computer: a brief network hiccup between two computers cancels one.
	var out string
	for try := 1; ; try++ {
		sctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
		o, errOut, code, err := u.e.Exec(sctx, cur.ID, "coyote", "switch", "--to", to.Name)
		cancel()
		if err == nil && code == 0 {
			out = o
			break
		}
		msg := strings.TrimSpace(o + "\n" + errOut)
		if err != nil {
			msg = strings.TrimSpace(msg + " " + err.Error())
		}
		u.say("  - the switch-over did not happen: %s", msg)
		nv, serr := u.status(ctx, cur)
		if serr == nil && !nv.Self.Main && nv.Main != "" {
			break // it moved after all: go on as after a switch-over
		}
		if serr != nil || try == switchTries || !sleep(ctx, 5*time.Second) {
			u.say("The switch-over did not happen, so this computer is still the main computer. Nothing was changed on this computer. Run this line again when `docker exec %s coyote status` shows every computer back.", cur.Name)
			return exitFail, false
		}
		u.say("  - trying again (%d of %d)", try+1, switchTries)
	}
	if s := strings.TrimSpace(out); s != "" {
		u.say("  %s", strings.ReplaceAll(s, "\n", "\n  "))
	}
	deadline := time.Now().Add(3 * time.Minute)
	for {
		nv, err := u.status(ctx, cur)
		if err == nil && nv.Main == to.Name && !nv.Self.Main {
			break
		}
		if time.Now().After(deadline) {
			u.say("The switch-over was accepted but %s is not yet shown as the main computer. Nothing was changed on this computer; run this line again in a moment.", to.Name)
			return exitFail, false
		}
		if !sleep(ctx, time.Second) {
			return exitFail, false
		}
	}
	u.say("  %s is the main computer now. This computer is a copy and is updated next.", to.Name)
	return exitOK, true
}

// replace swaps the container: the old one aside (renamed), the new one
// made with its settings, the old one stopped cleanly, the new one
// started; the old one is removed only once this computer is back.
func (u *updater) replace(ctx context.Context, cur *Inspect, plan *Plan, oldVer string, me *member) int {
	base, aside := cur.Name, cur.Name+asideSuffix
	policy := cur.HostConfig.RestartPolicy
	u.say("Updating %s (container %s) from %s to %s:", nameOr(me, base), base, oldVer, u.o.Version)
	for _, n := range plan.Notes {
		u.say("  %s", n)
	}
	if err := u.e.Rename(ctx, cur.ID, aside); err != nil {
		u.say("Could not rename %s: %v. Nothing was changed.", base, err)
		return exitFail
	}
	u.step("renamed", "kept the old container aside as %s", aside)

	newID, err := u.e.Create(ctx, base, plan.Body)
	if err == nil {
		for net, ep := range plan.Connect {
			if err = u.e.Connect(ctx, net, newID, ep); err != nil {
				err = fmt.Errorf("connect it to the network %s: %w", net, err)
				break
			}
		}
	}
	if err != nil {
		u.say("Could not make the new container: %v", err)
		if newID != "" {
			_ = u.e.Remove(ctx, newID, true)
		}
		if rerr := u.e.Rename(ctx, cur.ID, base); rerr != nil {
			u.say("And could not give the old container its name back: %v. Run: docker rename %s %s", rerr, aside, base)
			return exitFail
		}
		u.say("The old container is %s again and still running. Nothing else was changed.", base)
		return exitFail
	}
	u.step("created", "made the new container %s (the same settings, image %s)", base, u.newRef)

	// While it is aside, the old container must never start again by
	// itself (a restart of Docker with "always"): two programs on one data
	// folder. The new container carries the original policy.
	if err := u.e.SetRestart(ctx, cur.ID, "no", 0); err != nil {
		u.say("Could not stop the old container from restarting by itself: %v", err)
		return u.backBeforeStart(ctx, base, aside, cur.ID, newID, policy.Name, policy.MaximumRetryCount, me)
	}
	stop := minStop
	if cur.Config.StopTimeout != nil && time.Duration(*cur.Config.StopTimeout)*time.Second > stop {
		stop = time.Duration(*cur.Config.StopTimeout) * time.Second
	}
	at := time.Now()
	if err := u.e.Stop(ctx, cur.ID, stop); err != nil {
		u.say("Could not stop the old container: %v", err)
		return u.backBeforeStart(ctx, base, aside, cur.ID, newID, policy.Name, policy.MaximumRetryCount, me)
	}
	clean := ""
	if in, err := u.e.InspectContainer(ctx, cur.ID); err == nil && in.State.ExitCode != 0 {
		clean = fmt.Sprintf(" (it ended with code %d, not a clean stop; the new one recovers the data as after a power cut, losing nothing saved)", in.State.ExitCode)
	}
	u.step("stopped", "stopped the old container in %s%s", time.Since(at).Round(100*time.Millisecond), clean)

	if err := u.e.Start(ctx, newID); err != nil {
		in, ierr := u.e.InspectContainer(ctx, newID)
		if ierr == nil && !in.Started() {
			u.say("The new container could not start: %v", err)
			return u.backBeforeStart(ctx, base, aside, cur.ID, newID, policy.Name, policy.MaximumRetryCount, me)
		}
		u.say("The new container did not start cleanly: %v", err)
		return u.afterStart(ctx, base, aside, newID, me, err.Error())
	}
	u.step("started", "started the new container")
	return u.finish(ctx, base, aside, newID, me)
}

func nameOr(me *member, s string) string {
	if me != nil && me.Name != "" {
		return me.Name
	}
	return s
}

// finish waits until this computer is back on the new container, then
// removes the old one and says what is next.
func (u *updater) finish(ctx context.Context, base, aside, newID string, me *member) int {
	v, why := u.waitBack(ctx, newID, me)
	if why != "" {
		return u.afterStart(ctx, base, aside, newID, me, why)
	}
	if err := u.e.Remove(ctx, aside, false); err != nil && !IsNotFound(err) {
		u.say("%s is back, but the old container %s could not be removed (%v). Remove it yourself: docker rm %s", base, aside, err, aside)
	} else {
		u.say("  - removed the old container (the data stays where it was)")
	}
	if v == nil {
		u.say("%s now runs %s.", base, u.o.Version)
		return exitOK
	}
	u.say("%s now runs %s.", v.Self.Name, u.o.Version)
	u.say("%s", u.settledNext(ctx, newID, *v))
	return exitOK
}

// settledNext is the next step, from a view in which every other computer
// has reported again. Right after this computer is back its view of the
// others can be stale for a moment (not answering, no version), and a
// computer whose version is not known must never be named as the one to
// update next: it may be done already. So it waits up to settleWait for
// every report; a computer still silent after that keeps the version it
// last reported in this run, if any, else nextStep says plainly that its
// version is not known.
func (u *updater) settledNext(ctx context.Context, id string, v view) string {
	if len(v.unknown()) > 0 {
		u.say("  - waiting until every computer has reported again (up to a minute)")
		deadline := time.Now().Add(settleWait)
		for len(v.unknown()) > 0 && time.Now().Before(deadline) {
			if !sleep(ctx, time.Second) {
				break
			}
			if nv, err := u.status(ctx, &Inspect{ID: id}); err == nil {
				v = nv
			}
		}
	}
	return withSeen(v, u.seen).nextStep(u.o.Version, u.line)
}

// waitBack waits until the new container's computer is back: a copy
// following the main computer live and allowed to take over again, the
// witness in place, a lone computer the main computer. why is set when it
// did not come back.
func (u *updater) waitBack(ctx context.Context, id string, me *member) (*view, string) {
	deadline := time.Now().Add(u.o.Wait)
	last := ""
	for {
		in, err := u.e.InspectContainer(ctx, id)
		if err == nil && !in.State.Running {
			return nil, fmt.Sprintf("it stopped (exit code %d)", in.State.ExitCode)
		}
		v, err := u.status(ctx, in)
		var notSetUp *notSetUpError
		switch {
		case me == nil && errors.As(err, &notSetUp):
			u.say("  - %s is running its setup page again", in.Name)
			return nil, ""
		case err == nil:
			s := v.Self
			ok := false
			switch {
			case s.Role == "witness":
				ok = s.State == "witness" && v.Leader != ""
			case s.Main:
				ok = s.State == "primary"
			default:
				ok = s.State == "standby" && s.Streaming && s.InSyncSet && v.Main != ""
			}
			if ok {
				u.say("  - %s is back: %s", s.Name, backWords(v))
				return &v, ""
			}
			now := waitWords(s)
			if s.Progress != nil {
				now = fmt.Sprintf("copying the data, %d%%", *s.Progress)
			}
			if now != last {
				u.say("  - not back yet: %s", now)
				last = now
			}
		default:
			if last == "" {
				last = "starting"
				u.say("  - not back yet: %s", last)
			}
		}
		if time.Now().After(deadline) {
			if last == "" {
				last = "no answer yet"
			}
			return nil, fmt.Sprintf("it is not back after %s (%s)", u.o.Wait, last)
		}
		if !sleep(ctx, time.Second) {
			return nil, "the line was interrupted"
		}
	}
}

func backWords(v view) string {
	s := v.Self
	switch {
	case s.Role == "witness":
		return "the witness, in place"
	case s.Main:
		return "the main computer"
	}
	return "a copy following the main computer " + v.Main + " live"
}

// backBeforeStart undoes a replace whose new container never started: the
// new program never ran on the data, so the old container is simply
// started again as it was.
func (u *updater) backBeforeStart(ctx context.Context, base, aside, oldID, newID, policy string, retries int, me *member) int {
	if newID != "" {
		if err := u.e.Remove(ctx, newID, true); err != nil && !IsNotFound(err) {
			u.say("Could not remove the new container: %v. Run: docker rm -f %s, docker rename %s %s, docker start %s", err, base, aside, base, base)
			return exitFail
		}
	}
	if policy == "" {
		policy = "no"
	}
	if err := u.e.SetRestart(ctx, oldID, policy, retries); err != nil {
		u.say("Could not give the old container its restart setting back (%s): %v", policy, err)
	}
	if err := u.e.Rename(ctx, oldID, base); err != nil {
		u.say("Could not give the old container its name back: %v. Run: docker rename %s %s, then docker start %s", err, aside, base, base)
		return exitFail
	}
	if err := u.e.Start(ctx, oldID); err != nil {
		u.say("Could not start the old container again: %v. Run: docker start %s", err, base)
		return exitFail
	}
	u.say("The new version never started, so nothing ran on the data: %s is back on the old version as it was.", base)
	if _, why := u.waitBack(ctx, oldID, me); why != "" {
		u.say("But %s is not back yet: %s. Check with: docker exec %s coyote status", base, why, base)
		return exitFail
	}
	u.say("Nothing was updated. Check the new image (%s), then run this line again.", u.newRef)
	return exitFail
}

// afterStart: the new container started (so the new program ran on the
// data) and then failed or did not come back. Going back to the older
// version on data a newer one ran on is never done (ARCHITECTURE.md
// "Updating a cluster": no downgrades), so the old container stays
// stopped and kept; nothing is deleted.
func (u *updater) afterStart(ctx context.Context, base, aside, newID string, me *member, why string) int {
	vol := "its volume"
	if in, err := u.e.InspectContainer(ctx, newID); err == nil {
		vol = volumeOf(in)
	}
	u.say("The new container %s started, so %s ran on this computer's data, and then %s.", base, u.o.Version, why)
	u.say("Going back to the older version on data a newer one ran on is never done, so the old container stays stopped, kept as %s. Nothing was deleted: the data is in %s.", aside, vol)
	u.say("Next:")
	u.say("  docker logs --tail 50 %s        (why it stopped or waits)", base)
	u.say("  docker exec %s coyote status    (once it runs)", base)
	u.say("Then run this line again (or the line of a fixed version): if %s runs, it waits until it is back; if it stopped, it makes it again. Either way it then removes %s.", base, aside)
	if me != nil && me.Role != "witness" {
		u.say("Until then the other computers keep the database up.")
	}
	return exitFail
}

// recover finishes or undoes an update that stopped halfway (the line was
// killed, the computer restarted). done: nothing more to do (code is the
// exit code); else the normal update follows.
func (u *updater) recover(ctx context.Context, g *group) (int, bool) {
	aside, cur := g.aside, g.cur
	u.say("An earlier update of %s stopped halfway; picking it up.", g.base)
	if cur != nil && cur.State.Running && aside.State.Running {
		u.say("Both %s and %s are running on the same data. Stop the old one now: docker stop %s  Then run this line again.", g.base, aside.Name, aside.Name)
		return exitFail, true
	}
	switch {
	case cur == nil:
		// Renamed aside, the new container not made yet.
		if err := u.e.Rename(ctx, aside.ID, g.base); err != nil {
			u.say("Could not give %s its name back: %v. Run: docker rename %s %s", aside.Name, err, aside.Name, g.base)
			return exitFail, true
		}
		u.say("  - %s has its name back", g.base)
		if !aside.State.Running {
			return u.restartOld(ctx, g.base, aside.ID)
		}
		return 0, false
	case !cur.Started():
		// The new container was made but never started: nothing new ran
		// on the data. Undo to the old container.
		if cur.Image == aside.Image {
			u.say("%s was made but never started and has the same image as %s; this is not what an update leaves. Remove the one you do not want, then run this line again.", g.base, aside.Name)
			return exitFail, true
		}
		rp := cur.HostConfig.RestartPolicy
		if err := u.e.Remove(ctx, cur.ID, true); err != nil {
			u.say("Could not remove the unstarted new container: %v. Run: docker rm %s", err, g.base)
			return exitFail, true
		}
		u.say("  - removed the new container, which never started")
		if rp.Name == "" {
			rp.Name = "no"
		}
		if err := u.e.SetRestart(ctx, aside.ID, rp.Name, rp.MaximumRetryCount); err != nil {
			u.say("Could not give %s its restart setting back (%s): %v", aside.Name, rp.Name, err)
			return exitFail, true
		}
		if err := u.e.Rename(ctx, aside.ID, g.base); err != nil {
			u.say("Could not give %s its name back: %v. Run: docker rename %s %s", aside.Name, err, aside.Name, g.base)
			return exitFail, true
		}
		u.say("  - %s has its name and restart setting back", g.base)
		if !aside.State.Running {
			return u.restartOld(ctx, g.base, aside.ID)
		}
		return 0, false
	default:
		// The new container started: the new program ran on the data. Only
		// forward from here.
		if !cur.State.Running {
			return u.forward(ctx, g), true
		}
		u.say("  - the new container %s already runs; waiting until this computer is back", g.base)
		return u.finish(ctx, g.base, aside.Name, cur.ID, nil), true
	}
}

// forward: the new container of an earlier update ran and then stopped.
// The data may now be on its version, so only that version or a newer one
// may run it: this line makes the container again from the old one's
// settings with its own image when that is at least as new (the same line
// once the cause is fixed, or the line of a fixed version), else it says
// what to do. The old container stays aside until the new one is back.
func (u *updater) forward(ctx context.Context, g *group) int {
	cur, aside := g.cur, g.aside
	ran := cur.Config.Labels["org.opencontainers.image.version"]
	if c, ok := compareVersions(u.o.Version, ran); !ok || c < 0 {
		return u.afterStart(ctx, g.base, aside.Name, cur.ID, nil, fmt.Sprintf("stopped (exit code %d); it is %s, and this line's %s is not newer", cur.State.ExitCode, cmpOr(ran, "an unknown version"), u.o.Version))
	}
	oldImg, err := u.e.InspectImage(ctx, aside.Image)
	if err != nil {
		u.say("Cannot read the image %s was made from: %v. Nothing was changed.", aside.Name, err)
		return exitFail
	}
	plan, err := Recreate(&Inspect{Raw: aside.Raw, ID: aside.ID, Name: g.base, Image: aside.Image, Config: aside.Config, HostConfig: aside.HostConfig, Mounts: aside.Mounts}, oldImg, u.newRef)
	if err != nil {
		u.say("Nothing was changed: %v", err)
		return exitFail
	}
	u.say("  - the new container %s (%s) stopped with exit code %d; making it again with %s (the data stays)", g.base, cmpOr(ran, "?"), cur.State.ExitCode, u.newRef)
	if err := u.e.Remove(ctx, cur.ID, false); err != nil {
		u.say("Could not remove the stopped container %s: %v. Run: docker rm %s, then this line again.", g.base, err, g.base)
		return exitFail
	}
	// The old container's own restart policy is in its settings; it
	// became "no" while aside, and the new container gets the original.
	if rp := cur.HostConfig.RestartPolicy; rp.Name != "" {
		plan.Body["HostConfig"].(map[string]any)["RestartPolicy"] = map[string]any{"Name": rp.Name, "MaximumRetryCount": rp.MaximumRetryCount}
	}
	newID, err := u.e.Create(ctx, g.base, plan.Body)
	if err == nil {
		for net, ep := range plan.Connect {
			if err = u.e.Connect(ctx, net, newID, ep); err != nil {
				break
			}
		}
	}
	if err != nil {
		u.say("Could not make the new container: %v. The old container stays aside as %s (do not start it: a newer version ran on the data).", err, aside.Name)
		if newID != "" {
			_ = u.e.Remove(ctx, newID, true)
		}
		return exitFail
	}
	u.step("created", "made the new container %s", g.base)
	if err := u.e.Start(ctx, newID); err != nil {
		u.say("The new container did not start: %v", err)
		return u.afterStart(ctx, g.base, aside.Name, newID, nil, "could not start")
	}
	u.step("started", "started the new container")
	return u.finish(ctx, g.base, aside.Name, newID, nil)
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// restartOld starts the old container again (it was stopped by the
// update that stopped halfway) and waits until it is back, so the normal
// update can check the database as always.
func (u *updater) restartOld(ctx context.Context, base, id string) (int, bool) {
	if err := u.e.Start(ctx, id); err != nil {
		u.say("Could not start %s again: %v. Run: docker start %s", base, err, base)
		return exitFail, true
	}
	u.say("  - started %s again on its old version; waiting until it is back", base)
	if _, why := u.waitBack(ctx, id, &member{Name: base}); why != "" {
		u.say("%s is not back: %s. Check with: docker exec %s coyote status, then run this line again.", base, why, base)
		return exitFail, true
	}
	return 0, false
}

// ---- asking the container ----

type notSetUpError struct{}

func (*notSetUpError) Error() string { return "not set up" }

// status is `coyote status --json` in the container, as its own user.
func (u *updater) status(ctx context.Context, in *Inspect) (view, error) {
	if in == nil {
		return view{}, errors.New("no container")
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, errOut, _, err := u.e.Exec(sctx, in.ID, "coyote", "status", "--json")
	if err != nil {
		return view{}, err
	}
	var probe struct {
		Running *bool `json:"running"`
		SetUp   *bool `json:"set_up"`
	}
	if json.Unmarshal([]byte(out), &probe) == nil && probe.SetUp != nil && !*probe.SetUp {
		return view{}, &notSetUpError{}
	}
	var s agent.Status
	if err := json.Unmarshal([]byte(out), &s); err != nil || s.Self == "" {
		msg := strings.TrimSpace(out + " " + errOut)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return view{}, fmt.Errorf("no status yet (%s)", msg)
	}
	v := viewOf(s).withRunsPG(u.containerPG(ctx, in.ID))
	for _, m := range v.Members {
		if m.Version != "" {
			if u.seen == nil {
				u.seen = map[string]string{}
			}
			u.seen[m.Name] = m.Version
		}
	}
	return v, nil
}

// containerPG is the PostgreSQL the program in container id runs ("18.6",
// from `coyote version`; "" when it cannot tell). A container's program
// never changes, so it is asked once.
func (u *updater) containerPG(ctx context.Context, id string) string {
	if pg, ok := u.runsPG[id]; ok {
		return pg
	}
	vctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, _, code, err := u.e.Exec(vctx, id, "coyote", "version")
	if err != nil || code != 0 {
		return ""
	}
	if u.runsPG == nil {
		u.runsPG = map[string]string{}
	}
	u.runsPG[id] = pgOfVersion(out)
	return u.runsPG[id]
}

// containerVersion is `coyote version` in the container ("0.3.2"), else
// the image's version label.
func (u *updater) containerVersion(ctx context.Context, in *Inspect) string {
	vctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, _, code, err := u.e.Exec(vctx, in.ID, "coyote", "version")
	if f := strings.Fields(out); err == nil && code == 0 && len(f) >= 2 {
		return f[1]
	}
	return in.Config.Labels["org.opencontainers.image.version"]
}

// confirm asks on a terminal; without one (the line has no -it) it
// prints the line with --yes and the answer is no.
func (u *updater) confirm(q string) bool {
	if u.o.Yes {
		return true
	}
	if u.o.Terminal && u.o.In != nil {
		fmt.Fprintf(u.o.Out, "%s Type yes to go on: ", q)
		l, _ := bufio.NewReader(u.o.In).ReadString('\n')
		if strings.EqualFold(strings.TrimSpace(l), "yes") {
			return true
		}
		u.say("Nothing was changed.")
		return false
	}
	u.say("Nothing was changed. To go on, run the line with --yes:\n  %s%s --yes", u.line, u.nameArg)
	return false
}

// settleWait: how long a line waits for a database that is not ready before
// it refuses. Right after the previous computer's update (the line it
// printed says to go on) the others can still be catching up for a few
// seconds; nothing is touched while it waits.
const settleWait = time.Minute

// switchTries: how often the main computer's line asks for the switch-over
// before it gives up (each attempt that fails changes nothing).
const switchTries = 3

// settle waits up to settleWait until the database is ready, saying what
// it waits for. It reports false (and says why, "Nothing was changed")
// if it is still not ready.
func (u *updater) settle(ctx context.Context, cur *Inspect, v view) (view, bool) {
	what, advice := v.notReadyWhy()
	u.say("  - waiting up to a minute: %s", what)
	deadline := time.Now().Add(settleWait)
	for time.Now().Before(deadline) {
		if !sleep(ctx, time.Second) {
			break
		}
		nv, err := u.status(ctx, cur)
		if err != nil {
			continue
		}
		w, a := nv.notReadyWhy()
		if w == "" {
			u.say("  - ready")
			return nv, true
		}
		if w != what {
			u.say("  - waiting: %s", w)
		}
		what, advice = w, a
	}
	u.say("Not now: %s %s Nothing was changed.", what, advice)
	return view{}, false
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
