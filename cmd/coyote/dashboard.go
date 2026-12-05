package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/netdetect"
)

// dataDirHint is " --data-dir DIR" when one was given.
func dataDirHint(d string) string {
	if d == "" {
		return ""
	}
	return " --data-dir " + quoteArg(d)
}

// cmdDashboard asks the running agent for a one-time sign-in link and
// opens it in the default browser (dashboard/API.md §2.1, D36).
func cmdDashboard(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	noOpen := fs.Bool("no-open", false, "only print the sign-in link, do not open a browser")
	host := fs.String("host", "", "host name in the link: 127.0.0.1 (default), localhost or ::1")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	c, node, err := client(*dataDir, *ctlPort)
	if errors.Is(err, control.ErrNotRunning) && !isClusterNode(node) {
		fmt.Fprintf(stderr, "This computer is not set up yet. Run `%s setup%s` to set it up in your browser (or `%s up` to start a new database right here).\n",
			brand.Command, dataDirHint(*dataDir), brand.Command)
		return 3
	}
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var link agent.SessionLink
	if err := c.Do(ctx, http.MethodPost, "/session/links", agent.SessionLinkRequest{Host: *host}, &link); err != nil {
		return apiFail(stderr, node, err)
	}
	_, inContainer := netdetect.Container()
	opened := false
	if !*noOpen && !inContainer {
		if err := openBrowser(link.URL); err == nil {
			opened = true
		} else {
			fmt.Fprintf(stderr, "Could not open a browser (%v). Open the link below yourself.\n", err)
		}
	}
	if inContainer {
		// D68: there is no browser in a container; the browser is on the
		// computer that runs it, through -p 127.0.0.1:PORT:PORT.
		fmt.Fprintf(stdout, "Open this link in a browser on the computer that runs this container (it works once, for 2 minutes):\n\n%s\n", link.URL)
		if note := publishedPortNote(link.URL); note != "" {
			fmt.Fprintf(stdout, "\n%s\n", note)
		}
		return 0
	}
	if opened {
		fmt.Fprintf(stdout, "Opening the %s control panel in your browser.\nIf it does not open, use this link on this computer (it works once, for 2 minutes):\n\n%s\n", brand.Product, link.URL)
	} else {
		fmt.Fprintf(stdout, "Open this link in a browser on this computer (it works once, for 2 minutes):\n\n%s\n", link.URL)
	}
	return 0
}

// publishedPortNote is the one sentence under a sign-in link printed in a
// container (D89): the container cannot see which port of the computer
// its control panel is published on, and the panel answers only under its
// own port number (the Host check against DNS rebinding, internal/control),
// so the link works only where the port is published under the same
// number.
func publishedPortNote(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Port() == "" {
		return ""
	}
	p := u.Port()
	return fmt.Sprintf("The link works only if this container's port %s is published under the same number, as -p 127.0.0.1:%s:%s.", p, p, p)
}

// openBrowser starts the system's URL opener directly (never through a
// shell) and does not wait for the browser.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "linux", "freebsd", "openbsd", "netbsd":
		p, err := exec.LookPath("xdg-open")
		if err != nil {
			return errors.New("xdg-open is not installed")
		}
		cmd = exec.Command(p, url)
	default:
		return fmt.Errorf("no browser opener known for %s", runtime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
