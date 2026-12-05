package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/dockerupdate"
)

// `coyote update` (D90): run from the NEW image with the Docker socket,
//
//	docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock coyotedb/coyote:NEW update
//
// it replaces this computer's CoyoteDB container with the same settings
// and the new image, in the order that keeps the database up.
func cmdUpdate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "the container to update, when this computer has more than one")
	yes := fs.Bool("yes", false, "go on without asking")
	wait := fs.Duration("wait", 30*time.Minute, "how long to wait for this computer to be back")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	socket, ok := dockerSocket()
	if !ok {
		fmt.Fprintf(stdout, "%s update runs as a container of the new image, on the computer to update:\n  %s\n",
			brand.Command, agent.UpdateLine(agent.ImageRepo()+":NEW-VERSION"))
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return dockerupdate.Run(ctx, dockerupdate.Options{
		Socket: socket, Name: *name, Yes: *yes, Wait: *wait, Version: version,
		Terminal: isTerminal(os.Stdin), In: os.Stdin, Out: stdout,
	})
}

func updateHelp() string {
	c := brand.Command
	return fmt.Sprintf(`%[1]s update: update %[2]s in Docker on this computer to a new version. Run it
from the NEW image, on one computer at a time:

  %[3]s

It finds this computer's %[2]s container and makes it again with exactly the
same settings and the new image; the data volume is kept. It goes in the order
that keeps the database up: on a copy or the witness it just updates; on the
main computer it waits until every other computer is updated, switches the
main computer over to an updated copy, then updates. When the database is on
one computer only, it is down for the restart and the line asks first. It
says what to run next, and on which computer.

  --name NAME           the container to update, when this computer has more than one
  --yes                 go on without asking
  --wait 30m            how long to wait for this computer to be back

-u 0 and the Docker socket let it run Docker commands on this computer, once:
it stops when it is done. The steps by hand: %[4]s
`, c, brand.Product, agent.UpdateLine(agent.ImageRepo()+":NEW-VERSION"), brand.UpdateDocsURL)
}
