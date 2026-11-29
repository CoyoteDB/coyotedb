package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/pg"
)

// Asking before `remove` and `leave` (audit #5), like the control panel:
// the person types the computer's name. --yes skips the question (for
// scripts); without a terminal and without --yes nothing is done.

// console is where a question is asked and answered.
type console struct {
	in  io.Reader
	tty bool // in is a terminal a person types into
	out io.Writer
}

func stdinConsole(out io.Writer) console {
	return console{in: os.Stdin, tty: isTerminal(os.Stdin), out: out}
}

// Results of confirmTyped.
const (
	confirmYes = iota
	confirmNo
	confirmNoTerminal
)

// confirmTyped asks question and waits for name to be typed. yesCmd is
// the command that does it without asking, named when there is no
// terminal.
func confirmTyped(c console, question, name, yesCmd string) int {
	if !c.tty {
		fmt.Fprintf(c.out, "Nothing was done: this needs a yes, and there is no terminal to ask in. To do it without being asked (in a script): %s\n", yesCmd)
		return confirmNoTerminal
	}
	fmt.Fprintf(c.out, "%s\nType %s to confirm (anything else stops): ", question, name)
	line, err := bufio.NewReader(c.in).ReadString('\n')
	got := strings.TrimSpace(line)
	if got != name || (err != nil && got == "") {
		if got == "" {
			fmt.Fprintln(c.out, "\nNothing was done.")
		} else {
			fmt.Fprintf(c.out, "Nothing was done (you typed %q, not %q).\n", got, name)
		}
		return confirmNo
	}
	return confirmYes
}

// members reads the computers from the running agent (nil when it does
// not answer: the question is still asked, and the agent still checks).
func members(c *control.Client) []agent.MemberView {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var raw json.RawMessage
	if err := c.Do(ctx, http.MethodGet, "/status", nil, &raw); err != nil {
		return nil
	}
	var st agent.Status
	if json.Unmarshal(raw, &st) != nil {
		return nil
	}
	return st.Nodes
}

// findByName is the member called name (or with that id).
func findByName(ms []agent.MemberView, name string) (agent.MemberView, bool) {
	for _, m := range ms {
		if m.Name == name || m.ID == name {
			return m, true
		}
	}
	return agent.MemberView{}, false
}

// switchTarget names a copy to suggest for `switch --to` ("NAME" when
// none is known).
func switchTarget(ms []agent.MemberView) string {
	for _, m := range ms {
		if m.Role == string(cluster.RoleData) && !m.Primary && m.Reachable {
			return m.Name
		}
	}
	return "NAME"
}

// kindOf is "a copy", "the witness" and the like, for the question.
func kindOf(m agent.MemberView) string {
	switch {
	case m.Role == string(cluster.RoleWitness):
		return "a witness"
	case m.Primary:
		return "the main computer"
	}
	return "a copy"
}

func names(ms []agent.MemberView) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Name)
	}
	return strings.Join(out, ", ")
}

// removeQuestion is what `remove` asks.
func removeQuestion(m agent.MemberView) string {
	return fmt.Sprintf("Remove %s (%s) from this database? Its database stops, and it can come back only with a new invite code into an empty folder.", m.Name, kindOf(m))
}

// leaveQuestion is what `leave` asks.
func leaveQuestion(name string) string {
	return fmt.Sprintf("Take this computer (%s) out of the database? Its database stops for good here; the other computers carry on. It can come back only with a new invite code into an empty folder.", name)
}

func yesCmd(sub string, extra ...string) string {
	return strings.Join(append([]string{brand.Command, sub}, extra...), " ")
}

// alreadyRunning: another coyote holds this folder's node lock and its
// control port answers (audit #7). Then `up` (or join, witness, setup)
// says so at once instead of waiting a minute for the lock. A lock held by
// something that does not answer (an agent still stopping its database)
// is left to the normal wait.
func alreadyRunning(node pg.Node, cmd string) (string, bool) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l, err := pg.AcquireLock(ctx, node.LockPath(), nil)
	if err == nil {
		_ = l.Unlock()
		return "", false
	}
	if !errors.Is(err, context.Canceled) {
		return "", false // no lock file yet, or not readable: the agent decides
	}
	c, err := control.NewClient(node.StateDir, 0)
	if err != nil {
		return "", false
	}
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer scancel()
	var st agent.Status
	err = c.Do(sctx, http.MethodGet, "/status", nil, &st)
	var ae *control.APIError
	if errors.As(err, &ae) && ae.Code == "not_set_up" {
		return fmt.Sprintf("CoyoteDB is already running here and waits for its setup page. Nothing to do.\n"+
			"  Open the page: %s dashboard%s\n  Stop it: Ctrl-C in its window, or %s service stop if the background service runs it.",
			brand.Command, dataDirHint(dirArg(node)), brand.Command), true
	}
	if err != nil {
		return "", false
	}
	who := ""
	for _, n := range st.Nodes {
		if n.This {
			who = fmt.Sprintf(" (%s, %s)", n.Name, kindOf(n))
		}
	}
	next := fmt.Sprintf("  See it: %s status%s", brand.Command, dataDirHint(dirArg(node)))
	if cmd == "setup" {
		next = fmt.Sprintf("  Open the control panel: %s dashboard%s", brand.Command, dataDirHint(dirArg(node)))
	}
	return fmt.Sprintf("CoyoteDB is already running here%s. Nothing to do.\n%s\n  Stop it: Ctrl-C in its window, or %s service stop if the background service runs it.",
		who, next, brand.Command), true
}
