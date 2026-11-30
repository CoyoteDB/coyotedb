package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/pg"
)

// `coyote join` / `coyote witness` with a code, while CoyoteDB already
// runs on this data folder and waits for its setup page (`coyote setup`,
// or the Docker image, whose default is `setup`, D68): the code is handed
// to that running program, which joins exactly as its setup page would
// (POST /v1/setup/join over the local control port, with the CLI's bearer
// token), and this command follows it until it is done. Before, the person
// was told "Nothing to do" with the code in hand.
//
// This is also the second half of the one-line Docker paste
// (agent.Paste.Docker): `docker run -d … setup; echo CODE | docker exec -i
// coyote-witness coyote witness`. The exec'd command may start before the
// container's own program holds the data folder; inside a container whose
// main program is coyote it waits for it instead of starting a second
// one (execHelper).

// setupWait bounds how long the command waits for the running program to
// answer (a container that is still starting).
const setupWait = 90 * time.Second

// handoverReq is what the command was asked to do.
type handoverReq struct {
	cmd       string // "join" or "witness"
	code      string
	name      string
	advertise []string
	mixed     bool
}

// handToSetupPage hands the code over when a program waits for its setup
// page on node's folder. ok false: nothing is waiting, carry on as usual.
func handToSetupPage(node pg.Node, req handoverReq, stdout, stderr io.Writer) (code int, ok bool) {
	held := folderInUse(node)
	if !held {
		if !execHelper() {
			return 0, false
		}
		fmt.Fprintf(stdout, "Waiting for %s in this container to start…\n", brand.Product)
		deadline := time.Now().Add(setupWait)
		for !held && time.Now().Before(deadline) {
			time.Sleep(250 * time.Millisecond)
			held = folderInUse(node)
		}
		if !held {
			fmt.Fprintf(stderr, "%s is not running in this container. Start this container again (docker start with its name), then run the same command again.\n", brand.Product)
			return 1, true
		}
	}
	c, setUp, err := waitControl(node)
	switch {
	case err != nil && execHelper():
		fmt.Fprintf(stderr, "%s in this container does not answer (%v). See what it says in this container's log (docker logs with its name); then run the same command again.\n", brand.Product, err)
		return 1, true
	case err != nil, setUp:
		return 0, false // not ours to handle: alreadyRunning or the agent says what is going on
	}
	role := string(cluster.RoleData)
	if req.cmd == "witness" {
		role = string(cluster.RoleWitness)
	}
	body := agent.SetupJoinRequest{Code: req.code, Name: req.name, Role: role, AllowMixedOS: req.mixed}
	if len(req.advertise) > 0 {
		body.Advertise = req.advertise[0]
		if len(req.advertise) > 1 {
			fmt.Fprintf(stdout, "Note: the setup page takes one address; using %s.\n", req.advertise[0])
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	var v agent.SetupView
	err = c.Do(ctx, http.MethodPost, "/setup/join", body, &v)
	cancel()
	if err != nil {
		var ae *control.APIError
		if errors.As(err, &ae) {
			switch {
			case ae.Code == "already_set_up":
				fmt.Fprintf(stderr, "This computer is being set up already (its setup page is busy). Wait for it, or see it: %s status\n", brand.Command)
				return 1, true
			case ae.Status == http.StatusUnprocessableEntity:
				fmt.Fprintln(stderr, upperFirst(ae.Message))
				return 1, true
			}
		}
		return apiFail(stderr, node, err), true
	}
	fmt.Fprintf(stdout, "%s is running here, waiting to be set up: it joins the database now with this code.\n", brand.Product)
	return followSetup(c, node, req.cmd, stdout, stderr), true
}

// folderInUse: a program holds node's data folder lock.
func folderInUse(node pg.Node) bool {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l, err := pg.AcquireLock(ctx, node.LockPath(), nil)
	if err == nil {
		_ = l.Unlock()
		return false
	}
	return errors.Is(err, context.Canceled)
}

// waitControl waits until the program on node answers its control port.
// setUp: it is a member already (not waiting for its setup page).
func waitControl(node pg.Node) (c *control.Client, setUp bool, err error) {
	wait := 10 * time.Second // a program that holds the folder answers within moments
	if execHelper() {
		wait = setupWait // a container that is still starting
	}
	deadline := time.Now().Add(wait)
	for {
		c, err = control.NewClient(node.StateDir, 0)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			var v agent.SetupView
			err = c.Do(ctx, http.MethodGet, "/setup", nil, &v)
			cancel()
			if err == nil {
				return c, v.State == "member", nil
			}
		}
		if time.Now().After(deadline) {
			return nil, false, err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// stepWords are the setup steps in words (dashboard/API.md §4).
var stepWords = map[string]string{
	"contact":  "Contacting your database",
	"download": "Getting PostgreSQL",
	"verify":   "Checking PostgreSQL",
	"copy":     "Copying the data",
	"follow":   "Following the main computer live",
	"start":    "Starting",
	"prepare":  "Preparing",
}

// followSetup prints the join's steps until it is done or failed. Ctrl-C
// stops following only; the running program carries on.
func followSetup(c *control.Client, node pg.Node, cmd string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	said := map[string]string{}
	saidDetail := map[string]string{}
	lastPct := -1
	for {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		var v agent.SetupView
		err := c.Do(rctx, http.MethodGet, "/setup", nil, &v)
		cancel()
		if err == nil {
			if v.Progress != nil {
				for _, s := range v.Progress.Steps {
					if said[s.ID] == s.State || (s.State != "active" && s.State != "done") {
						continue
					}
					said[s.ID] = s.State
					if w := stepWords[s.ID]; w != "" && s.State == "active" {
						fmt.Fprintf(stdout, "  %s…\n", w)
					}
				}
				for _, s := range v.Progress.Steps {
					// A step's note, such as the address the database
					// sees this computer at.
					if s.Detail != "" && saidDetail[s.ID] != s.Detail && s.State != "pending" && s.State != "skipped" {
						saidDetail[s.ID] = s.Detail
						fmt.Fprintf(stdout, "  %s\n", s.Detail)
					}
				}
				for _, s := range v.Progress.Steps {
					if s.ID == "copy" && s.State == "active" && s.Percent != nil && *s.Percent >= lastPct+25 {
						lastPct = *s.Percent
						fmt.Fprintf(stdout, "  %d%%\n", lastPct)
					}
				}
			}
			switch {
			case v.State == "failed" && v.Error != nil:
				fmt.Fprintf(stderr, "\n%s\n", upperFirst(v.Error.Error))
				if v.Error.Code == "joiner_unreachable" || v.Error.Code == "unreachable" || v.Error.Code == "port_in_use" {
					fmt.Fprintf(stderr, "It waits for the next try: run the same command again once that is fixed.\n")
				}
				return 1
			case v.State == "member" && (v.Progress == nil || v.Progress.Done):
				doneLine(stdout, node, cmd)
				return 0
			}
		}
		select {
		case <-ctx.Done():
			fmt.Fprintf(stdout, "\nStopped following. It carries on by itself; see it with: %s status%s\n", brand.Command, dataDirHint(dirArg(node)))
			return 130
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func doneLine(w io.Writer, node pg.Node, cmd string) {
	what := "a data computer of your database: it has a copy and follows the main computer live"
	if cmd == "witness" {
		what = "a witness of your database: it holds no data; it only helps the others agree"
	}
	fmt.Fprintf(w, "\nDone: this computer is %s.\n", what)
	if execHelper() {
		fmt.Fprintln(w, "It starts again by itself after a restart (Docker's restart policy).")
		return
	}
	fmt.Fprintf(w, "See it with: %s status%s\n", brand.Command, dataDirHint(dirArg(node)))
}
