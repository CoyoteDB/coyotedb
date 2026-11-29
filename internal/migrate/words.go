package migrate

import "fmt"

// The words `coyote migrate` and the dashboard's "Move a database in" page
// share (D72). The dashboard keeps the same sentences in
// dashboard/src/lib/migrate.ts; TestWordsMatchDashboard fails when the two
// drift apart. Change both together.

// The two ways to move a database in.
const (
	ModeOnceTitle = "Copy once (app paused)"
	ModeOnceLine  = "Stop your app, copy everything in one go, then point your app at CoyoteDB. Simplest; your app is offline while it copies."
	ModeLiveTitle = "Keep in sync, switch when ready"
	ModeLiveLine  = "Your app keeps running on the old database while CoyoteDB follows every change; when you are ready, the switch takes seconds."
)

// Phases of a move, a live copy's start, a cutover and a cancel.
const (
	PhaseCheck       = "check"
	PhaseCopyOut     = "copy_out"
	PhaseCopyIn      = "copy_in"
	PhaseIndexes     = "indexes"
	PhaseVerify      = "verify"
	PhaseSequences   = "sequences"
	PhaseSwitch      = "switch"
	PhaseSchema      = "schema"
	PhaseSubscribe   = "subscribe"
	PhaseInitialCopy = "initial_copy"
	PhaseCatchUp     = "catch_up"
	PhaseCleanup     = "cleanup"
)

// phaseTexts are the CLI's own progress lines, without the trailing dots.
var phaseTexts = map[string]string{
	PhaseCheck:       "Checking the source database",
	PhaseCopyOut:     "Copying out of the source",
	PhaseCopyIn:      "Copying into CoyoteDB",
	PhaseIndexes:     "Building indexes and keys",
	PhaseVerify:      "Checking the copy against the source",
	PhaseSequences:   "Moving sequences past the highest id in use",
	PhaseSwitch:      "Switching the copy in",
	PhaseSchema:      "Copying the tables' definitions out of the source",
	PhaseSubscribe:   "Connecting CoyoteDB to the source",
	PhaseInitialCopy: "Copying the rows (the source stays in use)",
	PhaseCatchUp:     "Waiting for the last changes to arrive",
	PhaseCleanup:     "Removing what the move made",
}

// PhaseText is the plain words for a phase ("" for an unknown one).
func PhaseText(phase string) string { return phaseTexts[phase] }

// NotCarried is what never moves with a database, on every surface.
const NotCarried = "Users, roles and permissions of the old server: on CoyoteDB your app logs in as its own user, who can do everything in its database."

// Sentences for the outcome of a job.
const (
	LeftNothing       = "Nothing: the unfinished copy was removed and the old database was not changed."
	LeftNothingLive   = "Nothing: the live copy, its subscription and the publication and replication slot on the old database were removed. Both databases are as they were."
	NextMainChanged   = "Wait until the Overview shows a healthy main computer, then start the move again."
	NextNotMatched    = "Fix what is listed on the old database, then start the move again. Your CoyoteDB database was not changed."
	NextNotMatchedCut = "Something is probably still writing to the old database. Stop it, then press Switch again. Nothing was changed; the live copy keeps running."
	NextNotCaughtUp   = "Check that CoyoteDB can reach the old database, then press Switch again. Nothing was changed."
	NextRetry         = "Check the message above, then try again. Your CoyoteDB database was not changed."
	AppStep           = "Change your app to use this connection string, then start it again."
	LiveFollowing     = "Every change on the old database reaches CoyoteDB within seconds."
	LiveCopying       = "Copying the rows. Your app can keep using the old database."
	LiveStopped       = "The live copy is paused. Switching starts it again first."
	LivePending       = "A switch stopped partway after the copy was checked. Switch again to finish it, or cancel."
)

// NotMainLine says where a live copy is started, followed and switched.
func NotMainLine(main string) string {
	if main == "" {
		return "No computer is the main one right now. Wait until the Overview shows one, then try again."
	}
	return fmt.Sprintf("Open the control panel on %s, the main computer, to do this. A live copy is started, followed and switched there, because only that computer may change the database's settings.", main)
}

// LiveElsewhere says where a running live copy can be followed.
func LiveElsewhere(main string) string {
	return fmt.Sprintf("The live copy runs on %s, the main computer. Open the control panel on %s to follow it or switch.", main, main)
}
