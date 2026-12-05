// Command pgxapp is the Go · pgx app TestDockerDrivers runs in its own
// container, outside the cluster's containers: pgx.Connect with
// DATABASE_URL as it is (the Connect page's snippet uses pgxpool.New with
// the same string; pgxpool needs a module this repository does not use, and
// the pool form was run by hand, D91),
// then one numbered insert every 200 ms. It appends to $LOG:
//
//	tls <true|false>          once, pg_stat_ssl of its own session
//	ack <n> <unix ms>         insert n was acknowledged
//	err <n> <unix ms> <text>  insert n failed (it may or may not be there)
//
// A failed write is logged, the connection closed, and the next write opens
// a new one the same way (a plain retry loop, as an app would have).
// Environment: DATABASE_URL, SNIPPET, LOG.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer func() {
		if conn != nil {
			conn.Close(context.Background())
		}
	}()

	f, err := os.OpenFile(os.Getenv("LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	var tls string
	if err := conn.QueryRow(ctx, "SELECT ssl::text FROM pg_stat_ssl WHERE pid = pg_backend_pid()").Scan(&tls); err != nil {
		return err
	}
	fmt.Fprintf(f, "tls %s\n", tls)
	snip := os.Getenv("SNIPPET")
	for n := 1; ; n++ {
		if conn == nil {
			conn, err = pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
		}
		if err == nil {
			_, err = conn.Exec(ctx, "INSERT INTO drv (snippet, n) VALUES ($1, $2)", snip, n)
		}
		if err != nil {
			if conn != nil {
				conn.Close(context.Background())
				conn = nil
			}
			fmt.Fprintf(f, "err %d %d %s\n", n, time.Now().UnixMilli(), strings.ReplaceAll(err.Error(), "\n", " "))
		} else {
			fmt.Fprintf(f, "ack %d %d\n", n, time.Now().UnixMilli())
		}
		time.Sleep(200 * time.Millisecond) // the app's own pace, not a wait for a condition
	}
}
