package agent

import (
	"fmt"
	"path/filepath"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/netdetect"
	"coyotedb.com/coyote/internal/paths"
	"coyotedb.com/coyote/internal/svc"
)

// The banner a node prints once it reaches its role (audit #3, #4): what
// it is, how to connect an app (the app's connection string through the
// client port, never the admin one), the next things to do, and what
// keeps it running. No secret is ever printed here: the banner also goes
// to `docker logs` and the service's log.

// bannerInput is what the banner says, gathered by readyLines.
type bannerInput struct {
	Name    string
	Witness bool
	Main    bool
	MainOf  string // the main computer's name, for a copy
	Backups []string
	LogDir  string
	DataDir string
	// DefaultDir: DataDir is the default folder, so commands need no
	// --data-dir.
	DefaultDir bool
	Service    bool   // run by the background service
	Container  string // "docker" and the like, "" when not in one
	// ContainerID names this container in docker exec lines ("": CONTAINER).
	ContainerID string
	// ServiceOK: `service install` accepts DataDir here (not a home
	// folder on macOS/Linux).
	ServiceOK bool
}

// readyLines is the banner for this node now.
func (a *Agent) readyLines(st cluster.State) []string {
	_, role := a.currentPG()
	in := bannerInput{
		Name: a.name, Witness: a.role == cluster.RoleWitness, Main: role == "primary", MainOf: a.primaryName(st),
		LogDir: a.node.LogDir(), DataDir: a.node.StateDir, Service: a.cfg.Service || a.inService, ServiceOK: svc.CanUseDataDir(a.node.StateDir),
	}
	if d, err := paths.DefaultDataDir(); err == nil && samePath(d, a.node.StateDir) {
		in.DefaultDir = true
	}
	if kind, ok := netdetect.Container(); ok {
		in.Container, in.ContainerID = kind, netdetect.ContainerID()
	}
	if !in.Witness {
		in.Backups = a.backupBanner(st)
	}
	return readyBanner(in)
}

// readyBanner is pure (banner_test.go).
func readyBanner(in bannerInput) []string {
	cmd := func(sub string) string {
		switch {
		case netdetect.Runtime(in.Container) != "":
			ref, _ := ContainerRef(in.ContainerID)
			return in.Container + " exec " + ref + " " + brand.Command + " " + sub
		case in.DefaultDir || in.Container != "":
			return brand.Command + " " + sub
		}
		return brand.Command + " " + sub + " --data-dir " + quoteArg(in.DataDir)
	}
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	add("")
	switch {
	case in.Witness:
		add("Witness %s is running: it holds no data; it only helps the others agree.", in.Name)
	case in.Main:
		add("Your database is running (%s, the main computer).", in.Name)
	default:
		add("Your database is running here too (%s, a copy of %s, following live).", in.Name, in.MainOf)
	}
	if !in.Witness {
		add("  Connect your app:  %s   (prints the connection string for your app)", cmd("conninfo"))
	}
	add("  Add a computer:    %s", cmd("invite"))
	add("  Control panel:     %s", cmd("dashboard"))
	label := "Backups:"
	for _, l := range in.Backups {
		add("  %-18s %s", label, l)
		label = ""
	}
	add("  Logs:              %s", in.LogDir)
	switch {
	case in.Service:
		add("It runs in the background and starts again when the computer restarts.")
	case in.Container != "":
		add("It keeps running in the background in %s; started with --restart unless-stopped, it also comes back after a restart of the computer.", containerName(in.Container))
	default:
		what := "the database on this computer"
		if in.Witness {
			what = "the witness"
		}
		add("Keep this window open: closing it (or Ctrl-C) stops %s. Start it again with: %s", what, cmd("up"))
		if in.ServiceOK {
			add("To keep it running in the background, also after a restart: %s service install --data-dir %s (administrator rights)", brand.Command, quoteArg(in.DataDir))
		} else {
			add("The background service cannot use a folder inside your home folder, so keep this window open while you need it.")
		}
	}
	return out
}

func containerName(kind string) string {
	if kind == "docker" {
		return "Docker"
	}
	return "the container"
}

func samePath(a, b string) bool {
	x, err1 := filepath.Abs(a)
	y, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && filepath.Clean(x) == filepath.Clean(y)
}
