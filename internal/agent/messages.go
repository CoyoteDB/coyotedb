package agent

import (
	"errors"
	"fmt"
	"strings"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/invite"
	"coyotedb.com/coyote/internal/netdetect"
	"coyotedb.com/coyote/internal/pki"
)

// friendlyJoinError turns a join failure into a sentence a person can act
// on. The full error goes to the log.
func friendlyJoinError(err error) string {
	switch {
	case errors.Is(err, invite.ErrNotInvite), errors.Is(err, invite.ErrCorrupt), errors.Is(err, invite.ErrVersion), errors.Is(err, invite.ErrExpired):
		return InviteCodeProblem(err)
	case errors.Is(err, cluster.ErrSecretExpired):
		return InviteCodeProblem(invite.ErrExpired)
	case errors.Is(err, cluster.ErrSecretUsed):
		return fmt.Sprintf("That invite code was already used by another computer. Each code works once: run `%s invite` on a computer that is already in the database for a new one.", brand.Command)
	case errors.Is(err, cluster.ErrSecretUnknown):
		return fmt.Sprintf("The database does not know that invite code (it may have been cancelled). Run `%s invite` on a computer that is already in the database for a new one.", brand.Command)
	case errors.Is(err, cluster.ErrJoinerTooOld):
		return upperFirst(clusterDetail(err)) + "."
	case errors.Is(err, cluster.ErrMixedOff):
		return fmt.Sprintf("This computer is a different kind of computer (operating system or processor) than the other data computers (%s). "+
			"Mixing kinds of computers is new and off unless you ask for it: run the same command again with --allow-mixed-os. "+
			"The others then check that this computer reads and writes the data exactly like them, and refuse it if not. "+
			"It can always help as a witness (it holds no data; it only helps the others agree): `%s witness` with an invite code. %s",
			clusterDetail(err), brand.Command, linuxRecommended)
	case errors.Is(err, cluster.ErrMixedBlocked):
		return fmt.Sprintf("The database cannot take a different kind of computer right now: %s. "+
			"Fix that first (see `%s status` on a computer that is already in it), then run the same command again.", clusterDetail(err), brand.Command)
	case errors.Is(err, cluster.ErrMixedNotReady):
		return fmt.Sprintf("The others could not check this computer yet: %s. Progress is saved: wait a minute and run the same command again.", clusterDetail(err))
	case errors.Is(err, cluster.ErrPlatformMismatch):
		return fmt.Sprintf("This computer cannot hold a copy of the data: %s. "+
			"Copies need database programs that store and compare data exactly like the other data computers'. "+
			"It can still help as a witness (it holds no data; it only helps the others agree): `%s witness` with an invite code.", clusterDetail(err), brand.Command)
	case errors.Is(err, cluster.ErrJoinerUnreachable):
		d := clusterDetail(err)
		if i := strings.Index(d, "; it answers at "); i >= 0 {
			d = d[:i]
		}
		return joinerUnreachableText(strings.TrimPrefix(d, "it tried "))
	case errors.Is(err, cluster.ErrDataFull):
		return fmt.Sprintf("%s. Nothing was changed, and the invite code still works for a witness (it holds no data; it only helps the others agree): run `%s witness` with it.",
			clusterDetail(err), brand.Command)
	case errors.Is(err, cluster.ErrDuplicateName):
		return "Another computer in the database already has this name. Choose a different one with --name."
	case errors.Is(err, pki.ErrFingerprint):
		return "The computer that answered is not part of the database this invite code was made for, so nothing was sent to it. Check the address, or make a new invite code."
	}
	var ce *cluster.Error
	if errors.As(err, &ce) {
		return fmt.Sprintf("The database did not let this computer join: %s. Fix that and run the same command again; the details are in this computer's log.", clusterDetail(err))
	}
	return fmt.Sprintf("Could not reach the database. Is the computer that made the invite code running and reachable from here? "+
		"Progress is saved: run the same command again to continue. (%v)", err)
}

// containerNotFoundText: a join from inside a container that announced no
// address (only the container's own, D51), and the database could not
// reach it at the address it sees it at either. port is the cluster port.
func containerNotFoundText(port string) string {
	return fmt.Sprintf("The database could not reach this computer. Inside this container it has only the container's own address, and the database could not reach it at the address it sees this computer at either. "+
		"Publish the cluster port with the same number on both sides (docker run -p %[1]s:%[1]s ...), or give the address other computers use with --advertise HOST:%[1]s. "+
		"Nothing was changed and the invite code still works; then run the same command again.", port)
}

// joinerUnreachableText: the database could not open a connection to the
// address this computer announced (cluster.ErrJoinerUnreachable), so it
// was not let in. addrs is the address list the leader tried.
func joinerUnreachableText(addrs string) string {
	port := firstPort(strings.Split(addrs, ", "))
	where := "that this computer's firewall lets port " + port + " in"
	if _, ok := netdetect.Container(); ok {
		where = "that the container publishes port " + port + " (-p " + port + ":" + port + ", or --network host on Linux)"
	}
	return fmt.Sprintf("The database could not reach this computer at %s, so it did not let it join. Nothing was changed and the invite code still works. "+
		"Check that this is this computer's address (another one: --advertise ADDRESS:%s), %s, and that both computers are on the same network or Tailscale; then run the same command again.",
		addrs, port, where)
}

// InviteCodeProblem is a bad invite code in one sentence with its next
// step (the CLI checks a code before anything else; a join says the same).
func InviteCodeProblem(err error) string {
	again := fmt.Sprintf("Copy the whole code again from the computer that made it (`%s invite`, or Add a computer in the control panel).", brand.Command)
	switch {
	case errors.Is(err, invite.ErrNotInvite):
		return fmt.Sprintf("That is not an invite code (it starts with %q). %s", invite.Prefix, again)
	case errors.Is(err, invite.ErrCorrupt):
		return "That invite code is incomplete or has a typo. " + again
	case errors.Is(err, invite.ErrExpired):
		return fmt.Sprintf("That invite code has expired. Make a new one on a computer that is already in the database: `%s invite`.", brand.Command)
	case errors.Is(err, invite.ErrVersion):
		return "That invite code was made by a newer version of CoyoteDB. Update this computer first, then run the same command again."
	}
	return "That invite code does not work: " + baseMessage(err) + ". " + again
}

// clusterDetail is the detail of a cluster error (the part after its
// sentinel's own words), or the innermost message.
func clusterDetail(err error) string {
	var ce *cluster.Error
	if errors.As(err, &ce) {
		for _, s := range []*cluster.Error{cluster.ErrJoinerTooOld, cluster.ErrMixedOff, cluster.ErrMixedBlocked, cluster.ErrMixedNotReady, cluster.ErrPlatformMismatch, cluster.ErrJoinerUnreachable} {
			if d, ok := strings.CutPrefix(ce.Msg, s.Msg+": "); ok {
				return trimDot(d)
			}
		}
		return trimDot(ce.Msg)
	}
	return baseMessage(err)
}

// baseMessage is the innermost error's message, without its wrappers.
func baseMessage(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return trimDot(err.Error())
		}
		err = u
	}
}

func trimDot(s string) string {
	if n := len(s); n > 0 && s[n-1] == '.' {
		return s[:n-1]
	}
	return s
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
