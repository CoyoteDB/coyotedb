package migrate

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Cleanup removes everything a move into o.Target.Database made and did
// not finish (the dashboard's Cancel, D72): a running live copy (its
// subscription, and the publication and replication slot on the source),
// an unfinished copy (<db>__migrating), and it puts back a database a
// switch stopped between its two renames. With o.Source set it also
// removes a publication and slot a live copy's start made on the source
// before its subscription existed. The cluster's database and the source's
// data are never touched. left says, in plain words, what could not be
// removed (empty: nothing is left).
func Cleanup(ctx context.Context, o Options) (left string, err error) {
	if o.Target.Database == "" {
		o.Target.Database = "app"
	}
	db := o.Target.Database
	m := &mover{o: o}
	if !o.Locked {
		release, err := Lock(ctx, o.Target, o.Who)
		if err != nil {
			return "", err
		}
		defer release()
	}
	m.phase(PhaseCleanup)
	adm, err := o.Target.connect(ctx, "postgres")
	if err != nil {
		return "", err
	}
	defer func() { _ = adm.Close(context.WithoutCancel(ctx)) }()
	obs, err := readObs(ctx, adm, db)
	if err != nil {
		return "", err
	}
	var notes []string
	if obs.staging {
		var hasSub bool
		if err := adm.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_subscription WHERE subname = $1)", liveName(db)).Scan(&hasSub); err != nil {
			return "", fmt.Errorf("read the subscription: %w", cleanErr(err))
		}
		if hasSub {
			// Only the administrator (on the main node's computer) may
			// drop a subscription; Cancel says where to run otherwise.
			var out strings.Builder
			co := o
			co.Locked = true
			co.Out = &out
			if o.Out != nil {
				co.Out = io.MultiWriter(&out, o.Out)
			}
			cerr := Cancel(ctx, co)
			for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
				if strings.HasPrefix(strings.TrimSpace(l), "Note:") || strings.HasPrefix(strings.TrimSpace(l), "SELECT pg_drop_replication_slot") {
					notes = append(notes, strings.TrimSpace(l))
				}
			}
			if cerr != nil {
				return strings.Join(notes, " "), cerr
			}
		} else {
			m.say("Removing the unfinished copy (%s)…", stagingName(db))
			if err := dropDatabase(ctx, adm, stagingName(db)); err != nil {
				return "", fmt.Errorf("remove database %s: %w", stagingName(db), cleanErr(err))
			}
			obs, err = readObs(ctx, adm, db)
			if err != nil {
				return "", err
			}
			if err := m.settleReplaced(ctx, adm, obs, false); err != nil {
				return "", err
			}
		}
	} else if err := m.settleReplaced(ctx, adm, obs, false); err != nil {
		return "", err
	}
	if o.Source != "" {
		if n := cleanSource(ctx, m, o.Source, liveName(db)); n != "" {
			notes = append(notes, n)
		}
	}
	return strings.Join(notes, " "), nil
}

// cleanSource removes a live copy's publication and its (inactive) slot
// from the source. It returns a sentence when it could not.
func cleanSource(ctx context.Context, m *mover, source, name string) string {
	p, err := parseConnString(source)
	if err != nil {
		return ""
	}
	src, err := connectSource(ctx, p)
	if err != nil {
		return fmt.Sprintf("The old database could not be reached to check for what a live copy may have left there. If you started one, run there: SELECT pg_drop_replication_slot('%s'); DROP PUBLICATION IF EXISTS %s;", name, name)
	}
	defer func() { _ = src.Close(context.WithoutCancel(ctx)) }()
	if _, err := src.Exec(ctx, "DROP PUBLICATION IF EXISTS "+ident(name)); err != nil {
		m.logf("drop publication %s on the source: %v", name, err)
		return fmt.Sprintf("Publication %s could not be removed from the old database (%v); remove it there with DROP PUBLICATION %s;", name, cleanErr(err), name)
	}
	dropSlot(ctx, src, name)
	var left bool
	if err := src.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_replication_slots WHERE slot_name = $1)", name).Scan(&left); err == nil && left {
		return fmt.Sprintf("Replication slot %s on the old database is still in use; remove it there once nothing uses it: SELECT pg_drop_replication_slot('%s');", name, name)
	}
	return ""
}
