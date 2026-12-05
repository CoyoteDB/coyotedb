package agent

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"coyotedb.com/coyote/internal/brand"
)

// Status problems with stable codes (D66). Every problem `coyote status`,
// GET /v1/status and the dashboard show carries a code from problemCodes,
// a short plain line (Summary) for everyone, and a long form (Details,
// Evidence, Commands, Markdown) for people who read logs or hand it to an
// AI agent. The texts live here only: the CLI prints them, the API returns
// them, the dashboard shows what the API returns. Nothing in a problem is
// secret: no invite code, password, key or token is ever put in one.

// Problem is one thing that needs attention, as this node sees it.
type Problem struct {
	Code string `json:"code"`
	// Severity: "problem" (something does not work) or "warning".
	Severity string `json:"severity"`
	// Node: the computer it is about ("": the whole cluster).
	Node string `json:"node,omitempty"`
	// Summary: one plain line.
	Summary string `json:"summary"`
	// Fix: what to do, in one plain sentence.
	Fix string `json:"fix,omitempty"`
	// Details: the long form, paragraphs separated by a blank line: what
	// happened, what it means, likely causes.
	Details string `json:"details"`
	// Evidence: the facts behind it (addresses, times, who saw what).
	Evidence []string `json:"evidence,omitempty"`
	// Commands: exact commands that fix it, in order.
	Commands []string  `json:"commands,omitempty"`
	Since    time.Time `json:"since,omitzero"`
	// SinceText: the words in Summary that give Since on this computer's
	// clock (UTC in a container), so the control panel can show the
	// browser's time in their place (D89). "" when Summary has no time.
	SinceText string `json:"since_text,omitempty"`
	// Address: the facts of an address problem (address_* codes).
	Address *AddressFacts `json:"address,omitempty"`
	// Markdown: a self-contained block for an AI agent (no secrets).
	Markdown string `json:"markdown"`
}

// AddressFacts are the addresses behind an address problem.
type AddressFacts struct {
	// Recorded: what the cluster records for the node (what the others
	// dial: the previous address when it changed).
	Recorded []string `json:"recorded"`
	// Now: what that computer has now (HOST:PORT), when known.
	Now []string `json:"now,omitempty"`
	// Suggested: what to record instead (`node set-address`).
	Suggested []string `json:"suggested,omitempty"`
	// UnreachableFrom: nodes that cannot connect to it.
	UnreachableFrom []string `json:"unreachable_from,omitempty"`
	// OneWay: it can connect to the others; they cannot connect to it.
	OneWay bool `json:"one_way,omitempty"`
}

// CodeInfo is what a code means in general (`coyote explain CODE`, GET
// /v1/problem-codes). Commands are templates: NODE, HOST, PORT are to be
// filled in.
type CodeInfo struct {
	Code     string   `json:"code"`
	Severity string   `json:"severity"`
	Title    string   `json:"title"`
	Meaning  string   `json:"meaning"`
	Causes   []string `json:"causes"`
	Fix      string   `json:"fix"`
	Commands []string `json:"commands"`
	// Where: "status" (a status problem) or "request" (an answer to a
	// command such as set-address).
	Where string `json:"where"`
}

const (
	sevProblem = "problem"
	sevWarning = "warning"
)

// Codes. Stable: clients branch on them.
const (
	codeAddressGone        = "address_gone"
	codeAddressUnreachable = "address_unreachable"
	codeAddressNoAnswer    = "address_no_answer"
	codeAddressNotThisNode = "address_not_this_node"
	codePeersUnreachable   = "peers_unreachable"
	codeWaitingForCluster  = "waiting_for_cluster"
	codeNoLeader           = "no_leader"
	codeNoMain             = "no_main"
	codeMainUnreachable    = "main_unreachable"
	codeNodeUnreachable    = "node_unreachable"
	codeWritesWaiting      = "writes_waiting"
	codeOneCopy            = "one_copy"
	codeWaitingLease       = "waiting_lease"
	codeNoEligibleCopy     = "no_eligible_copy"
	codeTwoNodes           = "two_nodes"
	codeNeedsAttention     = "needs_attention"
	codeNodeWaiting        = "node_waiting"
)

var problemCodes = []CodeInfo{
	{
		Code: codeAddressGone, Severity: sevProblem, Where: "status",
		Title:   "A computer's address changed",
		Meaning: "The computers find each other at the addresses the database records for each of them. This computer no longer has the address recorded for it, so the other computers cannot connect to it. CoyoteDB never changes a recorded address by itself: it tells you and waits for you to confirm the new one. While it lasts, a copy on that computer stops receiving changes and cannot take over; if it was the main computer, it stops being the main computer within seconds (it cannot prove the others reach it) and, where a copy takes over by itself, another computer takes over. No saved write is lost.",
		Causes: []string{
			"The router gave the computer a new address (DHCP), for example after a restart of the router or the computer.",
			"The computer moved to another network (Wi-Fi to cable, another office, a hotspot).",
			"A VPN or Tailscale was turned off, or the computer left the tailnet.",
			"A container or virtual machine was recreated and got a new address.",
		},
		Fix:      "Record the computer's new address. The command checks first that the computer answers there, from the computer you run it on. To stop it happening again, reserve the address in your router (a DHCP reservation) or use Tailscale addresses.",
		Commands: []string{brand.Command + " node set-address NODE HOST:PORT"},
	},
	{
		Code: codeAddressUnreachable, Severity: sevProblem, Where: "status",
		Title:   "The other computers cannot connect to a computer",
		Meaning: "This computer can connect to the others, but they cannot connect to it at the address the database records (one-way). Computers need both directions: the leader sends its updates to every computer, and copies connect to the main computer to follow it. A main computer that no leader reaches gives up its lease, so another can take over safely.",
		Causes: []string{
			"A firewall on this computer (or the network) blocks incoming connections on the cluster port.",
			"The recorded address is one this computer cannot be reached at: a router's address without port forwarding, a container's private address, a wrong --advertise.",
			"The computer's address changed to one behind a router (NAT) that the others cannot reach.",
		},
		Fix:      "Allow incoming connections on the cluster port (7481 by default) on that computer, or record an address the others can reach it at.",
		Commands: []string{brand.Command + " node set-address NODE HOST:PORT"},
	},
	{
		Code: codeAddressNoAnswer, Severity: sevProblem, Where: "request",
		Title:    "Nothing answered at the address",
		Meaning:  "`node set-address` connects to each address first, from the computer you run it on, before it records anything. None of the addresses accepted a connection, so nothing was changed.",
		Causes:   []string{"A typo in the address or the port.", "CoyoteDB is not running on that computer.", "A firewall blocks the port.", "This computer cannot reach that network (only the others can)."},
		Fix:      "Check the address and that CoyoteDB runs on that computer. If it is off, or only other computers can reach it, record it anyway with --force.",
		Commands: []string{brand.Command + " node set-address NODE HOST:PORT", brand.Command + " node set-address --force NODE HOST:PORT"},
	},
	{
		Code: codeAddressNotThisNode, Severity: sevProblem, Where: "request",
		Title:    "Another program or computer answered at the address",
		Meaning:  "Something accepted the connection, but it did not prove it is that computer of this database (its certificate is another computer's, or not this database's). Nothing was changed: recording it would send that computer's traffic to the wrong place.",
		Causes:   []string{"The address belongs to another computer (a typo, or the address was handed to another device).", "It is another computer of this database: check the name.", "Another program listens on that port."},
		Fix:      "Check which computer has that address now, and use the address of the right computer.",
		Commands: []string{brand.Command + " node set-address NODE HOST:PORT"},
	},
	{
		Code: codePeersUnreachable, Severity: sevProblem, Where: "status",
		Title:    "No other computer answers",
		Meaning:  "This computer cannot connect to any other computer at the addresses it knows. Without a majority that reach each other there is no leader, and nothing can change.",
		Causes:   []string{"The other computers are off or CoyoteDB is not running on them.", "Every computer got a new address while the database was off (a router restart can do that).", "This computer is on another network than the others."},
		Fix:      "Start the other computers. Only if their addresses changed, tell each computer where the others are now with --local (it needs no leader); once a majority reach each other the database runs again, and each computer then shows the address to record for it.",
		Commands: []string{brand.Command + " node set-address --local NODE HOST:PORT"},
	},
	{
		Code: codeWaitingForCluster, Severity: sevWarning, Where: "status",
		Title:    "Waiting to reach the other computers",
		Meaning:  "This computer has not heard from the others since it started, so it does not know the database's state yet. It keeps trying the addresses it saved.",
		Causes:   []string{"The other computers are still starting.", "Not enough of them run to choose a leader.", "Their addresses changed."},
		Fix:      "Wait a little, and start the other computers. If nobody answers for long, see peers_unreachable.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeNoLeader, Severity: sevProblem, Where: "status",
		Title:    "The computers cannot agree (no leader)",
		Meaning:  "Not enough voting computers reach each other to choose a leader. Nothing can change until they do: no takeover, no new settings, no new addresses (except --local). Also the answer to a request that needs a leader. The control panel's failover_code for this is no_quorum.",
		Causes:   []string{"More than half of the voting computers are off or cut off.", "Addresses changed and the computers cannot find each other."},
		Fix:      "Start the stopped computers or reconnect them. If addresses changed, use `node set-address --local` on each computer.",
		Commands: []string{brand.Command + " status --details", brand.Command + " node set-address --local NODE HOST:PORT"},
	},
	{
		Code: codeNoMain, Severity: sevProblem, Where: "status",
		Title:    "No main computer",
		Meaning:  "No computer is the main one right now, so apps cannot write. While a copy takes over this lasts seconds.",
		Causes:   []string{"A copy is taking over.", "No copy is safe to take over (see no_eligible_copy)."},
		Fix:      "Wait a few seconds; if no copy takes over, look at the other problems listed.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeMainUnreachable, Severity: sevWarning, Where: "status",
		Title:    "The main computer does not answer this computer",
		Meaning:  "This computer cannot get a report from the main computer. Others may still reach it.",
		Causes:   []string{"The main computer is off or restarting.", "The network between the two is cut.", "The main computer's address changed (see address_gone)."},
		Fix:      "Check that the main computer is on and connected. With a witness or a third computer, a copy takes over by itself if it stays gone; with two computers and no witness, the database waits until it is back.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeNodeUnreachable, Severity: sevWarning, Where: "status",
		Title:    "A computer does not answer",
		Meaning:  "This computer cannot get a report from that computer.",
		Causes:   []string{"The computer is off, asleep, or CoyoteDB stopped on it.", "The network is cut.", "Its address changed (it reports address_gone when it can still connect out)."},
		Fix:      "On that computer, start CoyoteDB again (" + brand.Command + " up, or " + brand.Command + " service start). If it is off or asleep, switch it on.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeWritesWaiting, Severity: sevProblem, Where: "status",
		Title:    "Writes are waiting for a copy",
		Meaning:  "Each write must reach a copy before it is confirmed, so that no confirmed write can be lost, and not enough copies are connected. Writes hang until a copy is back or, by default, until the main computer carries on alone after the wait set in the settings. The control panel's failover_code is strict_waiting when the database is set to wait for good.",
		Causes:   []string{"The copy's computer is off or restarting.", "The copy cannot connect to the main computer (network, address, firewall)."},
		Fix:      "Bring a copy back. Do not change the safety setting to make writes go on unless you accept running on one copy.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeOneCopy, Severity: sevWarning, Where: "status",
		Title:    "Running on one copy",
		Meaning:  "Writes are saved on the main computer only: if its disk dies now, writes since then are lost. No other computer can take over until a copy has caught up again.",
		Causes:   []string{"A copy was gone longer than the wait set in the settings, and the main computer carried on alone."},
		Fix:      "Bring the copy back; it catches up by itself and protection returns.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeWaitingLease, Severity: sevWarning, Where: "status",
		Title:    "The main computer stopped renewing its lease",
		Meaning:  "The main computer has not renewed its lease. Before a copy takes over, the others wait until the old main computer's lease has run out for sure, so two main computers never run at once.",
		Causes:   []string{"The main computer is off or cut off.", "No leader reaches it any more (its address changed, or incoming connections are blocked)."},
		Fix:      "Nothing: a copy takes over by itself within the lease time. Then bring the old main computer back; it returns as a copy.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeNoEligibleCopy, Severity: sevProblem, Where: "status",
		Title:    "No copy is safe to take over",
		Meaning:  "The main computer is gone, and no copy is known to have every confirmed write, so none takes over (that could lose confirmed writes). Each confirmed write is on at least one copy, and only comparing all the copies shows which one: so while a copy that may have the newest writes does not answer, none takes over.",
		Causes:   []string{"A copy stopped or was cut off at the same time as the main computer (the status names it).", "The database was running on one copy when the main computer stopped.", "The copies were behind."},
		Fix:      "Bring the old main computer back (it carries on with all its data), or bring back every copy the status names: then the copy with the newest writes takes over by itself, with every confirmed write.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeTwoNodes, Severity: sevProblem, Where: "status",
		Title:    "The main computer is off, and with two computers nobody takes over by itself",
		Meaning:  "With two data computers and no witness, the other computer cannot tell a stopped main computer from a cut network, so it does not take over by itself.",
		Causes:   []string{"The main computer is off or cut off, in a database of two data computers without a witness."},
		Fix:      "Start the main computer again: the database comes back by itself, with every saved write. Then add a witness (it holds no data; it only helps the others agree) so a copy takes over by itself next time.",
		Commands: []string{brand.Command + " invite", brand.Command + " witness"},
	},
	{
		Code: codeNeedsAttention, Severity: sevProblem, Where: "status",
		Title:    "A computer needs attention",
		Meaning:  "A computer stopped doing its job and cannot fix it by itself; its message says why.",
		Causes:   []string{"See the computer's message: a full disk, damaged data, a failed step."},
		Fix:      "Follow the computer's message; its log has the details.",
		Commands: []string{brand.Command + " status --details"},
	},
	{
		Code: codeNodeWaiting, Severity: sevWarning, Where: "status",
		Title:    "A computer is waiting",
		Meaning:  "A computer is waiting for something before it goes on; its message says what.",
		Causes:   []string{"See the computer's message."},
		Fix:      "Usually nothing: it goes on by itself. If it lasts, follow the message.",
		Commands: []string{brand.Command + " status --details"},
	},
}

// ProblemCodes lists every code (a copy).
func ProblemCodes() []CodeInfo { return slices.Clone(problemCodes) }

// LookupCode finds a code's description.
func LookupCode(code string) (CodeInfo, bool) {
	i := slices.IndexFunc(problemCodes, func(c CodeInfo) bool { return c.Code == code })
	if i < 0 {
		return CodeInfo{}, false
	}
	return problemCodes[i], true
}

// ExplainText is `coyote explain CODE`.
func ExplainText(c CodeInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n\n%s\n\nLikely causes:\n", c.Code, c.Title, c.Meaning)
	for _, x := range c.Causes {
		fmt.Fprintf(&b, "  - %s\n", x)
	}
	fmt.Fprintf(&b, "\nFix: %s\n", c.Fix)
	if len(c.Commands) > 0 {
		b.WriteString("\n")
		for _, x := range c.Commands {
			fmt.Fprintf(&b, "  %s\n", x)
		}
	}
	return b.String()
}

// newProblem starts a problem with the code's severity.
func newProblem(code, node, summary string) Problem {
	c, _ := LookupCode(code)
	return Problem{Code: code, Severity: cmp.Or(c.Severity, sevWarning), Node: node, Summary: summary}
}

// finish fills Details (what happened, then the code's meaning and
// causes) and Markdown. viewer is the node that made the status.
func (p *Problem) finish(what, viewer string, at time.Time) {
	c, _ := LookupCode(p.Code)
	var parts []string
	if what != "" {
		parts = append(parts, what)
	}
	if c.Meaning != "" {
		parts = append(parts, c.Meaning)
	}
	if len(c.Causes) > 0 {
		parts = append(parts, "Likely causes: "+strings.Join(c.Causes, " "))
	}
	if p.Fix == "" {
		p.Fix = c.Fix
	}
	p.Details = strings.Join(parts, "\n\n")
	p.Markdown = p.markdown(c, viewer, at)
}

func (p *Problem) markdown(c CodeInfo, viewer string, at time.Time) string {
	var b strings.Builder
	about := ""
	if p.Node != "" {
		about = " on " + p.Node
	}
	fmt.Fprintf(&b, "### CoyoteDB %s `%s`%s\n\n", p.Severity, p.Code, about)
	fmt.Fprintf(&b, "**Summary:** %s\n\n", p.Summary)
	if c.Title != "" {
		fmt.Fprintf(&b, "**What `%s` means (%s):** %s\n\n", p.Code, c.Title, c.Meaning)
	}
	if len(c.Causes) > 0 {
		b.WriteString("**Likely causes:**\n\n")
		for _, x := range c.Causes {
			fmt.Fprintf(&b, "- %s\n", x)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "**Evidence** (status from computer %s at %s):\n\n", viewer, at.UTC().Format(time.RFC3339))
	if !p.Since.IsZero() {
		fmt.Fprintf(&b, "- Since: %s\n", p.Since.UTC().Format(time.RFC3339))
	}
	for _, x := range p.Evidence {
		fmt.Fprintf(&b, "- %s\n", x)
	}
	b.WriteString("\n")
	if p.Fix != "" {
		fmt.Fprintf(&b, "**Fix:** %s\n\n", p.Fix)
	}
	if len(p.Commands) > 0 {
		b.WriteString("```sh\n")
		for _, x := range p.Commands {
			b.WriteString(x + "\n")
		}
		b.WriteString("```\n\n")
	}
	fmt.Fprintf(&b, "More: `%s explain %s`, `%s status --details`, `%s status --json`. This text never includes invite codes, passwords or keys.\n",
		brand.Command, p.Code, brand.Command, brand.Command)
	return b.String()
}

// hostsOf drops the ports, for plain sentences ("192.168.1.20").
func hostsOf(addrs []string) string {
	var out []string
	for _, a := range addrs {
		h, _, err := net.SplitHostPort(a)
		if err != nil {
			h = a
		}
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return strings.Join(out, ", ")
}

func timeText(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return fmt.Sprintf("%s (%s ago)", t.Local().Format("2006-01-02 15:04:05 MST"), now.Sub(t).Round(time.Second))
}

// addressProblem builds address_gone / address_unreachable for node
// (named name) from its own report r. viewer: the node making the status;
// self: r is this node's own; reachable: viewer gets node's reports;
// leader: viewer knows a leader.
func addressProblem(name string, r addrReport, viewer string, self, reachable, leader bool, received, now time.Time) Problem {
	if len(r.Gone) > 0 {
		return addressGone(name, r, viewer, self, reachable, leader, received, now)
	}
	return addressUnreachable(name, r, viewer, self, received, now)
}

func addressGone(name string, r addrReport, viewer string, self, reachable, leader bool, received, now time.Time) Problem {
	still := slices.DeleteFunc(slices.Clone(r.Recorded), func(x string) bool { return slices.Contains(r.Gone, x) })
	var summary string
	switch {
	case len(r.Now) > 0 && len(still) == 0:
		was, is := hostsOf(r.Gone), hostsOf(r.Now)
		rec := hostsOf(r.Recorded)
		if was == is { // only the port differs: show it
			was, is, rec = strings.Join(r.Gone, ", "), strings.Join(r.Now, ", "), strings.Join(r.Recorded, ", ")
		}
		summary = fmt.Sprintf("%s's address changed: it was %s, it is now %s. The others still use %s, so they cannot reach it.",
			name, was, is, rec)
	case len(still) == 0:
		summary = fmt.Sprintf("%s no longer has the address %s, and no new address was found on it. The others still use %s, so they cannot reach it.",
			name, hostsOf(r.Gone), hostsOf(r.Recorded))
	default:
		summary = fmt.Sprintf("%s no longer has %s, one of the addresses recorded for it; the others can still try %s.",
			name, hostsOf(r.Gone), hostsOf(still))
	}
	p := newProblem(codeAddressGone, name, summary)
	if len(still) > 0 {
		p.Severity = sevWarning
	}
	p.Since = r.Since
	suggested := slices.Clone(r.Now)
	if len(suggested) == 0 {
		suggested = still
	}
	p.Address = &AddressFacts{Recorded: slices.Clone(r.Recorded), Now: slices.Clone(r.Now), Suggested: suggested}
	target := "NEWHOST:PORT"
	if len(suggested) > 0 {
		target = strings.Join(suggested, ",")
	}
	p.Commands = []string{fmt.Sprintf("%s node set-address %s %s", brand.Command, name, target)}
	p.Fix = fmt.Sprintf("Record the new address of %s, from any of your computers (it checks first that %s answers there).", name, name)
	if len(suggested) == 0 {
		p.Fix = fmt.Sprintf("Find the new address of %s (on that computer, or in your router), then record it from any of your computers.", name)
	}
	if !leader {
		p.Commands = append(p.Commands, fmt.Sprintf("%s node set-address --local %s %s", brand.Command, name, target))
		p.Fix += " The computers cannot agree right now (no leader), so first run the --local command on each other computer (it needs no leader); once they reach each other, run the first command."
	}
	p.Evidence = append(p.Evidence,
		fmt.Sprintf("The database records %s at %s (the previous address).", name, strings.Join(r.Recorded, ", ")),
		fmt.Sprintf("%s no longer has %s.", name, strings.Join(r.Gone, ", ")))
	if len(r.Now) > 0 {
		p.Evidence = append(p.Evidence, fmt.Sprintf("%s has now: %s (what it would choose at a first start).", name, strings.Join(r.Now, ", ")))
	}
	p.Evidence = append(p.Evidence, fmt.Sprintf("Noticed by %s itself at %s.", name, timeText(r.Since, now)))
	if !self {
		p.Evidence = append(p.Evidence, fmt.Sprintf("%s told %s at %s (it can still connect out).", name, viewer, timeText(received, now)))
		if !reachable {
			p.Evidence = append(p.Evidence, fmt.Sprintf("%s cannot get a report from %s at its recorded address.", viewer, name))
			p.Address.UnreachableFrom = []string{viewer}
		}
	}
	what := fmt.Sprintf("%s had %s, the address recorded for it, and does not have it any more", name, hostsOf(r.Gone))
	if len(r.Now) > 0 {
		what += fmt.Sprintf("; it has %s now", hostsOf(r.Now))
	}
	what += ". The other computers still dial the old address."
	p.finish(what, viewer, now)
	return p
}

func addressUnreachable(name string, r addrReport, viewer string, self bool, received, now time.Time) Problem {
	contact := "never since it started"
	if r.LeaderContactMS >= 0 {
		contact = (time.Duration(r.LeaderContactMS) * time.Millisecond).Round(time.Second).String() + " ago"
	}
	var summary string
	clock := r.Since.Local().Format("15:04:05 MST")
	if self {
		summary = fmt.Sprintf("The other computers cannot connect to %s at %s, although %s can connect to them (one-way), since %s.",
			name, hostsOf(r.Recorded), name, clock)
	} else {
		summary = fmt.Sprintf("%s cannot connect to %s at %s, although %s still connects to the others (one-way), since %s.",
			viewer, name, hostsOf(r.Recorded), name, clock)
	}
	p := newProblem(codeAddressUnreachable, name, summary)
	p.Since, p.SinceText = r.Since, clock
	p.Address = &AddressFacts{Recorded: slices.Clone(r.Recorded), OneWay: true}
	if !self {
		p.Address.UnreachableFrom = []string{viewer}
	}
	p.Fix = fmt.Sprintf("On %s, allow incoming connections on the cluster port (%s); if %s is the wrong address for it, record the right one.", name, portsOf(r.Recorded), hostsOf(r.Recorded))
	p.Commands = []string{fmt.Sprintf("%s node set-address %s HOST:%s", brand.Command, name, firstPort(r.Recorded))}
	p.Evidence = append(p.Evidence,
		fmt.Sprintf("The database records %s at %s.", name, strings.Join(r.Recorded, ", ")),
		fmt.Sprintf("%s has that address; no leader has reached it for %s, while it reaches other computers.", name, contact),
		fmt.Sprintf("Noticed by %s itself at %s.", name, timeText(r.Since, now)))
	if !self {
		p.Evidence = append(p.Evidence,
			fmt.Sprintf("%s told %s at %s, over a connection it opened itself.", name, viewer, timeText(received, now)),
			fmt.Sprintf("%s cannot get a report from %s at %s.", viewer, name, strings.Join(r.Recorded, ", ")))
	}
	p.finish(fmt.Sprintf("%s connects out to the other computers, but none of them can connect in to it at %s.", name, hostsOf(r.Recorded)), viewer, now)
	return p
}

func portsOf(addrs []string) string {
	var out []string
	for _, a := range addrs {
		if _, p, err := net.SplitHostPort(a); err == nil && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return "7481 by default"
	}
	return strings.Join(out, ", ")
}

// mainFirst are the codes about the main computer being gone: they lead.
var mainFirst = []string{codeTwoNodes, codeMainUnreachable, codeNoMain, codeNoEligibleCopy, codeWaitingLease}

// orderProblems puts the most useful problem first (audit #1): the main
// computer being gone leads; "no other computer answers" is address
// advice, so without evidence that an address changed (an address_*
// problem) it goes last, since the likely cause is that they are off.
// Then problems before warnings, then in the order they were found. The
// control panel shows them in this order (dashboard/src/lib/problems.ts
// problemsOf applies the same rule).
func orderProblems(ps []Problem) []Problem {
	addressEvidence := slices.ContainsFunc(ps, func(p Problem) bool { return strings.HasPrefix(p.Code, "address_") })
	rank := func(p Problem) int {
		switch {
		case slices.Contains(mainFirst, p.Code):
			return 0
		case p.Code == codePeersUnreachable && !addressEvidence:
			return 3
		case p.Severity == sevProblem:
			return 1
		}
		return 2
	}
	out := slices.Clone(ps)
	slices.SortStableFunc(out, func(a, b Problem) int { return rank(a) - rank(b) })
	return out
}

// summaries is the plain lines of ps (Status.Warnings keeps them, for
// older clients).
func summaries(ps []Problem) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Summary)
	}
	return out
}
