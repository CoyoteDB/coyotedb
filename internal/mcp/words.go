package mcp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/control"
)

// Everything here is read by a person (through the coding AI): short
// plain words, and every error ends with one sentence of what to do next.

// writesOffMsg is the answer of a change tool while changes are off.
func (s *server) writesOffMsg(tool string) string {
	return fmt.Sprintf("Nothing was changed: changes by coding agents are turned off on this computer, so %s is not allowed. "+
		"Next: if the person wants the AI to create databases, users and tables, they %s.",
		tool, s.turnOnWrites())
}

// plainErr turns an error from the agent or the database into one or two
// plain sentences that end with what to do next.
func (s *server) plainErr(err error) error {
	return errors.New(s.plain(err))
}

func (s *server) plain(err error) string {
	c := brand.Command
	var nm *NotMainError
	var ae *control.APIError
	var pe *pgconn.PgError
	var ce *pgconn.ConnectError
	switch {
	case errors.Is(err, ErrNotMember):
		if s.container != "" {
			return fmt.Sprintf("This computer has no %s database set up yet. Next: the person finishes the setup page (`%s` prints a sign-in link).", brand.Product, s.cmd("dashboard"))
		}
		return fmt.Sprintf("This computer has no %s database set up yet. Next: the person runs `%s setup` to start one here, or `%s join` to add this computer to an existing one (it asks for an invite code).", brand.Product, c, c)
	case errors.Is(err, control.ErrNotRunning):
		return fmt.Sprintf("%s is not running on this computer. Next: start it with `%s`, then try again.", brand.Product, s.startCmd)
	case errors.As(err, &nm):
		if nm.Main == "" {
			return fmt.Sprintf("No computer is the main one right now (the computers may be choosing a new one). Next: call status, wait until it names a main computer, then try again.")
		}
		if s.container != "" {
			return fmt.Sprintf("Creating a database user needs the main computer, and this computer is not the main computer (%s is). Next: on %s, start the coding tool with `%s`, or use the shared app user from get_connection_string instead.", nm.Main, nm.Main, ExecCommand(s.container, "--allow-writes"))
		}
		return fmt.Sprintf("Creating a database user needs the main computer, and this computer is not the main computer (%s is). Next: run the coding tool on %s, or use the shared app user from get_connection_string instead.", nm.Main, nm.Main)
	case errors.Is(err, ErrOldAgent):
		restart := fmt.Sprintf("stop the running %s and start it again with `%s`", brand.Product, s.startCmd)
		if strings.Contains(s.startCmd, " service ") {
			restart = fmt.Sprintf("run `%s service stop`, then `%s service start`", c, c)
		}
		return fmt.Sprintf("%s on this computer is an older release than this `%s mcp`, so it cannot give the read-only login yet. Nothing was read. Next: %s, then try again.", brand.Product, c, restart)
	case errors.Is(err, ErrNoLocalDB):
		return fmt.Sprintf("This computer is a witness: it keeps no database. Next: run the coding tool on one of the data computers (`%s` lists them).", s.cmd("status"))
	case errors.As(err, &ae):
		if ae.Status == http.StatusUnauthorized {
			return fmt.Sprintf("%s refused the request: the key in the data folder does not match the running CoyoteDB (was the folder copied?). Next: start it again with `%s`.", brand.Product, s.startCmd)
		}
		if ae.Code == "not_set_up" {
			if s.container != "" {
				return fmt.Sprintf("This computer is waiting for its first setup. Next: finish the setup page (`%s` prints a sign-in link).", s.cmd("dashboard"))
			}
			return fmt.Sprintf("This computer is waiting for its first setup. Next: finish the setup page (`%s dashboard` prints a sign-in link) or run `%s up`.", c, c)
		}
		msg := strings.TrimSpace(ae.Message)
		if !strings.HasSuffix(msg, ".") {
			msg += "."
		}
		return upperFirst(msg) + fmt.Sprintf(" Next: call status to see the database's state, then try again.")
	case errors.As(err, &pe):
		return "The database said: " + dbMessage(err) + " Next: fix the SQL and try again."
	case errors.As(err, &ce), isNetErr(err):
		return fmt.Sprintf("The database did not answer (the computers may be switching the main computer, or a computer is down). Next: call status to see what is happening, then try again in a few seconds.")
	case errors.Is(err, context.DeadlineExceeded):
		return "CoyoteDB did not answer in time. Next: call status to see what is happening, then try again."
	}
	msg := upperFirst(err.Error())
	if !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	return msg + " Next: call status to see the database's state, then try again."
}

func isNetErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
