package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/netdetect"
)

// printPlainStatus is the default `coyote status` (audit #2): the verdict
// in the control panel's words, the computers in plain words, backups,
// then each problem with its one next step. The technical view (term,
// leader, lease, sync set, votes) is `status --details`.
func printPlainStatus(w io.Writer, s agent.DashStatus, v agent.Verdict, details bool) {
	fmt.Fprintf(w, "%s: %s\n", v.Label, v.Sentence)
	if v.Next != "" {
		fmt.Fprintf(w, "Next: %s\n", v.Next)
	}
	if s.Waiting == nil && len(s.Nodes) > 0 {
		fmt.Fprintln(w)
		tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "COMPUTER\tROLE\tSTATE\t")
		for _, r := range agent.ComputerRows(s) {
			name := r.Name
			if r.This {
				name += " (this)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t\n", name, r.Role, r.State)
		}
		tw.Flush()
	}
	if details {
		return // the technical view follows, with backups and the long form of each problem
	}
	printBackupStatus(w, s.Backup) // backup_words.go (D63)
	printPlainProblems(w, s.Problems, s.Warnings)
}

// printPlainProblems: each problem's plain line and one next step, then
// the warnings no problem already says.
func printPlainProblems(w io.Writer, problems []agent.Problem, warnings []string) {
	has := func(code string) bool {
		return slices.ContainsFunc(problems, func(p agent.Problem) bool { return p.Code == code })
	}
	addressEvidence := slices.ContainsFunc(problems, func(p agent.Problem) bool { return strings.HasPrefix(p.Code, "address_") })
	var shown []agent.Problem
	for _, p := range problems {
		if p.Code == "main_unreachable" && has("two_nodes") {
			continue // two_nodes says it, with what happens next
		}
		shown = append(shown, p)
	}
	var rest []string
	for _, m := range warnings {
		said := slices.ContainsFunc(problems, func(p agent.Problem) bool {
			return p.Summary != "" && (strings.HasPrefix(m, strings.TrimSuffix(p.Summary, ".")) || strings.HasPrefix(p.Summary, m))
		})
		if !said {
			rest = append(rest, m)
		}
	}
	if len(shown) == 0 && len(rest) == 0 {
		return
	}
	fmt.Fprintln(w)
	for _, p := range shown {
		fmt.Fprintf(w, "! %s [%s]\n", p.Summary, p.Code)
		if next := problemNext(p, addressEvidence); next != "" {
			fmt.Fprintf(w, "    Next: %s\n", next)
		}
	}
	for _, m := range rest {
		fmt.Fprintf(w, "! %s\n", m)
	}
	if len(shown) > 0 {
		fmt.Fprintf(w, "\nMore (causes, evidence, every command): %s status --details, or %s explain CODE.\n", brand.Command, brand.Command)
	}
}

// problemNext is one next step: the first command, else the first
// sentence of the fix. "Nobody answers" gets address commands only with
// evidence that an address changed (audit #1).
func problemNext(p agent.Problem, addressEvidence bool) string {
	if p.Code == "peers_unreachable" && !addressEvidence {
		return fmt.Sprintf("Start the other computers if they are off. If their addresses changed: %s explain peers_unreachable", brand.Command)
	}
	if len(p.Commands) > 0 {
		return p.Commands[0]
	}
	f := strings.TrimSpace(p.Fix)
	if i := strings.Index(f, ". "); i >= 0 {
		f = f[:i+1]
	}
	return f
}

// statusVerdict is the verdict for a status read now.
func statusVerdict(s agent.DashStatus) agent.Verdict {
	kind, _ := netdetect.Container() // in Docker: start the others with docker start (D89)
	return agent.StatusVerdictIn(s, time.Now(), netdetect.Runtime(kind))
}
