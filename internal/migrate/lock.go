package migrate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// One move at a time per cluster (D72). A move, a live copy's start, a
// cutover and a cancel each hold a session-level advisory lock on the main
// node's "postgres" database for as long as they run. The lock lives on
// the main node, so every computer and the command line see the same one;
// if the main node changes, the lock goes with its sessions, and so does
// the move (it stops before the switch on an epoch change).

// The lock's two keys: "Coyo" and "Migr".
const (
	lockKey1 int32 = 0x436f796f
	lockKey2 int32 = 0x4d696772
)

// lockAppPrefix starts the application_name of the lock's session; the
// rest names who holds it.
const lockAppPrefix = "coyote-migrate lock: "

// BusyError: another move holds the cluster's lock.
type BusyError struct {
	By string // who holds it, in plain words ("" if not known)
}

func (e *BusyError) Error() string {
	by := ""
	if e.By != "" {
		by = " (" + e.By + ")"
	}
	return "another move into the cluster is running" + by + ". Wait for it to finish, then try again; nothing was changed"
}

// ErrBusy matches every *BusyError with errors.Is.
var ErrBusy = errors.New("another move into the cluster is running")

func (e *BusyError) Is(target error) bool { return target == ErrBusy }

// Lock takes the cluster's move lock for who. release lets it go (closing
// its session); it is safe to call more than once.
func Lock(ctx context.Context, t Target, who string) (release func(), err error) {
	if who == "" {
		who = "a move"
	}
	name := lockAppPrefix + who
	if len(name) > 63 {
		name = name[:63]
	}
	c, err := t.connectNamed(ctx, "postgres", name)
	if err != nil {
		return nil, err
	}
	var ok bool
	if err := c.QueryRow(ctx, "SELECT pg_try_advisory_lock($1, $2)", lockKey1, lockKey2).Scan(&ok); err != nil {
		_ = c.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("take the cluster's move lock: %w", cleanErr(err))
	}
	if !ok {
		by, _ := lockHolder(ctx, c)
		_ = c.Close(context.WithoutCancel(ctx))
		return nil, &BusyError{By: by}
	}
	done := false
	return func() {
		if done {
			return
		}
		done = true
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = c.Close(cctx)
	}, nil
}

// LockHolder names who holds the cluster's move lock ("" if nobody).
func LockHolder(ctx context.Context, t Target) (string, error) {
	c, err := t.connect(ctx, "postgres")
	if err != nil {
		return "", err
	}
	defer c.Close(context.WithoutCancel(ctx))
	return lockHolder(ctx, c)
}

func lockHolder(ctx context.Context, c *pgx.Conn) (string, error) {
	var app string
	err := c.QueryRow(ctx, `SELECT coalesce(a.application_name, '')
	   FROM pg_locks l LEFT JOIN pg_stat_activity a ON a.pid = l.pid
	  WHERE l.locktype = 'advisory' AND l.granted AND l.classid = $1::int8::oid AND l.objid = $2::int8::oid AND l.objsubid = 2
	  LIMIT 1`, int64(lockKey1), int64(lockKey2)).Scan(&app)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if by, ok := strings.CutPrefix(app, lockAppPrefix); ok {
		return by, nil
	}
	return "a move", nil
}
