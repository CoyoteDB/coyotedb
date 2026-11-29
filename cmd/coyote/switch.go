package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
)

// `coyote switch --to <node>`: a planned switch (the M4 rules).
func cmdSwitch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("switch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	to := fs.String("to", "", "the computer that becomes the main computer")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	if *to == "" {
		fmt.Fprintf(stderr, "Which computer should become the main computer? Usage: %s switch --to NAME (%s status lists them).\n", brand.Command, brand.Command)
		return 2
	}
	c, node, err := client(*dataDir, *ctlPort)
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	var r agent.SwitchResult
	if err := c.Do(ctx, http.MethodPost, "/switch", map[string]string{"to": *to}, &r); err != nil {
		return apiFail(stderr, node, err)
	}
	fmt.Fprintln(stdout, r.Message)
	return 0
}

// `coyote settings [--json] [--advanced]` and `coyote settings set
// key=value ...`. The plain keys match the control panel's words ("When
// only one data computer is left: Keep going / Wait for the copy"); the
// old keys still work.
func cmdSettings(args []string, stdout, stderr io.Writer) int {
	set := len(args) > 0 && args[0] == "set"
	if set {
		args = args[1:]
	}
	fs := flag.NewFlagSet("settings", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	advanced := fs.Bool("advanced", false, "also show the lease timing")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if (!set && unexpected(fs, pos)) || (set && len(pos) == 0) {
		if set {
			fmt.Fprintf(stderr, "What to change? For example: %s settings set when-alone=keep-going wait=30s. All: %s settings --help\n", brand.Command, brand.Command)
		}
		return 2
	}
	var req agent.SetSettingsRequest
	if set {
		req.Set = map[string]string{}
		for _, kv := range pos {
			k, val, ok := strings.Cut(kv, "=")
			key, v, err := settingKey(k, val)
			if !ok || err != nil {
				why := fmt.Sprintf("%q is not a setting", kv)
				if err != nil {
					why = err.Error()
				}
				fmt.Fprintf(stderr, "Nothing was changed: %s. Use KEY=VALUE with when-alone=keep-going|wait, wait=30s, gone-after=30m (or %s). See: %s settings --help\n",
					why, strings.Join(agent.SettingKeys, ", "), brand.Command)
				return 2
			}
			req.Set[key] = v
		}
	}
	c, node, err := client(*dataDir, *ctlPort)
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var v agent.SettingsView
	if set {
		err = c.Do(ctx, http.MethodPost, "/settings", req, &v)
	} else {
		err = c.Do(ctx, http.MethodGet, "/settings", nil, &v)
	}
	if err != nil {
		return apiFail(stderr, node, err)
	}
	if *asJSON {
		return printJSON(stdout, v)
	}
	printSettings(stdout, v, *advanced)
	if set {
		fmt.Fprintln(stdout, "\nSaved. A new lease length applies from the next change of main computer.")
	}
	return 0
}

// settingKey maps a plain key (and its value) to the agent's key; the
// agent's own keys pass through, with - or _.
func settingKey(k, val string) (string, string, error) {
	k = strings.ToLower(strings.TrimSpace(k))
	switch k {
	case "when-alone", "when_alone":
		switch strings.ToLower(val) {
		case "keep-going", "keep_going", "keepgoing", "degrade_after":
			return "single_data_node_mode", cluster.ModeDegradeAfter, nil
		case "wait", "wait-for-the-copy", "strict":
			return "single_data_node_mode", cluster.ModeStrict, nil
		}
		return "", "", fmt.Errorf("when-alone is keep-going or wait, not %q", val)
	case "wait":
		return "degrade_after", val, nil
	}
	k = strings.ReplaceAll(k, "-", "_")
	if slices.Contains(agent.SettingKeys, k) {
		return k, val, nil
	}
	return "", "", fmt.Errorf("%q is not a setting", k)
}

func printSettings(w io.Writer, v agent.SettingsView, advanced bool) {
	fmt.Fprintln(w, "When only one data computer is left:")
	if v.SingleDataNodeMode == cluster.ModeStrict {
		fmt.Fprintln(w, "  Wait for the copy: writes stop until the copy is back, so no write is ever on one computer only.")
		fmt.Fprintf(w, "  (Other choice: keep going after a short wait: %s settings set when-alone=keep-going wait=30s)\n", brand.Command)
	} else {
		fmt.Fprintf(w, "  Keep going: wait %s for the copy, then carry on alone (your apps keep working).\n", plainGoDuration(v.DegradeAfter))
		fmt.Fprintf(w, "  (Other choice: wait for the copy, writes stop until it is back: %s settings set when-alone=wait)\n", brand.Command)
	}
	fmt.Fprintf(w, "A computer away longer than %s copies all the data again when it is back (gone-after).\n", plainGoDuration(v.GoneAfter))
	if !advanced {
		fmt.Fprintf(w, "\nChange: %s settings set when-alone=keep-going wait=30s | when-alone=wait | gone-after=30m. Lease timing: %s settings --advanced\n", brand.Command, brand.Command)
		return
	}
	fmt.Fprintln(w, "\nAdvanced:")
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "  lease_duration\t%s\tthe main computer stops its database if it cannot renew its lease for this long\n", v.LeaseDuration)
	fmt.Fprintf(tw, "  lease_renew_interval\t%s\thow often it renews\n", v.LeaseRenewInterval)
	fmt.Fprintf(tw, "  single_data_node_mode\t%s\tstrict = wait for the copy; degrade_after = keep going\n", v.SingleDataNodeMode)
	fmt.Fprintf(tw, "  degrade_after\t%s\thow long writes wait for a lost copy before the main computer carries on alone\n", v.DegradeAfter)
	fmt.Fprintf(tw, "  gone_after\t%s\ta computer away this long copies all the data again\n", v.GoneAfter)
	tw.Flush()
}

// plainGoDuration is "30 seconds" for "30s", "30 minutes" for "30m0s".
func plainGoDuration(s string) string {
	d, err := time.ParseDuration(s)
	if err != nil {
		return s
	}
	switch {
	case d%time.Hour == 0 && d >= time.Hour:
		return plural(int(d/time.Hour), "hour", "hours")
	case d%time.Minute == 0 && d >= time.Minute:
		return plural(int(d/time.Minute), "minute", "minutes")
	case d%time.Second == 0:
		return plural(int(d/time.Second), "second", "seconds")
	}
	return d.String()
}
